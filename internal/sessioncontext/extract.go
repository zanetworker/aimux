package sessioncontext

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/trace"
)

// Budget of one attached session's context.
const (
	exchanges  = 3        // the last completed user/assistant exchanges
	maxTokens  = 2500     // everything, estimated (tokens)
	maxBytes   = 12 << 10 // everything, hard cap in bytes
	tailTurns  = 12       // turns read from the transcript's end to find them
	userTokens = 400      // one exchange's question, at most
	minTokens  = 40       // a cut part smaller than this is dropped instead
	omitted    = "[… omitted to fit]"
	// exchangeWindow is how many of the transcript's latest turns are
	// considered at all: an exchange older than that is never attached,
	// even when every newer one holds code.
	exchangeWindow = 6
)

// Tail reads a transcript's last turns (catalog.Store's ParseTail).
type Tail interface {
	ParseTail(path string, n int) ([]trace.Turn, error)
}

// TextScanner says why text may not leave ("" when it may); an error is a
// scanner fault (Scanner.Scan).
type TextScanner interface {
	Scan(text string) (reason string, err error)
}

// tokens estimates text's tokens: four characters each.
func tokens(s string) int { return (utf8.RuneCountInString(s) + 3) / 4 }

var (
	systemReminderRE = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	imageTagRE       = regexp.MustCompile(`\[Image(?: #\d+|: [^\]]*)\]`)
)

// cleanText is a text as it may be attached: line endings normalized
// (CRLF and a lone CR end a line too) and system reminders dropped. Code
// is not stripped here: an exchange holding any is left out whole
// (hasCode).
func cleanText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = systemReminderRE.ReplaceAllString(s, "")
	// Blank lines around it go, but not the first line's indentation:
	// hasCode reads it.
	return strings.TrimRight(strings.TrimLeft(s, "\n"), " \t\n")
}

// cleanUser is a user turn's text as a person typed it, or "" for text
// Claude Code puts in the user's place (commands, bash mode, hook output,
// notifications, other sessions' messages: history.IsMachinePrompt).
// The text as written (trace.Turn.UserText) is read, so indentation that
// marks pasted code is still there; trimmed lines are a fallback.
func cleanUser(t trace.Turn) string {
	raw := t.UserText
	if raw == "" {
		raw = strings.Join(t.UserLines, "\n")
	}
	if history.IsMachinePrompt(strings.TrimSpace(raw)) {
		return ""
	}
	s := imageTagRE.ReplaceAllString(systemReminderRE.ReplaceAllString(raw, ""), "")
	if t := strings.TrimSpace(s); strings.HasPrefix(t, "<") || strings.HasPrefix(t, "[Request interrupted") {
		return ""
	}
	return cleanText(s) // before any trimming: indentation marks code (hasCode)
}

// cleanReply is a turn's reply text under cleanText.
func cleanReply(t trace.Turn) string {
	s := t.OutputRaw // as written: indentation marks code (hasCode)
	if s == "" {
		s = t.OutputText
	}
	if s == "" {
		s = strings.Join(t.OutputLines, "\n")
	}
	return cleanText(s)
}

// exchange is one completed exchange; code means it held code and is
// shown only as codeExchange.
type exchange struct {
	user, reply string
	code        bool
}

var (
	errNothing    = errors.New("no completed exchange to share")
	errAllCode    = errors.New("every recent exchange holds code")
	errScanFailed = errors.New("secret scan failed")
)

// blocked is the attachment_blocked error for reason, which names a kind
// of credential, never its value; the message clients see names it too.
func blocked(reason string) error {
	return &errcode.Error{Code: errcode.AttachmentBlocked,
		Message: errcode.Message(errcode.AttachmentBlocked) + " (found " + reason + ")",
		Err:     fmt.Errorf("context holds %s", reason)}
}

// scanAll runs scan over each part; the first hit or fault blocks.
func scanAll(scan TextScanner, parts ...string) error {
	for _, p := range parts {
		reason, err := scan.Scan(p)
		if err != nil {
			return &errcode.Error{Code: errcode.AttachmentBlocked,
				Message: errcode.Message(errcode.AttachmentBlocked) + " (the secret scan failed)", Err: errScanFailed}
		}
		if reason != "" {
			return blocked(reason)
		}
	}
	return nil
}

