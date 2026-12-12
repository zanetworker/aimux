package views

import (
	"cmp"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/zanetworker/aimux/internal/controller"
)

var (
	spanModelStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#5F87FF"))
	spanToolStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#5FAF87"))
	spanFailStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))
	spanCursorStyle = lipgloss.NewStyle().Reverse(true)
)

// maxAgentRows is how many agents the table lists before it says how many more there are.
const maxAgentRows = 6

// WaterfallView draws one session's calls on a clock: a table of its agents, then one row per model call and tool
// call with a bar where it ran. It draws controller.Waterfall, placed by controller.SpanBars, so it shows what
// `aimux timeline` lists and what the dashboard draws; the layout is not this view's.
type WaterfallView struct {
	act           *controller.Waterfall
	err           string
	width, height int
	turn          string // the turn on the screen; empty: the whole session
	all           bool   // the whole session was asked for
	follow        bool   // stay on the latest turn as the session goes on
	cursor        int    // the selected row among the window's spans
}

func NewWaterfallView() *WaterfallView { return &WaterfallView{follow: true} }

func (v *WaterfallView) SetSize(w, h int) { v.width, v.height = w, h }

// SetError shows why there is nothing to draw.
func (v *WaterfallView) SetError(text string) { v.act, v.err = nil, plain(text) }

// SetWaterfall shows a new reading. While the owner has not stepped away from it, the latest turn stays on the
// screen with the cursor on its newest call; once they have, the turn and the row they chose are kept.
func (v *WaterfallView) SetWaterfall(a controller.Waterfall) {
	first := v.act == nil
	v.act, v.err = &a, ""
	if v.follow && !v.all {
		v.turn = ""
		if n := len(a.Turns); n > 0 {
			v.turn = a.Turns[n-1].Turn
		}
		if first {
			v.cursor = 0
		}
	}
	v.clamp()
}

// ShowTurn puts one turn on the screen, or the whole session when turn is empty.
func (v *WaterfallView) ShowTurn(turn string) {
	v.turn, v.all, v.follow, v.cursor = turn, turn == "", false, 0
}

// StepTurn moves by turns: back when negative. Stepping onto the latest turn follows the session again.
func (v *WaterfallView) StepTurn(by int) {
	if v.act == nil || len(v.act.Turns) == 0 {
		return
	}
	at := len(v.act.Turns) - 1
	for i, t := range v.act.Turns {
		if t.Turn == v.turn && !v.all {
			at = i
		}
	}
	at = min(max(at+by, 0), len(v.act.Turns)-1)
	v.turn, v.all, v.cursor = v.act.Turns[at].Turn, false, 0
	v.follow = at == len(v.act.Turns)-1
}

// ToggleAll switches between the whole session and one turn.
func (v *WaterfallView) ToggleAll() {
	if v.all {
		v.all, v.follow = false, true
		if v.act != nil {
			v.SetWaterfall(*v.act)
		}
		return
	}
	v.ShowTurn("")
}

// Move moves the cursor by rows.
func (v *WaterfallView) Move(by int) {
	v.cursor += by
	v.clamp()
}

func (v *WaterfallView) window() (time.Time, time.Time, []controller.WaterfallSpan) {
	if v.act == nil {
		return time.Time{}, time.Time{}, nil
	}
	if v.all {
		return v.act.Window("")
	}
	return v.act.Window(v.turn)
}

func (v *WaterfallView) clamp() {
	_, _, spans := v.window()
	v.cursor = min(max(v.cursor, 0), max(len(spans)-1, 0))
}

// Selected is the span under the cursor.
func (v *WaterfallView) Selected() *controller.WaterfallSpan {
	_, _, spans := v.window()
	if v.cursor < 0 || v.cursor >= len(spans) {
		return nil
	}
	return &spans[v.cursor]
}

func spanTook(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%.1fm", d.Minutes())
	}
	return fmt.Sprintf("%.1fh", d.Hours())
}

func shortID(id string, n int) string {
	id = plain(id)
	if r := []rune(id); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return id
}

// fit cuts or pads text to exactly n columns.
func fit(text string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(text)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return text + strings.Repeat(" ", n-len(r))
}

