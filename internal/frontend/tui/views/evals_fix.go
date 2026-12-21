package views

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// The kinds of line the fix page reads.
const (
	InputNote    = "note"    // a note on the failure type
	InputApplied = "applied" // what changed, or the commit, when marking a fix applied
)

// fixPastShown is how many past fixes the page lists before "and N more" (aimux evals fixes lists them all).
const fixPastShown = 1

// fixState is the fix page's state: the type it is for, what was read, a draft in flight, a message, a pending
// confirmation, and the line being typed.
type fixState struct {
	typ     string
	page    *controller.FixPage
	busy    bool
	message string
	confirm string // the approved fix the owner was warned about revising
	input   string // "", InputNote or InputApplied
	inputOn string // the fix an applied input was opened for
	text    TextInput
	room    int // the body rows the last drawing showed, for paging
}

// OpenFixPage opens the selected failure type's fix page; false on a row that is not a failure type (preferences,
// the untyped corrections).
func (v *EvalsView) OpenFixPage() (string, bool) {
	if v.level != EvalsPatterns || v.report == nil || v.cursor >= len(v.report.Patterns) {
		return "", false
	}
	p := v.report.Patterns[v.cursor]
	if p.ID == controller.PatternUntyped || p.ID == controller.PatternPreferences {
		return "", false
	}
	v.level, v.fix, v.detail = EvalsFix, fixState{typ: p.ID}, 0
	return p.ID, true
}

// FixType is the failure type the fix page is open for.
func (v *EvalsView) FixType() string { return v.fix.typ }

// SetFixPage takes the page read for the open type; a reading for another type is dropped.
func (v *EvalsView) SetFixPage(p controller.FixPage) {
	if v.level == EvalsFix && p.Type == v.fix.typ {
		v.fix.page = &p
	}
}

// OpenFixID is the open fix's id, or "".
func (v *EvalsView) OpenFixID() string {
	if v.fix.page == nil || v.fix.page.Open == nil {
		return ""
	}
	return v.fix.page.Open.FixID
}

// SetFixBusy says a draft is being made.
func (v *EvalsView) SetFixBusy(b bool) { v.fix.busy = b }

// SetFixMessage shows a line under the page's header (what happened, or what went wrong).
func (v *EvalsView) SetFixMessage(s string) { v.fix.message = s }

// ConfirmPropose says whether p may draft now, with the open fix the owner was shown ("" for none) and whether they
// agreed to withdraw its approval. Never while a draft is being made or before the page is read; an approved fix
// only on a second press for that same fix, since revising withdraws its approval.
func (v *EvalsView) ConfirmPropose() (expect string, withdraw, ok bool) {
	if v.fix.busy || v.fix.page == nil {
		return "", false, false
	}
	open := v.fix.page.Open
	if open == nil {
		return "", false, true
	}
	if open.Status != evals.StatusApproved {
		return open.FixID, false, true
	}
	if v.fix.confirm != open.FixID {
		v.fix.confirm = open.FixID
		v.fix.message = "Revising withdraws the approval of " + open.FixID + ". Press p again to revise it."
		return "", false, false
	}
	v.fix.confirm = ""
	return open.FixID, true, true
}

// OpenApproved says the open fix is approved, so it can be marked applied.
func (v *EvalsView) OpenApproved() bool {
	return v.fix.page != nil && v.fix.page.Open != nil && v.fix.page.Open.Status == evals.StatusApproved
}

// StartInput opens a one-line input of the kind given; an applied input is bound to the fix open now.
func (v *EvalsView) StartInput(kind string) {
	v.fix.input, v.fix.inputOn = kind, v.OpenFixID()
	v.fix.text.Reset()
}

// InputFix is the fix the open input was started for.
func (v *EvalsView) InputFix() string { return v.fix.inputOn }

// PageFix moves the fix page's body a screen down (1) or up (-1): by the rows shown less one (at least one), so
// consecutive screens overlap and no row is skipped.
func (v *EvalsView) PageFix(dir int) {
	v.ScrollDetail(dir * max(1, v.fix.room-1))
}

// Typing says an input is open.
func (v *EvalsView) Typing() bool { return v.fix.input != "" }

// InputKey takes a key while an input is open: Enter gives the kind and the trimmed text (an empty line is not
// given), anything else edits the line.
func (v *EvalsView) InputKey(msg tea.KeyMsg) (kind, text string, done bool) {
	if msg.Type == tea.KeyEnter {
		text = strings.TrimSpace(v.fix.text.Value())
		if text == "" {
			return "", "", false
		}
		kind, v.fix.input = v.fix.input, ""
		v.fix.text.Reset()
		return kind, text, true
	}
	v.fix.text.HandleKey(msg)
	return "", "", false
}

