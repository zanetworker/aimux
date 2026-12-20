package controller

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/harness"
)

// thenLimit is how much of the agent's answer to a correction the review shows.
const thenLimit = 1500

// CorrectionContext is what the owner reads to judge a correction: the corrected turn's question and full answer,
// the tools that turn used, what the owner said, and how the agent answered that. Found says it came from the
// session's transcript; when it did not, the fields hold the excerpts the record stores and Missing says why.
type CorrectionContext struct {
	Found   bool     `json:"found"`
	Missing string   `json:"missing,omitempty"`
	Turn    int      `json:"turn,omitempty"`
	Asked   string   `json:"asked"`
	Answer  string   `json:"answer"`
	Tools   []string `json:"tools,omitempty"`
	YouSaid string   `json:"you_said"`
	Then    string   `json:"then,omitempty"`
	// Excerpt is the part of the answer the detector recorded, kept when the answer read from the transcript does
	// not hold it (a tool call, say).
	Excerpt string `json:"excerpt,omitempty"`
}

// sessionIDPattern is the shape of a session id a transcript may be opened by: no path separators or wildcards.
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// TranscriptOpener opens a session's transcript by id: from the first harness store that has it, else from
// aimux's archive (archiveDir, in the projects layout: <folder>/<id>.jsonl). A session id that could name a path is
// refused.
func TranscriptOpener(stores []harness.SessionStore, archiveDir string) func(session string) (io.ReadCloser, error) {
	return func(session string) (io.ReadCloser, error) {
		if !sessionIDPattern.MatchString(session) {
			return nil, fmt.Errorf("%q is not a session id", session)
		}
		for _, s := range stores {
			if path := s.SessionFile(session); path != "" {
				return os.Open(path) // #nosec G304 -- the harness's own transcript of the session
			}
		}
		if archiveDir != "" {
			if matches, _ := filepath.Glob(filepath.Join(archiveDir, "*", session+".jsonl")); len(matches) > 0 {
				return os.Open(matches[0]) // #nosec G304 -- a transcript in aimux's archive
			}
		}
		return nil, os.ErrNotExist
	}
}

// ReadCorrectionContext reads a correction's context from its session's transcript; without a turn id, a
// transcript or that turn in it, it returns the excerpts the record stores and says why.
func ReadCorrectionContext(c evals.Correction, open func(session string) (io.ReadCloser, error)) CorrectionContext {
	out := CorrectionContext{Asked: c.Request, Answer: c.WrongResponse.Excerpt, YouSaid: c.Said.Text}
	if c.TurnID == nil {
		out.Missing = "migrated without a turn: the stored excerpts only"
		return out
	}
	n, err := strconv.Atoi(*c.TurnID)
	if err != nil || n < 1 {
		out.Missing = fmt.Sprintf("turn %s is not a turn number: the stored excerpts only", *c.TurnID)
		return out
	}
	r, err := open(c.SessionID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			out.Missing = "the session's transcript is gone: the stored excerpts only"
		} else {
			out.Missing = "the session's transcript could not be opened: the stored excerpts only"
		}
		return out
	}
	turns, readErr := evals.ReadingTurns(r)
	_ = r.Close()
	if n > len(turns) {
		out.Missing = fmt.Sprintf("turn %d is not in the transcript: the stored excerpts only", n)
		if readErr != nil {
			out.Missing = fmt.Sprintf("turn %d could not be read from the transcript: the stored excerpts only", n)
		}
		return out
	}
	wrong := turns[n-1]
	out.Found, out.Missing, out.Turn = true, "", n
	out.Asked, out.Answer, out.Tools = wrong.User, strings.Join(wrong.Replies, "\n\n"), toolCounts(wrong.Tools)
	if ex := normalized(c.WrongResponse.Excerpt); ex != "" && !strings.Contains(normalized(out.Answer), strings.TrimSuffix(ex, "...")) {
		out.Excerpt = c.WrongResponse.Excerpt
	}
	if said, ok := saidTurn(turns, n, c.Said.Text, c.CapturedAt); ok {
		out.YouSaid = said.User
		then := strings.Join(said.Replies, "\n\n")
		if r := []rune(then); len(r) > thenLimit {
			then = string(r[:thenLimit]) + "..."
		}
		out.Then = then
	}
	return out
}

// saidTurn is the owner's turn after n where the correction was made: among the owner's own turns whose words hold
// the recorded correction's start, the one at the time the correction was captured, else the only one. Anything
// less certain leaves the recorded words with no follow-up: a guess could put other words, or a system message, in
// the owner's mouth.
func saidTurn(turns []evals.Turn, n int, said string, at time.Time) (evals.Turn, bool) {
	head := []rune(normalized(said))
	if len(head) > 40 {
		head = head[:40]
	}
	if len(head) == 0 {
		return evals.Turn{}, false
	}
	var matches []evals.Turn
	for _, t := range turns[n:] {
		if t.Owner && strings.Contains(normalized(t.User), string(head)) {
			if !at.IsZero() && !t.At.IsZero() && t.At.Sub(at).Abs() < 2*time.Second {
				return t, true
			}
			matches = append(matches, t)
		}
	}
	if len(matches) == 1 { // the only turn that fits; two or more need the time to tell them apart
		return matches[0], true
	}
	return evals.Turn{}, false
}

// normalized is text with its runs of white space made single spaces.
func normalized(s string) string { return strings.Join(strings.Fields(s), " ") }

// toolCounts names the tools a turn used, in the order first used, each with how many times when more than once.
func toolCounts(tools []string) []string {
	var order []string
	count := map[string]int{}
	for _, t := range tools {
		name, _, _ := strings.Cut(t, ":")
		if count[name] == 0 {
			order = append(order, name)
		}
		count[name]++
	}
	out := make([]string, len(order))
	for i, name := range order {
		out[i] = name
		if count[name] > 1 {
			out[i] = fmt.Sprintf("%s ×%d", name, count[name])
		}
	}
	return out
}

// TurnSkills reads, for a correction's session, the skills its Skill calls loaded up to and including the corrected
// turn (the whole session without a turn), once each in the order first loaded; nil when the transcript cannot be
// opened. Each call reads the transcript; a caller reading many corrections of one session should expect that.
func TurnSkills(open func(session string) (io.ReadCloser, error)) func(session string, turn *string) []string {
	return func(session string, turn *string) []string {
		r, err := open(session)
		if err != nil {
			return nil
		}
		turns := evals.DigestTurns(r)
		_ = r.Close()
		last := len(turns)
		if turn != nil {
			if n, err := strconv.Atoi(*turn); err == nil && n >= 1 && n < last {
				last = n
			}
		}
		var out []string
		for _, t := range turns[:last] {
			for _, s := range t.Skills {
				if !slices.Contains(out, s) {
					out = append(out, s)
				}
			}
		}
		return out
	}
}