// Extract is the context of session s for a tool-free answer: its last
// completed user/assistant exchanges (never a recap: generated and
// written summaries can carry code or a secret cut in half), oldest first, within maxTokens and maxBytes, with an
// omission marker where text was cut. Only user text and reply text are
// read (trace.Turn), so tool inputs and outputs, shell commands, diffs,
// reasoning, images and injected system text never enter; code blocks
// and system reminders are dropped from the text too. Every part is
// scanned before it is cut and the whole after assembly; a hit or a
// scanner fault is attachment_blocked, an unreadable transcript or one
// without a completed exchange attachment_failed.
func Extract(tail Tail, s history.Session, scan TextScanner) (string, error) {
	turns, err := tail.ParseTail(s.FilePath, tailTurns)
	if err != nil {
		return "", errcode.Wrap(errcode.AttachmentFailed, errors.New("transcript unreadable"))
	}
	turns = turns[max(0, len(turns)-exchangeWindow):] // nothing older is considered
	var ex []exchange
	for _, t := range turns {
		if t.Subagent.ID != "" {
			continue
		}
		u, r := cleanUser(t), cleanReply(t)
		if u != "" && r != "" {
			ex = append(ex, exchange{user: u, reply: r, code: hasCode(u) || hasCode(r)})
		}
	}
	if len(ex) == 0 {
		return "", errcode.Wrap(errcode.AttachmentFailed, errNothing)
	}
	ex = pick(ex)
	if ex == nil {
		return "", &errcode.Error{Code: errcode.AttachmentFailed,
			Message: errcode.Message(errcode.AttachmentFailed) + " (every recent exchange holds code, which is never attached)", Err: errAllCode}
	}
	var parts []string
	for _, e := range ex {
		if !e.code {
			parts = append(parts, e.user, e.reply)
		}
	}
	if err := scanAll(scan, parts...); err != nil {
		return "", err
	}
	out := assemble(ex)
	if err := scanAll(scan, out); err != nil {
		return "", err
	}
	return out, nil
}

// pick is the last `exchanges` exchanges without code, newest first, and
// every code exchange between them (shown as markers), oldest first. Code
// exchanges never take a slot. Nil when none is without code: markers
// alone tell the model nothing.
func pick(ex []exchange) []exchange {
	kept, start := 0, len(ex)
	for i := len(ex) - 1; i >= 0 && kept < exchanges; i-- {
		if !ex[i].code {
			kept++
			start = i
		}
	}
	if kept == 0 {
		return nil
	}
	return ex[start:]
}

// cutTo keeps the start of s within tok tokens and by bytes, marking a cut.
func cutTo(s string, tok, by int) string {
	if tokens(s) <= tok && len(s) <= by {
		return s
	}
	maxRunes, maxB := tok*4-utf8.RuneCountInString(omitted)-1, by-len(omitted)-1
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxRunes || b.Len()+utf8.RuneLen(r) > maxB {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String()) + " " + omitted
}

// assemble lays out the exchanges within the token and byte budgets: the
// newest exchange gets room first; an older one that does not fit is cut,
// or left out with a marker.
func assemble(ex []exchange) string {
	budget := maxTokens - 20 // headings
	bytesLeft := maxBytes - 128
	rendered := make([]string, len(ex))
	dropped := 0
	for i := len(ex) - 1; i >= 0; i-- {
		if ex[i].code {
			if budget < tokens(codeExchange)+1 || bytesLeft < len(codeExchange)+2 {
				dropped = i + 1 // no room for its marker: it and older ones go
				break
			}
			rendered[i] = codeExchange
			budget -= tokens(codeExchange) + 1
			bytesLeft -= len(codeExchange) + 2
			continue
		}
		u := cutTo(ex[i].user, min(userTokens, budget/2), bytesLeft/2)
		room, roomBytes := budget-tokens(u)-8, bytesLeft-len(u)-32
		if room < minTokens || budget < minTokens || roomBytes < minTokens*4 {
			dropped = i + 1
			break
		}
		r := cutTo(ex[i].reply, room, roomBytes)
		block := "User: " + u + "\nAssistant: " + r
		budget -= tokens(block) + 1
		bytesLeft -= len(block) + 2
		rendered[i] = block
	}
	var b strings.Builder
	if dropped > 0 {
		b.WriteString(omitted + " (earlier exchanges)\n\n")
	}
	for _, r := range rendered[dropped:] {
		b.WriteString(r)
		b.WriteString("\n\n")
	}
	out := strings.TrimSpace(b.String())
	if len(out) > maxBytes {
		out = strings.TrimSuffix(history.CutBytes(out, maxBytes-len(omitted)-len("…")-1), "…") + " " + omitted
	}
	return out
}
