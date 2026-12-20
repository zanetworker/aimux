package views

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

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
	confirm bool
	input   string // "", InputNote or InputApplied
	text    TextInput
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
	v.level, v.fix = EvalsFix, fixState{typ: p.ID}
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

// ConfirmPropose says whether p may draft now: never while a draft is being made; on an approved fix, only on the
// second press, since revising withdraws the approval.
func (v *EvalsView) ConfirmPropose() bool {
	if v.fix.busy {
		return false
	}
	if v.fix.page != nil && v.fix.page.Open != nil && v.fix.page.Open.Status == evals.StatusApproved && !v.fix.confirm {
		v.fix.confirm = true
		v.fix.message = "Revising withdraws the approval of the open fix. Press p again to revise it."
		return false
	}
	v.fix.confirm = false
	return true
}

// StartInput opens a one-line input of the kind given.
func (v *EvalsView) StartInput(kind string) {
	v.fix.input = kind
	v.fix.text.Reset()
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

// fixLines draws the fix page.
func (v *EvalsView) fixLines() []string {
	width := v.width
	if width == 0 {
		width = 100
	}
	p := v.fix.page
	if p == nil {
		return []string{healthTitleStyle.Render("FIX · " + plain(v.fix.typ)), healthDimStyle.Render("  Reading...")}
	}
	out := []string{healthTitleStyle.Render(fmt.Sprintf("FIX · %s · %d kept · %d not reviewed · %s", plain(p.Label), p.Kept, p.Unreviewed, controller.ProjectCount(p.Projects)))}
	if p.Unreadable > 0 {
		out = append(out, healthDimStyle.Render(fmt.Sprintf("  %d lines could not be read and are not counted.", p.Unreadable)))
	}
	switch {
	case v.fix.busy:
		out = append(out, systemWarnStyle.Render("  Drafting a proposal through your model proxy..."))
	case v.fix.message != "":
		out = append(out, systemWarnStyle.Render("  "+plain(v.fix.message)))
	}
	out = append(out, "", healthTitleStyle.Render("PAST FIXES"))
	if len(p.Past) == 0 {
		out = append(out, healthDimStyle.Render("  none applied"))
	}
	for i, f := range p.Past {
		if i == fixPastShown {
			out = append(out, healthDimStyle.Render(fmt.Sprintf("  and %d more", len(p.Past)-fixPastShown)))
			break
		}
		line := fmt.Sprintf("  %s  %-9s %s  ", f.At.Local().Format("Jan 02"), f.TargetType, plain(controller.FixPlace(f.Path)))
		since := fmt.Sprintf("%d since", f.Since)
		if f.Since > 0 {
			since = healthFailStyle.Render(since)
		} else {
			since = healthOKStyle.Render(since)
		}
		out = append(out, line+since)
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
		mark := ""
		if fresh[n.NoteID] {
			mark = systemWarnStyle.Render("  (new)")
		}
		for i, l := range wrapPlain(n.Text, width-12) {
			if i == 0 {
				out = append(out, "  "+n.At.Local().Format("Jan 02")+" "+strings.TrimPrefix(l, "  ")+mark)
				continue
			}
			out = append(out, "         "+l)
		}
	}
	out = append(out, "", healthTitleStyle.Render("PROPOSAL"))
	if p.Open == nil {
		out = append(out, healthDimStyle.Render("  No open proposal. p drafts one from the kept corrections."))
	} else {
		f := p.Open
		status := f.Status
		if status == evals.StatusApproved {
			status = healthOKStyle.Render(status)
		} else {
			status = systemWarnStyle.Render(status)
		}
		out = append(out, fmt.Sprintf("  %s · %s · %s  %s", status, f.Target.Type, plain(f.Target.Path),
			healthDimStyle.Render(f.FixID+" · "+f.At.Local().Format("Jan 02 15:04"))))
		out = append(out, markdownWrapped(f.Text, width-2)...)
		if h := f.Hook; h != nil {
			out = append(out, wrapPlain("trigger: "+h.Trigger, width-2)...)
			out = append(out, wrapPlain("checks: "+h.Condition, width-2)...)
			out = append(out, wrapPlain("false positives: "+h.FalsePositives, width-2)...)
		}
		for _, c := range f.Changes {
			out = append(out, "  also: "+c.Target.Type+" · "+plain(c.Target.Path))
			out = append(out, wrapPlain(c.Text, width-4)...)
		}
		out = append(out, healthDimStyle.Render("  why:"))
		out = append(out, wrapPlain(f.Why, width-2)...)
	}
	if v.fix.input != "" {
		label := "NOTE (Enter keeps it, Esc cancels)"
		if v.fix.input == InputApplied {
			label = "WHAT CHANGED, or the commit (Enter marks it applied now, Esc cancels)"
		}
		out = append(out, "", healthTitleStyle.Render(label), "  › "+v.fix.text.BeforeCursor()+"█"+v.fix.text.AfterCursor())
	}
	return out
}
