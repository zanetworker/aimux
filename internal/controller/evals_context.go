package controller

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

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
	if said, ok := saidTurn(turns, n, c.Said.Text); ok {
		out.YouSaid = said.User
		then := strings.Join(said.Replies, "\n\n")
		if r := []rune(then); len(r) > thenLimit {
			then = string(r[:thenLimit]) + "..."
		}
		out.Then = then
	}
	return out
}

// saidTurn is the turn after n where the owner made the correction: the first whose words begin like it, else the
// turn right after n.
func saidTurn(turns []evals.Turn, n int, said string) (evals.Turn, bool) {
	head := []rune(strings.Join(strings.Fields(said), " "))
	if len(head) > 40 {
		head = head[:40]
	}
	for _, t := range turns[n:] {
		if len(head) > 0 && strings.Contains(strings.Join(strings.Fields(t.User), " "), string(head)) {
			return t, true
		}
	}
	if n < len(turns) {
		return turns[n], true
	}
	return evals.Turn{}, false
}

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
