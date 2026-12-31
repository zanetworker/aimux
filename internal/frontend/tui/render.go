package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
)

// View is the frame handed to the terminal. Everything aimux draws goes through views.TerminalSafe, so
// text from a transcript, a command's output or a title can colour the screen but never act on the
// terminal (title, clipboard, cursor, clear). The live session pane is the one exception: it draws
// another program's terminal as rendered, hyperlinks included.
func (a App) View() string {
	if a.width == 0 {
		return "Loading..."
	}

	// Zoomed modes — no header, no outer status bar.
	if a.zoomed && a.sessionView != nil && a.sessionView.Active() {
		if a.splitMode {
			return a.renderSplitView()
		}
		// Full-screen whichever pane was focused
		if a.splitFocus == "trace" && a.splitTrace != nil {
			return views.TerminalSafe(a.splitTrace.View())
		}
		return a.sessionView.View()
	}
	return views.TerminalSafe(a.mainView())
}

// mainView is the frame outside a zoomed session: header, the current view, the status bar, overlays.
func (a App) mainView() string {

	// Set contextual hints based on current view
	switch a.currentView {
	case viewAgents:
		a.headerView.SetHint("Enter:open  a:attend  *:pin  B:starred  t:traces  w:timeline  c:costs  T:tasks  L:jobs  S:sessions  P:plugins  M:system  E:evals  R:profiles  C:copy-cmd  F:focus-tab  d:diff  :new:launch  x:kill  s:sort  /:filter  ?:help")
	case viewLogs:
		a.headerView.SetHint("j/k:scroll  Enter:expand  a:annotate  N:note  *:pin  C:copy-cmd  $:costs  :export  :export-otel  Esc:back")
	case viewSessions:
		hint := "j/k:nav  Enter:resume  B:toggle-perms  *:pin  t:titles  C:copy-cmd  P:path-filter  F:find-content  s:sort  /:filter  A:all  a:annotate  f:failure-mode  N:note  R:roi  I:roi-detail  d:delete  D:cleanup  p:preview"
		if a.sessionsView.ShowSubagents() {
			hint += "  H:hide-agents"
		} else {
			hint += "  H:show-agents"
		}
		hint += "  Esc:back"
		a.headerView.SetHint(hint)
	default:
		a.headerView.SetHint(a.viewKeysHint())
	}

	header := a.headerView.View()
	headerHeight := lipgloss.Height(header) // what is drawn: narrow terminals get a one-line header
	contentHeight := a.layout.ContentHeight(headerHeight)

	var content string
	switch a.currentView {
	case viewAgents:
		tableW, previewW := a.layout.AgentsSplit()
		a.agentsView.SetSize(tableW, contentHeight)
		// The preview follows the selection in Update; View has no side effects.
		if previewW == 0 { // a narrow terminal: the table alone
			content = a.agentsView.View()
			break
		}
		a.previewPane.SetSize(previewW, contentHeight)
		content = lipgloss.JoinHorizontal(lipgloss.Top,
			a.agentsView.View(),
			a.previewPane.View(),
		)
	case viewLogs:
		if a.logsView != nil {
			a.logsView.SetSize(a.width, contentHeight)
			content = a.logsView.View()
		} else {
			content = "  No logs available"
		}
	case viewCosts:
		a.costsView.SetSize(a.width, contentHeight)
		content = a.costsView.View()
	case viewTeams:
		content = a.teamsView.View()
	case viewTasks:
		a.tasksView.SetSize(a.width, contentHeight)
		content = a.tasksView.View()
	case viewTaskDiff:
		a.taskDiffView.SetSize(a.width, contentHeight)
		content = a.taskDiffView.View()
	case viewSessions:
		a.sessionsView.SetSize(a.width, contentHeight)
		content = a.sessionsView.View()
	case viewStarred:
		a.starredView.SetSize(a.width, contentHeight)
		content = a.starredView.View()
	case viewHealth:
		a.healthView.SetSize(a.width, contentHeight)
		content = a.healthView.View()
	case viewSystem:
		if a.killConfirm {
			content = lipgloss.NewStyle().Width(a.width).Render(a.killPrompt)
			a.statusHint = ""
			break
		}
		a.systemView.SetSize(a.width, contentHeight)
		content = a.systemView.View()
	case viewEvals:
		a.evalsView.SetSize(a.width, contentHeight)
		content = a.evalsView.View()
	case viewJobs:
		a.jobsView.SetSize(a.width, contentHeight)
		content = a.jobsView.View()
	case viewProfiles:
		a.profilesView.SetSize(a.width, contentHeight)
		content = a.profilesView.View()
	case viewWaterfall:
		a.waterfallView.SetSize(a.width, contentHeight)
		content = a.waterfallView.View()
	case viewPlugin:
		if a.pluginView != nil {
			a.pluginView.SetSize(a.width, contentHeight)
			content = a.pluginView.View()
		} else {
			content = "  No plugin selected"
		}
	case viewHelp:
		a.helpView.SetSize(a.width, contentHeight)
		content = a.helpView.View()
	}

	statusBar := a.renderStatusBar()

	// Fit content to exact available height: pad if short, truncate if long
	availableHeight := a.height - headerHeight - 1
	if availableHeight < 1 {
		availableHeight = 1
	}
	lines := strings.Split(content, "\n")
	if len(lines) > availableHeight {
		lines = lines[:availableHeight]
	}
	for len(lines) < availableHeight {
		lines = append(lines, "")
	}
	content = strings.Join(lines, "\n")

	result := header + "\n" + content + "\n" + statusBar

	// Overlay the launcher if active
	if a.launcherActive && a.launcherView != nil {
		a.launcherView.SetSize(a.width, a.height)
		return a.launcherView.View()
	}

	// Overlay the plugin picker if active
	if a.pluginPickerMode && a.pluginPicker != nil {
		a.pluginPicker.SetSize(a.width, a.height)
		return header + "\n" + a.pluginPicker.View()
	}

	return result
}

