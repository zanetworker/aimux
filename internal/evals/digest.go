package evals

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Limits of the digest, in characters, as continuous learning's digest keeps them (cl_digest.py).
const (
	userLimit  = 2000
	replyLimit = 1500
	toolLimit  = 150
	errorLimit = 300
)

// The reading limits: the turns as a person reads them in review, line breaks kept.
const (
	readingUser  = 6000
	readingReply = 12000
)

// shape is how turns are cut: the limits per kind of text, and whether line breaks are kept.
type shape struct {
	user, reply, tool, err int
	keepLines              bool
}

var (
	detectorShape = shape{user: userLimit, reply: replyLimit, tool: toolLimit, err: errorLimit}
	readingShape  = shape{user: readingUser, reply: readingReply, tool: toolLimit, err: errorLimit, keepLines: true}
)

func (sh shape) cut(s string, limit int) string {
	if !sh.keepLines {
		return clip(s, limit)
	}
	s = strings.TrimSpace(redact(s))
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "..."
	}
	return s
}

// ReadingTurns reads a transcript into the same turns as DigestTurnsErr (the same numbers), cut for a person to
// read: line breaks kept, the text much longer before it is cut, secrets replaced.
func ReadingTurns(r io.Reader) ([]Turn, error) { return digestTurns(r, readingShape) }

// Turn is one turn of a session's main conversation as the detector reads it. N is the turn's number by the turn
// identity rule (docs/superpowers/specs/2026-11-25-turn-identity.md): a turn begins at each user message that holds
// no tool result, counted from 1, so it is the same number the model proxy writes on the ledger. Owner says the
// message is the owner's own words (typed); a system-sourced prompt (a task notification) is a turn but not his.
type Turn struct {
	N       int
	Owner   bool
	At      time.Time
	User    string
	Replies []string
	Tools   []string
	Errors  []string
	Skills  []string // the skills the turn's Skill calls loaded, once each, in order
}

// DigestTurns reads a Claude Code transcript into its turns: the main conversation only (no meta entries, no
// subagent's), text clipped and secrets replaced. A line that is not a transcript entry is skipped.
func DigestTurns(r io.Reader) []Turn {
	turns, _ := DigestTurnsErr(r)
	return turns
}

// DigestTurnsErr is DigestTurns that also says when the transcript could not be read to its end, so a caller does
// not record a session as read on half of it.
func DigestTurnsErr(r io.Reader) ([]Turn, error) { return digestTurns(r, detectorShape) }

func digestTurns(r io.Reader, sh shape) ([]Turn, error) {
	var turns []Turn
	tools := map[string]string{} // tool_use id to its name, for the errors of its result
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1<<16), 64<<20)
	for scanner.Scan() {
		var e struct {
			Type         string    `json:"type"`
			IsMeta       bool      `json:"isMeta"`
			IsSidechain  bool      `json:"isSidechain"`
			PromptSource string    `json:"promptSource"`
			Timestamp    time.Time `json:"timestamp"`
			Message      struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &e) != nil || e.IsMeta || e.IsSidechain {
			continue
		}
		text, blocks := content(e.Message.Content)
		switch e.Type {
		case "user":
			results := false
			for _, b := range blocks {
				if b.Type == "tool_result" {
					results = true
					if b.IsError && len(turns) > 0 {
						last := &turns[len(turns)-1]
						last.Errors = append(last.Errors, sh.cut(tools[b.ToolUseID]+": "+b.text(), sh.err))
					}
				}
			}
			if results {
				continue
			}
			for _, b := range blocks {
				if b.Type == "text" {
					text += b.Text
				}
			}
			turns = append(turns, Turn{N: len(turns) + 1, Owner: e.PromptSource == "typed" || e.PromptSource == "queued", At: e.Timestamp, User: sh.cut(text, sh.user)})
		case "assistant":
			if len(turns) == 0 {
				continue
			}
			last := &turns[len(turns)-1]
			for _, b := range blocks {
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) != "" {
						last.Replies = append(last.Replies, sh.cut(b.Text, sh.reply))
					}
				case "tool_use":
					tools[b.ID] = b.Name
					if b.Name == "Skill" {
						var in struct {
							Skill string `json:"skill"`
						}
						if json.Unmarshal(b.Input, &in) == nil && in.Skill != "" && !slices.Contains(last.Skills, in.Skill) {
							last.Skills = append(last.Skills, in.Skill)
						}
					}
					last.Tools = append(last.Tools, clip(b.Name+": "+callSummary(b.Input), sh.tool))
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return turns, fmt.Errorf("read the transcript: %w", err)
	}
	return turns, nil
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

func (b block) text() string {
	t, inner := content(b.Content)
	for _, x := range inner {
		t += x.Text
	}
	return t
}

// content is a message's content: a plain string, or its blocks.
func content(raw json.RawMessage) (string, []block) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var blocks []block
	_ = json.Unmarshal(raw, &blocks)
	return "", blocks
}

