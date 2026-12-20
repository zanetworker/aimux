package evals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zanetworker/aimux/internal/llm"
)

// SortPromptVersion names the sorting prompt, recorded beside what it decided.
const SortPromptVersion = "sort/1"

// Assignment is a type the model proposes for one correction: a type from the list, or new:<id>; "" when the model
// answered that the correction is not a mistake it can place (null).
type Assignment struct {
	CaseKey string
	Type    string
}

// Sort asks the model which failure type each correction is, from the list (or a new one, new:<id>, when none
// fits). What it returns is checked: only the keys asked about, only listed or well-formed new types. A correction
// the model leaves without a type gets no assignment. Text is clipped and redacted before it is sent.
func Sort(ctx context.Context, m Model, model string, items []Correction, types FailureTypes) ([]Assignment, []string, error) {
	var system strings.Builder
	fmt.Fprintf(&system, "%s: sort the owner's corrections of an AI agent into failure types.\n", SortPromptVersion)
	system.WriteString("Each correction is what the owner asked, what the agent said, and what the owner said to correct it.\n")
	system.WriteString("Give each the one type that names the agent's mistake. If none fits, propose new:<id> (lowercase letters, " +
		"digits and _), only for a mistake that will recur. If it is not a mistake of the agent's, give null.\n")
	system.WriteString(`Answer with JSON only: {"types":[{"case_key":"...","type":"<id>|new:<id>|null"}]}` + "\n\nTypes:\n")
	for _, t := range types.Types {
		fmt.Fprintf(&system, "- %s: %s\n", t.ID, clip(t.Description, 300))
	}
	var prompt strings.Builder
	asked := map[string]bool{}
	for _, c := range items {
		asked[c.CaseKey] = true
		fmt.Fprintf(&prompt, "case_key: %s\nOWNER ASKED: %s\nAGENT SAID: %s\nOWNER SAID: %s\n\n", c.CaseKey,
			clip(c.Request, 600), clip(c.WrongResponse.Excerpt, 400), clip(c.Said.Text, 800))
	}
	reply, err := m.Complete(ctx, llm.Request{Model: model, System: system.String(), Prompt: prompt.String(), MaxTokens: 4096})
	if err != nil {
		return nil, nil, err
	}
	start, end := strings.Index(reply.Text, "{"), strings.LastIndex(reply.Text, "}")
	if start < 0 || end < start {
		return nil, nil, errors.New("no JSON object in the sorter's answer")
	}
	var answer struct {
		Types *[]struct {
			CaseKey string  `json:"case_key"`
			Type    *string `json:"type"`
		} `json:"types"`
	}
	if err := json.Unmarshal([]byte(reply.Text[start:end+1]), &answer); err != nil {
		return nil, nil, fmt.Errorf("the sorter's answer is not the expected JSON: %w", err)
	}
	if answer.Types == nil {
		return nil, nil, errors.New("the sorter's answer has no types list")
	}
	var out []Assignment
	var problems []string
	done := map[string]bool{}
	for _, a := range *answer.Types {
		switch {
		case !asked[a.CaseKey]:
			problems = append(problems, fmt.Sprintf("case %q was not asked about", a.CaseKey))
		case done[a.CaseKey]:
			problems = append(problems, fmt.Sprintf("case %s was answered twice; the first answer stands", a.CaseKey))
		case a.Type == nil || isNullWord(*a.Type):
			out = append(out, Assignment{CaseKey: a.CaseKey}) // answered: not placeable
			done[a.CaseKey] = true
		default:
			id, proposed := strings.CutPrefix(*a.Type, "new:")
			if !typePattern.MatchString(id) || (!proposed && !types.Has(id)) {
				problems = append(problems, fmt.Sprintf("case %s: type %q is not in the list", a.CaseKey, *a.Type))
				continue
			}
			out = append(out, Assignment{CaseKey: a.CaseKey, Type: *a.Type})
			done[a.CaseKey] = true
		}
	}
	return out, problems, nil
}

// isNullWord is a type a model wrote as a word meaning "none": the JSON null it was asked for, spelled out.
func isNullWord(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "null", "none":
		return true
	}
	return false
}