// View renders the screen within its width and height.
func (v *WaterfallView) View() string {
	if v.err != "" {
		// Wrapped, not cut: it says why there is no timeline.
		lines := []string{v.err}
		if v.width > 12 {
			lines = strings.Split(ansi.Wordwrap(v.err, v.width-2, ""), "\n")
		}
		for i, l := range lines {
			lines[i] = healthDimStyle.Render("  " + l)
		}
		return strings.Join(lines, "\n")
	}
	if v.act == nil {
		return healthDimStyle.Render("  Reading the ledger...")
	}
	a := v.act
	width := max(v.width, 40)
	var top []string

	head := "  " + plain(a.Session.ID)
	if harness := strings.TrimSpace(plain(a.Session.Harness) + " " + plain(a.Session.HarnessVersion)); harness != "" {
		head += " · " + harness
	}
	if a.Session.Place != "" {
		head += " · " + plain(a.Session.Place)
	}
	top = append(top, healthTitleStyle.Render(fit(head, width)))
	if line := fewCallsLine(a.Spans); line != "" {
		top = append(top, healthDimStyle.Render(fit("  "+line, width)))
	}

	if len(a.NotSeen) > 0 && len(a.Spans) == 0 {
		top = append(top, "", healthDimStyle.Render(fit("  The model proxy has no record of this session's "+strings.Join(a.NotSeen, " or ")+".", width)),
			healthDimStyle.Render(fit("  It talked to its provider directly, or ran before the proxy recorded them.", width)))
		return strings.Join(top, "\n")
	}

	// The agents, each with everything under it.
	top = append(top, "", healthSectionStyle.Render(fit(fmt.Sprintf("  %-22s %-16s %11s  %-10s %7s %7s %6s %6s  %s",
		"AGENT", "KIND", "MODEL CALLS", "REASONED", "IN", "OUT", "TOOLS", "FAILED", "TOOL TIME"), width)))
	for i, ag := range a.Agents {
		// A long session starts dozens of subagents; the table keeps to a few lines so the calls keep the screen.
		if i == maxAgentRows && len(a.Agents) > maxAgentRows+1 {
			top = append(top, healthDimStyle.Render(fit(fmt.Sprintf("  ... and %d more agents (aimux timeline %s --by agent)", len(a.Agents)-i, shortID(a.Session.ID, 9)), width)))
			break
		}
		s := ag.Total
		reasoned := "-"
		if shown := s.Reasoned + s.NotReasoned; shown > 0 {
			reasoned = fmt.Sprintf("%d of %d", s.Reasoned, shown)
		} else if s.ModelCalls > 0 {
			reasoned = "not known"
		}
		toolTime := "-"
		if s.ToolTimed > 0 {
			toolTime = spanTook(time.Duration(s.ToolMs) * time.Millisecond)
			if s.ToolTimed < s.ToolCalls {
				toolTime += fmt.Sprintf(" (%d of %d)", s.ToolTimed, s.ToolCalls)
			}
		} else if s.ToolCalls > 0 {
			toolTime = "not known"
		}
		name := strings.Repeat("  ", ag.Depth) + shortID(ag.ID, 14)
		if ag.ParentAssumed {
			name += " *"
		}
		kind := plain(ag.Type)
		if kind == "" {
			kind = "-"
		}
		top = append(top, fit(fmt.Sprintf("  %-22s %-16s %11d  %-10s %7s %7s %6d %6d  %s", name, shortID(kind, 16), s.ModelCalls, reasoned,
			formatTokens(s.InputTokens+s.CachedTokens), formatTokens(s.OutputTokens), s.ToolCalls, s.ToolFailed, toolTime), width))
	}

	start, end, spans := v.window()
	title := "  Whole session"
	if !v.all {
		at := 0
		for i, t := range a.Turns {
			if t.Turn == v.turn {
				at = i + 1
			}
		}
		title = fmt.Sprintf("  Turn %d of %d", at, len(a.Turns))
	}
	if !start.IsZero() {
		title += " · " + start.Local().Format("15:04:05") + " · " + spanTook(end.Sub(start))
	}
	if v.follow && !v.all {
		title += " · following"
	}

	var bottom []string
	if n := len(a.NotReturned); n > 0 {
		word := "tool calls"
		if n == 1 {
			word = "tool call"
		}
		bottom = append(bottom, healthDimStyle.Render(fit(fmt.Sprintf("  %d %s a model asked for never came back", n, word), width)))
	}
	if a.Incomplete {
		bottom = append(bottom, healthDimStyle.Render(fit("  The ledger has lines that could not be read, so this may be short.", width)))
	}
	if sel := v.Selected(); sel != nil {
		detail := "  " + spanDetailLine(*sel)
		bottom = append(bottom, healthDimStyle.Render(fit(detail, width)))
	}

	// The rows: a label, then the bar on the axis. The label takes what the bar can spare.
	labelW := min(max(width*45/100, 30), 62)
	barW := max(width-labelW-3, 8)
	axis := fit(title, labelW+2) + healthDimStyle.Render("├"+strings.Repeat("─", max(barW-2, 0))+"┤")
	rowsRoom := v.height - len(top) - len(bottom) - 2
	if v.height <= 0 {
		rowsRoom = len(spans)
	}
	// A screen too short for the table and the rows gives the room to the rows: they are what moves.
	for rowsRoom < 3 && len(top) > 1 {
		top = top[:len(top)-1]
		rowsRoom++
	}
	rowsRoom = max(rowsRoom, 1)
	cut := len(spans) > rowsRoom && rowsRoom > 1
	if cut {
		rowsRoom-- // one line says what is above and below
	}
	first := 0
	if v.cursor >= rowsRoom {
		first = v.cursor - rowsRoom + 1
	}
	last := min(first+rowsRoom, len(spans))
	bars := controller.SpanBars(spans[first:last], start, end, barW)

	out := append(top, "", axis)
	for i, s := range spans[first:last] {
		name := plain(s.Name)
		style := spanModelStyle
		if s.Kind == controller.TimelineTool {
			style = spanToolStyle
			if name == "" {
				name = "(tool not named)"
			}
			if s.Server != "" {
				name = plain(s.Server) + ": " + name
			}
		} else {
			if name == "" {
				name = plain(s.Asked)
			}
			if name == "" {
				name = "(model not named)"
			}
			if s.Reasoned != nil && *s.Reasoned {
				name += " · reasoned"
			}
		}
		took := "?"
		if s.Timed {
			took = spanTook(s.End.Sub(s.Start))
		}
		failed := s.Outcome != "" && s.Outcome != "ok"
		note := ""
		if failed {
			style = spanFailStyle
			note = "  " + plain(cmp.Or(s.Reason, s.ErrorType, s.Outcome))
		}
		agentW := 9
		nameW := max(labelW-agentW-9, 8)
		label := fit(shortID(s.Agent, agentW-1), agentW) + fit(strings.Repeat("  ", min(s.Depth, 4))+name+note, nameW) + " " + fmt.Sprintf("%7s", took)
		label = fit(label, labelW)
		if first+i == v.cursor {
			label = spanCursorStyle.Render(label)
		}
		mark := "█"
		if bars[i].Point {
			mark = "·"
		}
		bar := strings.Repeat(" ", bars[i].From) + style.Render(strings.Repeat(mark, bars[i].Len))
		out = append(out, " "+label+"  "+bar)
	}
	if cut {
		var parts []string
		if first > 0 {
			parts = append(parts, fmt.Sprintf("↑ %d above", first))
		}
		if below := len(spans) - last; below > 0 {
			parts = append(parts, fmt.Sprintf("↓ %d more below", below))
		}
		out = append(out, healthDimStyle.Render(fit("  "+strings.Join(parts, " · ")+" (j/k)", width)))
	}
	if len(spans) == 0 {
		out = append(out, healthDimStyle.Render("  No calls in this turn."))
	}
	return strings.Join(append(out, bottom...), "\n")
}