// fixLines draws the fix page: the header and any message stay at the top, an open input at the bottom, and the
// body between them scrolls (J/K), so everything approving covers can be read on any screen.
func (v *EvalsView) fixLines() []string {
	width := v.width
	if width == 0 {
		width = 100
	}
	p := v.fix.page
	title := "FIX · " + plain(v.fix.typ)
	if p != nil {
		title = fmt.Sprintf("FIX · %s · %d kept · %d not reviewed · %s", plain(p.Label), p.Kept, p.Unreviewed, controller.ProjectCount(p.Projects))
	}
	top := []string{healthTitleStyle.Render(title)}
	if p != nil && p.Unreadable > 0 {
		top = append(top, healthDimStyle.Render(fmt.Sprintf("  %d lines could not be read and are not counted.", p.Unreadable)))
	}
	switch {
	case v.fix.busy:
		top = append(top, systemWarnStyle.Render("  Drafting a proposal through your model proxy..."))
	case v.fix.message != "":
		top = append(top, systemWarnStyle.Render("  "+plain(v.fix.message)))
	case p == nil:
		top = append(top, healthDimStyle.Render("  Reading..."))
	}
	var bottom []string
	if v.fix.input != "" {
		label := "NOTE (Enter keeps it, Esc cancels)"
		if v.fix.input == InputApplied {
			label = "WHAT CHANGED, or the commit (Enter marks it applied now, Esc cancels)"
		}
		bottom = []string{healthTitleStyle.Render(label), "  › " + v.fix.text.BeforeCursor() + "█" + v.fix.text.AfterCursor()}
	}
	if p == nil {
		return append(top, bottom...)
	}
	body := v.fixBody(*p, width)
	room := len(body)
	if v.height > 0 {
		// The input always fits: the header gives way first, down to its title.
		for len(top) > 1 && v.height-len(top)-len(bottom) < 1 {
			top = top[:len(top)-1]
		}
		room = max(0, v.height-len(top)-len(bottom)) // on the smallest screens the body gives way to the input
	}
	v.fix.room = room
	off := clamp(v.detail, 0, max(0, len(body)-room))
	v.detail = off
	out := append(top, body[off:min(len(body), off+room)]...)
	return append(out, bottom...)
}

// fixBody is the scrolling part of the fix page.
func (v *EvalsView) fixBody(p controller.FixPage, width int) []string {
	out := []string{"", healthTitleStyle.Render("PAST FIXES")}
	if len(p.Past) == 0 {
		out = append(out, healthDimStyle.Render("  none applied"))
	}
	for i, f := range p.Past {
		if i == fixPastShown {
			out = append(out, healthDimStyle.Render(fmt.Sprintf("  and %d more (aimux evals fixes %s lists them)", len(p.Past)-fixPastShown, plain(p.Type))))
			break
		}
		since := fmt.Sprintf("%d since", f.Since)
		switch {
		case f.Since > 0:
			since = healthFailStyle.Render(since)
		case f.Settled:
			since = healthOKStyle.Render(since)
		} // nothing since a fix younger than a week: too soon to say, neither red nor green
		out = append(out, fmt.Sprintf("  %s  %-9s %s  ", f.At.Local().Format("Jan 02"), f.TargetType, plain(controller.FixPlace(f.Path)))+since)
	}
	out = append(out, "", healthTitleStyle.Render("NOTES"))
	if len(p.Notes) == 0 {
		out = append(out, healthDimStyle.Render("  none yet: n writes one"))
	}
	fresh := map[string]bool{}
	for _, n := range p.Uncarried {
		fresh[n.NoteID] = true
	}
	for _, n := range p.Notes {
		head := n.At.Local().Format("Jan 02") + " "
		if fresh[n.NoteID] {
			head = "(new) " + head // first, so it never pushes a line past the edge
		}
		out = append(out, exactLines(head+n.Text, width-2, "  ")...)
	}
	out = append(out, "", healthTitleStyle.Render("PROPOSAL"))
	if p.Open == nil {
		return append(out, healthDimStyle.Render("  No open proposal. p drafts one from the kept corrections."))
	}
	f := p.Open
	status := systemWarnStyle.Render(f.Status)
	if f.Status == evals.StatusApproved {
		status = healthOKStyle.Render(f.Status)
	}
	out = append(out, "  "+status+healthDimStyle.Render(" · "+f.FixID+" · "+f.At.Local().Format("Jan 02 15:04")))
	out = append(out, exactLines(f.Target.Type+" · "+f.Target.Path, width-2, "  ")...)
	out = append(out, exactLines(f.Text, width-4, "    ")...)
	if h := f.Hook; h != nil {
		out = append(out, exactLines("trigger: "+h.Trigger, width-2, "  ")...)
		out = append(out, exactLines("checks: "+h.Condition, width-2, "  ")...)
		out = append(out, exactLines("false positives: "+h.FalsePositives, width-2, "  ")...)
	}
	for _, c := range f.Changes {
		out = append(out, exactLines("also: "+c.Target.Type+" · "+c.Target.Path, width-2, "  ")...)
		out = append(out, exactLines(c.Text, width-4, "    ")...)
	}
	out = append(out, healthDimStyle.Render("  why:"))
	return append(out, exactLines(f.Why, width-4, "    ")...)
}

// exactLines is text as written, for a reader approving it: every line kept with its indentation, each line wider
// than the room wrapped onto the next by the columns its characters take (never cut, never split before a
// zero-width mark such as an accent), control characters removed, each line under prefix.
func exactLines(text string, width int, prefix string) []string {
	room := max(10, width-runewidth.StringWidth(prefix)+2)
	var out []string
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		line = plainKeepSpaces(line)
		if line == "" {
			out = append(out, "")
			continue
		}
		var cur strings.Builder
		used := 0
		for _, r := range line {
			w := runewidth.RuneWidth(r)
			if w > 0 && used+w > room && used > 0 {
				out = append(out, prefix+cur.String())
				cur.Reset()
				used = 0
			}
			cur.WriteRune(r)
			used += w
		}
		out = append(out, prefix+cur.String())
	}
	return out
}

// plainKeepSpaces is a line with control characters removed and tabs made four spaces, its spaces kept.
func plainKeepSpaces(s string) string {
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}