// callSummary is the part of a tool call's input that says what it did, as continuous learning's digest picks it.
func callSummary(raw json.RawMessage) string {
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil {
		return string(raw)
	}
	for _, k := range []string{"command", "file_path", "pattern", "query", "skill", "url", "prompt"} {
		if v, ok := input[k]; ok {
			return fmt.Sprint(v)
		}
	}
	return string(raw)
}

// secretPatterns are the shapes of secrets replaced before a digest leaves the machine.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{32,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{30,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	// The model proxy's key: 64 hex digits (also inside its /k/<key> address). A 40-digit commit hash is left.
	regexp.MustCompile(`\b[0-9a-f]{64}\b`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`xox[abpr]-[A-Za-z0-9-]{20,}`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]{20,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
}

// RedactionVersion names the list above, recorded on every correction.
const RedactionVersion = "digest/3"

// proxyAddressKey is the key in a model proxy address (/k/<key>), whatever the key's shape: an older or hand-set
// key need not be 64 hex digits.
var proxyAddressKey = regexp.MustCompile(`/k/[^/\s"'?#]+`)

func redact(s string) string {
	s = proxyAddressKey.ReplaceAllString(s, "/k/[redacted]")
	for _, p := range secretPatterns {
		s = p.ReplaceAllString(s, "[redacted]")
	}
	return s
}

// clip redacts, folds whitespace and keeps at most limit characters.
func clip(s string, limit int) string {
	s = strings.Join(strings.Fields(redact(s)), " ")
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "..."
	}
	return s
}

// RenderDigest is the turns as the detector reads them: one block per turn, the owner's words marked OWNER (a
// system-sourced prompt SYSTEM). Over budget characters, the first turn and the latest turns are kept and a note
// says how many were left out between them.
func RenderDigest(turns []Turn, budget int) string {
	blocks := make([]string, len(turns))
	for i, t := range turns {
		var b strings.Builder
		who := "OWNER"
		if !t.Owner {
			who = "SYSTEM"
		}
		fmt.Fprintf(&b, "## turn %d\n%s: %s\n", t.N, who, t.User)
		for _, x := range t.Tools {
			fmt.Fprintf(&b, "TOOL %s\n", x)
		}
		for _, x := range t.Errors {
			fmt.Fprintf(&b, "ERROR %s\n", x)
		}
		for _, x := range t.Replies {
			fmt.Fprintf(&b, "AGENT: %s\n", x)
		}
		blocks[i] = b.String()
	}
	total := 0
	for _, b := range blocks {
		total += len(b)
	}
	if total <= budget || len(blocks) < 3 {
		return strings.Join(blocks, "\n")
	}
	// Keep the first turn, then as many of the latest as fit.
	used := len(blocks[0])
	from := len(blocks)
	for from > 1 && used+len(blocks[from-1]) <= budget {
		from--
		used += len(blocks[from])
	}
	if from == len(blocks) { // not even the latest fits beside the first: keep it anyway
		from--
	}
	note := fmt.Sprintf("(%d turns left out)\n", from-1)
	return blocks[0] + "\n" + note + "\n" + strings.Join(blocks[from:], "\n")
}