// fewCallsLine says what a session with one or two model calls is, since a bar or two tell nothing alone: how
// many, and whether the last was answered or why it failed. Empty for a longer session.
func fewCallsLine(spans []controller.WaterfallSpan) string {
	var models []controller.WaterfallSpan
	for _, s := range spans {
		if s.Kind == controller.TimelineModel {
			models = append(models, s)
		}
	}
	if len(models) == 0 || len(models) > 2 {
		return ""
	}
	last := models[len(models)-1]
	what := "1 model call"
	if len(models) == 2 {
		what = "2 model calls; the last"
	}
	if last.Outcome != "" && last.Outcome != "ok" {
		return what + ", failed: " + plain(cmp.Or(last.Reason, last.ErrorType, last.Outcome))
	}
	return what + ", answered"
}

// spanDetailLine is the selected call's facts, why it failed first so a narrow screen keeps it: its id, the
// reason, the engine, the model asked for when another answered, the time to its first byte, what the request
// sent (its size, images and upload), the engine's request id, what asked for it, its tokens and how the ledger learned of it.
func spanDetailLine(s controller.WaterfallSpan) string {
	parts := []string{shortID(s.ID, 28)}
	add := func(ok bool, text string) {
		if ok {
			parts = append(parts, text)
		}
	}
	add(s.Reason != "", plain(s.Reason))
	add(s.Engine != "", plain(s.Engine))
	add(s.Asked != "" && s.Name != "", "asked for "+plain(s.Asked))
	add(s.TTFBMs > 0, "first byte "+spanTook(time.Duration(s.TTFBMs)*time.Millisecond))
	add(s.Request != "", s.Request)
	add(s.RequestID != "", plain(s.RequestID))
	add(s.AskedBy != "", "asked by "+shortID(s.AskedBy, 28))
	add(s.Kind == controller.TimelineModel && !s.UsageUnknown,
		fmt.Sprintf("%s in, %s cached, %s out", formatTokens(s.InputTokens), formatTokens(s.CachedTokens), formatTokens(s.OutputTokens)))
	add(s.Learned != "", plain(s.Learned))
	return strings.Join(parts, " · ")
}