// renderSplitView renders the split layout: live trace (left) + session (right).

func (a App) renderSplitView() string {
	leftW := a.width * 40 / 100
	rightW := a.width - leftW - 1 // -1 for divider

	contentH := a.height - 1 // reserve 1 for status bar

	// Resize panes
	if a.splitTrace != nil {
		a.splitTrace.SetSize(leftW, contentH-2) // -2 for trace header + status
	}
	a.sessionView.SetSize(rightW, contentH)

	// Styles for pane headers
	focusedHeaderStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#111827")).
		Background(lipgloss.Color("#5F87FF"))
	unfocusedHeaderStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#9CA3AF")).
		Background(lipgloss.Color("#1E293B"))
	dividerStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#374151"))

	// Left pane: trace
	var leftLines []string
	traceHeaderStyle := unfocusedHeaderStyle
	if a.splitFocus == "trace" {
		traceHeaderStyle = focusedHeaderStyle
	}
	// Show data source indicator in trace header
	traceLabel := " TRACE [FILE] "
	if a.sessionView != nil && a.sessionView.Agent() != nil && a.sessionView.Agent().Location == "remote" {
		traceLabel = " TRACE [OTEL] "
		if a.otelReceiver != nil {
			_, logs, _ := a.otelReceiver.Stats()
			if logs > 0 {
				traceLabel = fmt.Sprintf(" TRACE [OTEL] (%d spans) ", logs)
			}
		}
	} else if a.otelReceiver != nil {
		_, logs, _ := a.otelReceiver.Stats()
		if logs > 0 {
			traceLabel = fmt.Sprintf(" TRACE [FILE] (otel:%d) ", logs)
		}
	}
	traceHeader := traceHeaderStyle.Render(padRight(traceLabel, leftW))
	leftLines = append(leftLines, traceHeader)

	if a.splitTrace != nil {
		traceContent := a.splitTrace.View()
		leftLines = append(leftLines, strings.Split(traceContent, "\n")...)
	} else {
		leftLines = append(leftLines, lipgloss.NewStyle().Foreground(colorMuted).Render("  No trace data"))
	}

	// Pad left pane to fill height
	for len(leftLines) < contentH {
		leftLines = append(leftLines, "")
	}
	if len(leftLines) > contentH {
		leftLines = leftLines[:contentH]
	}

	// Right pane: session (rendered by SessionView with its own header/status)
	var sessionContent string
	if a.splitLoading {
		// Show loading placeholder while session is connecting
		sessionContent = lipgloss.Place(
			rightW, contentH,
			lipgloss.Center, lipgloss.Center,
			lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280")).Render("Loading session..."),
		)
	} else {
		sessionContent = a.sessionView.View()
	}
	rightLines := strings.Split(sessionContent, "\n")
	// Replace session header with our focused/unfocused version
	sessionHeaderStyle := unfocusedHeaderStyle
	if a.splitFocus == "session" {
		sessionHeaderStyle = focusedHeaderStyle
	}
	agentName := "(session)"
	if a.sessionView.Agent() != nil {
		agentName = a.sessionView.Agent().ShortProject()
	}
	rightLines[0] = views.TerminalSafe(sessionHeaderStyle.Render(padRight(" SESSION: "+agentName+" ", rightW)))

	// Pad right pane
	for len(rightLines) < contentH {
		rightLines = append(rightLines, "")
	}
	if len(rightLines) > contentH {
		rightLines = rightLines[:contentH]
	}

	// Join left and right with divider
	divider := dividerStyle.Render("│")
	var b strings.Builder
	for i := 0; i < contentH; i++ {
		left := leftLines[i]
		right := ""
		if i < len(rightLines) {
			right = rightLines[i]
		}
		// Pad left to exact width
		leftPad := leftW - lipgloss.Width(left)
		if leftPad > 0 {
			left += strings.Repeat(" ", leftPad)
		}
		b.WriteString(views.TerminalSafe(left)) // the trace half is aimux's; the session half passes through
		b.WriteString(divider)
		b.WriteString(right)
		b.WriteString("\n")
	}

	// Status bar
	badge := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#111827")).
		Background(lipgloss.Color("#5F87FF")).
		Render(" aimux ")
	focus := a.splitFocus
	hintStyle := lipgloss.NewStyle().Foreground(colorMuted)
	var focusHint string
	if a.statusHint != "" {
		// Show export menu or other status messages
		focusHint = " " + a.statusHint
	} else if a.commandMode {
		focusHint = " :" + a.commandInput.BeforeCursor() + "█" + a.commandInput.AfterCursor()
	} else if focus == "trace" && a.splitTrace != nil && a.splitTrace.NoteMode() {
		noteText, noteTurn := a.splitTrace.NoteInput()
		noteStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Bold(true)
		focusHint = noteStyle.Render(fmt.Sprintf(" Note [Turn %d]: ", noteTurn)) + noteText + noteStyle.Render("|")
	} else if focus == "trace" {
		focusHint = " [TRACE] j/k:turns  a:annotate  N:note  $:costs  e:export"
	} else {
		focusHint = " [SESSION] typing goes to agent"
	}
	hints := hintStyle.Render(focusHint + "  Tab:switch  Ctrl+b:toggle-perms  Ctrl+f:fullscreen  Ctrl+]:exit")
	statusGap := a.width - lipgloss.Width(badge) - lipgloss.Width(hints)
	if statusGap < 0 {
		statusGap = 0
	}
	b.WriteString(views.TerminalSafe(badge + hints + strings.Repeat(" ", statusGap)))

	return b.String()
}

