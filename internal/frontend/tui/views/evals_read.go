package views

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// StartReading opens the selected correction to read, full screen, and says which correction's context to read.
func (v *EvalsView) StartReading() (string, bool) {
	if v.level == EvalsPatterns || v.row >= len(v.items) {
		return "", false
	}
	v.reading, v.detail = true, 0
	return v.items[v.row].CaseKey, true
}

// AdvancePast asks the view to move past the correction with this key when the list is next read, if it is still on
// the row then (a keep leaves it listed; a retype takes it out of the pattern, and the next one is already there).
func (v *EvalsView) AdvancePast(key string) { v.advance = key }

// Reading says whether a correction is open to read.
func (v *EvalsView) Reading() bool { return v.reading }

// ReadingKey is the correction open to read, or "" when none is.
func (v *EvalsView) ReadingKey() string {
	if !v.reading || v.row >= len(v.items) {
		return ""
	}
	return v.items[v.row].CaseKey
}

// NeedsContext says the open correction's context is not read yet, and which correction it is.
func (v *EvalsView) NeedsContext() (string, bool) {
	key := v.ReadingKey()
	return key, key != "" && key != v.ctxKey
}

// Correction is the listed correction with this case key.
func (v *EvalsView) Correction(key string) (evals.Correction, bool) {
	for _, c := range v.items {
		if c.CaseKey == key {
			return c, true
		}
	}
	return evals.Correction{}, false
}

// SetContext takes a correction's context; one read for a correction no longer open is dropped.
func (v *EvalsView) SetContext(key string, ctx controller.CorrectionContext) {
	if key != v.ReadingKey() {
		return
	}
	v.ctx, v.ctxKey = &ctx, key
}

// readingLines draws the open correction: a header, its context in sections, and the question the owner decides.
func (v *EvalsView) readingLines() []string {
	if v.row >= len(v.items) {
		return []string{healthDimStyle.Render("  Nothing to read here.")}
	}
	c := v.items[v.row]
	ft := "no type yet"
	if c.FailureType != nil {
		ft = *c.FailureType
	}
	label := ft
	if c.Kind == evals.KindPreference {
		label = "preference"
	}
	proposed := ""
	if v.reviews[c.CaseKey].By == "sort" {
		proposed = systemWarnStyle.Render(" (proposed)")
	}
	width := max(30, v.width)
	if v.width == 0 {
		width = 100
	}
	head := fmt.Sprintf("%s · %d of %d · %s · %s", plain(label), v.row+1, len(v.items), c.CapturedAt.Local().Format("Jan 02 15:04"), plain(c.Project))
	top := []string{healthTitleStyle.Render(head) + proposed + "  " + statusStyled(v.status(c))}
	ctx := controller.CorrectionContext{Asked: c.Request, Answer: c.WrongResponse.Excerpt, YouSaid: c.Said.Text}
	note := "Reading the transcript..."
	if v.ctx != nil {
		ctx, note = *v.ctx, v.ctx.Missing
	}
	if note != "" {
		top = append(top, healthDimStyle.Render("  "+note))
	}
	section := func(title string) string {
		rule := max(0, width-lipgloss.Width(title)-5)
		return healthDimStyle.Render("── ") + healthTitleStyle.Render(title) + healthDimStyle.Render(" "+strings.Repeat("─", rule))
	}
	answered := "THE AGENT ANSWERED"
	if ctx.Turn > 0 {
		answered += fmt.Sprintf(" · turn %d", ctx.Turn)
	}
	if len(ctx.Tools) > 0 {
		answered += " · " + strings.Join(ctx.Tools, ", ")
	}
	var body []string
	body = append(body, section("YOU ASKED"))
	body = append(body, wrapPlain(controller.SaidText(ctx.Asked), width-2)...)
	body = append(body, "", section(answered))
	body = append(body, markdownWrapped(ctx.Answer, width-2)...)
	if ctx.Excerpt != "" {
		body = append(body, "", section("THE PART THE DETECTOR PICKED"))
		body = append(body, wrapPlain(ctx.Excerpt, width-2)...)
	}
	body = append(body, "", section("YOU SAID"))
	body = append(body, wrapPlain(controller.SaidText(ctx.YouSaid), width-2)...)
	if ctx.Then != "" {
		body = append(body, "", section("THEN THE AGENT"))
		body = append(body, markdownWrapped(ctx.Then, width-2)...)
	}
	question := []string{"", section(fmt.Sprintf("IS THIS A %s MISTAKE?", plain(label))),
		"  " + systemWarnStyle.Render("y keep") + healthDimStyle.Render(" (a real mistake)   ") + "x drop" + healthDimStyle.Render(" (not one)   ") +
			"t other type" + healthDimStyle.Render("   j/k next/previous   J/K scroll   Esc list")}
	// The header and the question stay; the body scrolls between them.
	room := len(body)
	if v.height > 0 {
		room = max(3, v.height-len(top)-len(question))
	}
	off := clamp(v.detail, 0, max(0, len(body)-room))
	v.detail = off
	end := min(len(body), off+room)
	out := append(top, body[off:end]...)
	return append(out, question...)
}

// wrapPlain wraps text to width, one string per line, each indented by two spaces.
func wrapPlain(text string, width int) []string {
	var out []string
	for _, l := range strings.Split(lipgloss.NewStyle().Width(max(10, width)).Render(strings.Join(strings.Fields(plain(text)), " ")), "\n") {
		out = append(out, "  "+strings.TrimRight(l, " "))
	}
	return out
}

// markdownWrapped renders Markdown to width: prose lines wrapped first (the renderer cuts long lines), code blocks
// and tables left as they are; each line indented by two spaces.
func markdownWrapped(text string, width int) []string {
	width = max(10, width)
	var lines []string
	fence := false
	for _, l := range strings.Split(text, "\n") {
		l = plain(l)
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			fence = !fence
			lines = append(lines, l)
			continue
		}
		l = strings.TrimRight(l, " \t") // trailing spaces (a hard break, padding) would read as an indent to the renderer
		if fence || strings.HasPrefix(t, "|") || lipgloss.Width(l) <= width {
			lines = append(lines, l)
			continue
		}
		for _, w := range strings.Split(lipgloss.NewStyle().Width(width).Render(l), "\n") {
			lines = append(lines, strings.TrimRight(w, " ")) // padding would read as an indent to the renderer
		}
	}
	rendered := renderMarkdownLines(lines, width)
	out := make([]string, len(rendered))
	for i, l := range rendered {
		out[i] = "  " + strings.TrimRight(strings.TrimPrefix(l, "    "), " ") // the renderer indents by four; the page by two
	}
	return out
}
