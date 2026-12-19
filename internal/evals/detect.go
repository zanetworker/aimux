package evals

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/llm"
)

//go:embed detect_prompt.md
var detectPrompt string

// DetectPromptVersion names the detector's prompt, recorded on every correction it finds, so a change of prompt
// can be told apart in the results.
const DetectPromptVersion = "detect/1"

// digestBudget is the most of a session, in characters, the detector reads (continuous learning's default).
const digestBudget = 150_000

// Model is what the detector asks: llm.Client, whose label names the caller the model proxy records.
type Model interface {
	Complete(ctx context.Context, req llm.Request) (llm.Reply, error)
}

// Session is what the detector knows of the session it reads.
type Session struct {
	ID, Harness, Project string
}

// Detect asks model where in turns the owner corrected the agent, and returns the corrections as records, with a
// problem for each thing the model named that cannot be one (a turn that is not the owner's, a correction of a later
// turn, a turn that does not exist, a kind that is none of the two). The model names turns only: the correction's
// words and the request are copied from the turns, so nothing the model writes is taken as the owner's words. A
// session with no turn the owner typed is not sent at all. An answer that holds no JSON object is an error.
func Detect(ctx context.Context, m Model, model string, s Session, turns []Turn, types FailureTypes, now time.Time) ([]Correction, []string, error) {
	owner := false
	for _, t := range turns {
		owner = owner || t.Owner
	}
	if !owner {
		return nil, nil, nil
	}
	var system strings.Builder
	system.WriteString(detectPrompt)
	for _, ft := range types.Types {
		fmt.Fprintf(&system, "- %s: %s\n", ft.ID, ft.Description)
	}
	reply, err := m.Complete(ctx, llm.Request{Model: model, System: system.String(), Prompt: RenderDigest(turns, digestBudget), MaxTokens: 4096})
	if err != nil {
		return nil, nil, fmt.Errorf("detect session %s: %w", s.ID, err)
	}
	found, err := parseFindings(reply.Text)
	if err != nil {
		return nil, nil, fmt.Errorf("detect session %s: %w", s.ID, err)
	}
	byN := map[int]Turn{}
	for _, t := range turns {
		byN[t.N] = t
	}
	var out []Correction
	var problems []string
	ordinals := map[int]int{}
	for i, f := range found {
		said, ok := byN[f.Turn]
		wrong, okWrong := byN[f.CorrectedTurn]
		switch {
		case !ok || !okWrong:
			problems = append(problems, fmt.Sprintf("finding %d: turn %d or %d is not in the session", i+1, f.Turn, f.CorrectedTurn))
			continue
		case !said.Owner:
			problems = append(problems, fmt.Sprintf("finding %d: turn %d is not the owner's words", i+1, f.Turn))
			continue
		case f.CorrectedTurn > f.Turn:
			problems = append(problems, fmt.Sprintf("finding %d: turn %d cannot correct the later turn %d", i+1, f.Turn, f.CorrectedTurn))
			continue
		case f.Kind != KindError && f.Kind != KindPreference:
			problems = append(problems, fmt.Sprintf("finding %d: kind %q", i+1, f.Kind))
			continue
		}
		turnID := strconv.Itoa(wrong.N)
		ordinal := ordinals[wrong.N]
		ordinals[wrong.N]++
		c := Correction{
			Schema: CorrectionSchema, CaseKey: CaseKey(s.ID, turnID, ordinal),
			SessionID: s.ID, TurnID: &turnID, Ordinal: ordinal,
			Harness: s.Harness, Project: s.Project, CapturedAt: saidAt(said, now),
			Detector:      Detector{Model: model, PromptVersion: DetectPromptVersion},
			Request:       wrong.User,
			WrongResponse: Excerpt{Excerpt: excerptOf(wrong, f.WrongExcerpt), TurnID: turnID},
			Said:          Said{Form: FormWritten, Text: said.User},
			Kind:          f.Kind,
			FailureType:   failureType(f.FailureType),
			Redaction:     Redaction{ListVersion: RedactionVersion, Applied: true},
		}
		if err := c.Validate(); err != nil {
			problems = append(problems, fmt.Sprintf("finding %d: %v", i+1, strings.ReplaceAll(err.Error(), "\n", "; ")))
			ordinals[wrong.N]--
			continue
		}
		out = append(out, c)
	}
	return out, problems, nil
}

type finding struct {
	Turn          int     `json:"turn"`
	CorrectedTurn int     `json:"corrected_turn"`
	Kind          string  `json:"kind"`
	FailureType   *string `json:"failure_type"`
	WrongExcerpt  string  `json:"wrong_excerpt"`
}

// parseFindings reads the model's answer: the JSON object in it, which may come wrapped in a code fence or prose.
func parseFindings(text string) ([]finding, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return nil, errors.New("no JSON object in the detector's answer")
	}
	var answer struct {
		Corrections []finding `json:"corrections"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &answer); err != nil {
		return nil, fmt.Errorf("the detector's answer is not the expected JSON: %w", err)
	}
	return answer.Corrections, nil
}

// failureType keeps a type id or a proposed "new:" type of the right shape, and drops anything else.
func failureType(t *string) *string {
	if t == nil {
		return nil
	}
	id, _ := strings.CutPrefix(*t, "new:")
	if !typePattern.MatchString(id) {
		return nil
	}
	return t
}

// excerptOf is the model's excerpt when the corrected turn holds it, else the turn's first reply: the agent's
// words on the record are always words the agent said.
func excerptOf(t Turn, excerpt string) string {
	if e := clip(excerpt, errorLimit); e != "" {
		for _, x := range append(append([]string{}, t.Replies...), t.Tools...) {
			if strings.Contains(x, strings.TrimSuffix(e, "...")) {
				return e
			}
		}
	}
	if len(t.Replies) > 0 {
		return clip(t.Replies[0], errorLimit)
	}
	return ""
}

// saidAt is when the owner said the correction, from the transcript; now when the transcript does not say.
func saidAt(t Turn, now time.Time) time.Time {
	if t.At.IsZero() {
		return now
	}
	return t.At
}