func padRight(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// helpKeysHint is the help view's keys, shown in its header and on its bottom
// line: j/k scroll, and Esc or q go back to the list (q quits only from the
// list; :quit quits from anywhere).
const helpKeysHint = "j/k:scroll  Esc/q:back  :quit"

// Each view's keys, shown in its header and on its bottom line (viewKeysHint).
// The agent list, the trace and the sessions list have hints of their own.
const (
	costsKeysHint            = "Esc:back  ?:help"
	teamsKeysHint            = "Esc:back  ?:help"
	tasksKeysHint            = "j/k:nav  Enter:open  d:diff  r:round  R:retry  D:drop  g/G:top/bottom  Esc:back"
	starredKeysHint          = "j/k:nav  Enter:resume  C:copy-cmd  *:unpin  s:sort  p:preview  Esc:back"
	healthKeysHint           = "Esc:back  :health to refresh"
	pluginKeysHint           = "j/k:scroll  d/u:page  r:refresh  Esc:back"
	evalsPatternsKeysHint    = "j/k:move  Enter:open  f:fixes  r:review  w:window  Esc:back"
	evalsFixKeysHint         = "p:propose/revise  n:note  y:approve  x:drop  c:copy brief  A:applied  J/K:scroll  Esc:back"
	evalsInputKeysHint       = "Enter:keep  Esc:cancel"
	evalsCorrectionsKeysHint = "j/k:move  Enter:read  J/K:scroll  y:keep  x:drop  t:type  space:mark  s:session  w:window  Esc:back"
	evalsPickKeysHint        = "j/k:move  Enter:pick  Esc:cancel"
	evalsReadingKeysHint     = "y:keep  x:drop  t:type  j/k:next/previous  J/K:scroll  s:session  Esc:list"
	systemOverviewKeysHint   = "j/k:move  Enter:open  a:act  1-7:page  r:refresh  Esc:back"
	systemPageKeysHint       = "j/k:scroll  d/u:page  1-7:page  r:refresh  Esc:overview"
	jobsKeysHint             = "j/k:move  Enter:log  R:run  p:pause/resume  r:refresh  Esc:back"
	jobLogKeysHint           = "j/k:scroll  d/u:page  g/G:top/end  r:refresh  Esc:jobs"
	profilesKeysHint         = "j/k:move  r:refresh  Esc:back"
	waterfallKeysHint        = "j/k:move  Enter:trace  [/]:turn  0:all  r:refresh  Esc:back"
)

// viewKeysHint is the current view's keys for both its header and its bottom
// line; "" for the views with hints of their own (agents, logs, sessions).
func (a App) viewKeysHint() string {
	switch a.currentView {
	case viewCosts:
		return costsKeysHint
	case viewTeams:
		return teamsKeysHint
	case viewTasks:
		if a.taskAction != nil { // the question, in the header and the footer, until it is answered
			return a.taskAction.question
		}
		return tasksKeysHint
	case viewTaskDiff:
		return a.taskDiffView.KeysHint()
	case viewStarred:
		return starredKeysHint
	case viewHealth:
		return healthKeysHint
	case viewPlugin:
		return pluginKeysHint
	case viewSystem:
		if a.killConfirm {
			return "n:cancel"
		}
		if a.commandMode {
			return "Esc:exit-command"
		}
		if a.systemView.Page() == "" {
			c := a.systemView.Confirm()
			if c == nil {
				return systemOverviewKeysHint
			}
			switch {
			case c.Busy || c.Result != "":
				return "Esc:close  j/k:scroll"
			case c.Second:
				return "y:confirm  n/Esc:cancel  j/k:scroll"
			default:
				return "y:apply  n/Esc:cancel  j/k:scroll"
			}
		}
		return systemPageKeysHint
	case viewEvals:
		switch {
		case a.evalsView.Picking():
			return evalsPickKeysHint
		case a.evalsView.Typing():
			return evalsInputKeysHint
		case a.evalsView.Level() == views.EvalsFix:
			return evalsFixKeysHint
		case a.evalsView.Reading():
			return evalsReadingKeysHint
		case a.evalsView.Level() == views.EvalsPatterns:
			return evalsPatternsKeysHint
		}
		return evalsCorrectionsKeysHint
	case viewJobs:
		if a.jobsView.LogOf() != "" {
			return jobLogKeysHint
		}
		return jobsKeysHint
	case viewProfiles:
		return profilesKeysHint
	case viewWaterfall:
		return waterfallKeysHint
	case viewHelp:
		return helpKeysHint
	}
	return ""
}

func (a App) renderStatusBar() string {
	if a.commandMode {
		return lipgloss.NewStyle().
			Background(lipgloss.Color("#111827")).
			Width(a.width).
			Render(fitEnd(lipgloss.NewStyle(). // keeps the end, where the cursor is
								Foreground(colorLogo).
								Bold(true).
								Render(" :")+a.commandInput.BeforeCursor()+lipgloss.NewStyle().
								Foreground(colorLogo).Render("█")+a.commandInput.AfterCursor(), a.width))
	}
	if a.filterMode {
		return lipgloss.NewStyle().
			Background(lipgloss.Color("#111827")).
			Width(a.width).
			Render(fitEnd(lipgloss.NewStyle().
				Foreground(colorWaiting).
				Bold(true).
				Render(" /")+a.filterInput.BeforeCursor()+lipgloss.NewStyle().
				Foreground(colorWaiting).Render("█")+a.filterInput.AfterCursor(), a.width))
	}
	if a.currentView == viewLogs && a.logsView != nil && a.logsView.NoteMode() {
		noteText, noteTurn := a.logsView.NoteInput()
		return lipgloss.NewStyle().
			Background(lipgloss.Color("#111827")).
			Width(a.width).
			Render(fitEnd(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#F59E0B")).
				Bold(true).
				Render(fmt.Sprintf(" Note [Turn %d]: ", noteTurn))+noteText+lipgloss.NewStyle().
				Foreground(lipgloss.Color("#F59E0B")).Render("|"), a.width))
	}

	var hints string
	if a.statusHint != "" {
		hintColor := colorWaiting
		if strings.Contains(a.statusHint, "failed") || strings.Contains(a.statusHint, "Error") {
			hintColor = lipgloss.Color("#EF4444") // red for errors
		}
		// Cut in the middle: a prompt's choices ("y:confirm  n:cancel") are at its end.
		hints = " " + lipgloss.NewStyle().Foreground(hintColor).Bold(true).Render(fitMiddle(a.statusHint, a.width-1))
	} else if a.currentView == viewLogs {
		hints = " j/k:turns  Enter:expand  a:annotate  N:note  $:costs  /:filter  :export  :export-otel  Esc:back"
	} else if a.currentView == viewSessions {
		hints = " j/k:nav  Enter:resume  C:copy-cmd  F:find-content  s:sort  /:filter  A:all  a:annotate  f:failure-mode  N:note  d:delete  D:cleanup  p:preview  Esc:back"
		if a.sessionsView.HasActiveFilter() {
			hints += "  [Esc clears filter]"
		}
	} else if keys := a.viewKeysHint(); keys != "" {
		hints = " " + keys
	} else {
		// Show group hint if selected agent is grouped
		selected := a.agentsView.Selected()
		if selected != nil && selected.GroupCount > 1 {
			hints = fmt.Sprintf(" x%d = %d grouped  Enter:open  F:focus-tab  t:traces  c:costs  T:tasks  L:jobs  S:sessions  M:system  E:evals  R:profiles  x:kill  ?:help",
				selected.GroupCount, selected.GroupCount)
		} else {
			hints = " j/k:nav  Enter:open  t:traces  c:costs  T:tasks  L:jobs  S:sessions  M:system  E:evals  R:profiles  s:sort  ?:help  q:quit"
		}
		if a.filterInput.Value() != "" { // first, so a narrow terminal cuts hints, not the filter
			hints = fmt.Sprintf(" [filter: %s] ", a.filterInput.Value()) + hints
		}
	}
	return lipgloss.NewStyle().
		Foreground(colorIdle).
		Background(lipgloss.Color("#111827")).
		Width(a.width).
		Render(ansi.Truncate(hints, a.width, "…")) // one line: Width would wrap it
}

// activeTraceTurns returns turns from whichever trace view is active:
// standalone logs view (via `l`) or split trace pane (via Enter).

// previewShown reports whether the agents view draws the preview (from 100
// columns wide; Layout.AgentsSplit).
func (a App) previewShown() bool {
	_, preview := a.layout.AgentsSplit()
	return preview > 0
}

// fitMiddle cuts a message to width in the middle, keeping its start and its
// end (a prompt's choices, "y:confirm  n:cancel", are at its end).
func fitMiddle(s string, width int) string {
	w := ansi.StringWidth(s)
	if w <= width {
		return s
	}
	tail := min(width/2, 24)
	head := width - tail - 1
	return ansi.Truncate(s, head, "") + "…" + ansi.TruncateLeft(s, w-tail, "")
}

// fitEnd cuts a line being typed to width from the left, keeping its end,
// where the cursor is.
func fitEnd(s string, width int) string {
	w := ansi.StringWidth(s)
	if w <= width {
		return s
	}
	return "…" + ansi.TruncateLeft(s, w-width+1, "")
}
