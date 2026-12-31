package views

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/controller"
)

var (
	helpTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7C3AED"))
	helpKeyStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#06B6D4"))
	helpDescStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#E5E7EB"))
	helpDimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
)

// HelpView renders the help overlay.
type HelpView struct {
	width        int
	height       int
	offset       int
	hooksMissing bool
}

// SetHooksMissing adds, muted under the status icons, that permission
// alerts need the hooks (controller.HooksHint).
func (v *HelpView) SetHooksMissing(missing bool) {
	v.hooksMissing = missing
}

// NewHelpView creates a new HelpView.
func NewHelpView() *HelpView {
	return &HelpView{}
}

// SetSize sets the available width and height.
func (v *HelpView) SetSize(w, h int) {
	v.width = w
	v.height = h
}

// Scroll moves the first visible help line.
func (v *HelpView) Scroll(lines int) { v.offset += lines }

// View renders the help screen.
func (v *HelpView) View() string {
	var b strings.Builder

	activeStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E")).Bold(true)
	idleStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))
	waitingStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Bold(true)
	unknownStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))

	b.WriteString(helpTitleStyle.Render("Status Icons"))
	b.WriteString("\n")
	v.writeHelp(&b, activeStyle.Render("▶")+" working", "Running a turn")
	v.writeHelp(&b, idleStyle.Render("■")+" idle", "Open, waiting for your next message")
	v.writeHelp(&b, waitingStyle.Render("⏸")+" needs you", "A permission prompt waits (alerts: aimux remote hooks install)")
	errorStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Bold(true)
	v.writeHelp(&b, errorStyle.Render("✕")+" Error", "Agent crashed or context overflow")
	v.writeHelp(&b, unknownStyle.Render("?")+" Unknown", "Agent status could not be determined")
	if v.hooksMissing {
		b.WriteString(unknownStyle.Render("  "+controller.HooksHint) + "\n")
	}
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Agent List"))
	b.WriteString("\n")
	v.writeHelp(&b, "j/k", "Move cursor down/up")
	v.writeHelp(&b, "Enter", "Open split view (trace + session)")
	v.writeHelp(&b, "t", "Open trace viewer (full screen)")
	v.writeHelp(&b, "w", "Open the timeline: every model and tool call on a clock, from the ledger")
	v.writeHelp(&b, "c", "Cost dashboard")
	v.writeHelp(&b, "T", "Tasks: the queue on this machine, and Kubernetes agents' tasks")
	v.writeHelp(&b, "L", "Recurring jobs: what failed and why, and each job's log (also :jobs)")
	v.writeHelp(&b, "S", "Sessions browser (past sessions)")
	v.writeHelp(&b, "M / H", "System: what is worth a look, harnesses and sandboxes, services, proxy, engines")
	v.writeHelp(&b, "E", "Evals: your corrections by pattern, read whole, reviewed in place (also :evals)")
	v.writeHelp(&b, "R", "Profiles: every profile, what each means in plain words, how to start it")
	v.writeHelp(&b, "M", "System: services, model proxy, engines, model calls")
	v.writeHelp(&b, ":new / :n", "Launch new agent (provider, dir, options)")
	v.writeHelp(&b, "x", "Kill selected agent (with confirmation)")
	v.writeHelp(&b, "s", "Sort: cycle Name/Cost/Age/Model/PID")
	v.writeHelp(&b, "m", "Mute/unmute agent notifications")
	v.writeHelp(&b, "/", "Filter agents by name, dir, model")
	v.writeHelp(&b, "Esc", "Clear filter / go back")
	v.writeHelp(&b, "g/G", "Jump to top / bottom")
	v.writeHelp(&b, "?", "This help screen")
	v.writeHelp(&b, "a", "Attend: jump to next agent needing attention")
	v.writeHelp(&b, "o", "Toggle archived agents visibility")
	v.writeHelp(&b, "*", "Star/pin selected session")
	v.writeHelp(&b, "B", "Starred sessions view")
	v.writeHelp(&b, "C", "Copy the session's resume command to the clipboard")
	v.writeHelp(&b, "F", "Focus the agent's own terminal pane (iTerm2)")
	v.writeHelp(&b, "d", "Toggle git diff preview in right panel (from 100 columns wide)")
	v.writeHelp(&b, "Tab", "Expand or collapse the selected session's process group")
	v.writeHelp(&b, "q", "Quit aimux")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Split View (Enter on agent)"))
	b.WriteString("\n")
	v.writeHelp(&b, "Tab", "Switch focus: TRACE <-> SESSION")
	v.writeHelp(&b, "Ctrl+f", "Toggle fullscreen / split view")
	v.writeHelp(&b, "Ctrl+g", "Exit back to agent list")
	b.WriteString(helpDimStyle.Render("  When TRACE focused: j/k, Enter, +, / work on turns") + "\n")
	b.WriteString(helpDimStyle.Render("  When SESSION focused: all keys go to the agent") + "\n")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Trace Viewer"))
	b.WriteString("\n")
	v.writeHelp(&b, "Enter", "Expand/collapse turn")
	v.writeHelp(&b, "Space / n / p", "Next / next / previous turn")
	b.WriteString(helpDimStyle.Render("  Scrolling within expanded turn:") + "\n")
	v.writeHelp(&b, "j / k", "1 line down / up")
	v.writeHelp(&b, "J / K", "10 lines down / up")
	v.writeHelp(&b, "d / u", "Half page down / up")
	v.writeHelp(&b, "g / G", "First / last turn")
	v.writeHelp(&b, "c", "Collapse all turns")
	v.writeHelp(&b, "/", "Search turns by keyword, Esc to clear")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Annotations (in trace viewer)"))
	b.WriteString("\n")
	v.writeHelp(&b, "a", "Annotate: cycle GOOD -> BAD -> WASTE -> remove")
	b.WriteString(helpDimStyle.Render("  Labels appear as colored badges in the turn header.") + "\n")
	b.WriteString(helpDimStyle.Render("  Annotations auto-save to ~/.aimux/evaluations/") + "\n")
	b.WriteString(helpDimStyle.Render("  Use :export to write all turns + labels as JSONL.") + "\n")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Commands"))
	b.WriteString("\n")
	v.writeHelp(&b, ":new / :n", "Launch new agent")
	v.writeHelp(&b, ":export", "Export trace + annotations as JSONL")
	v.writeHelp(&b, ":instances :i", "Agent list")
	v.writeHelp(&b, ":logs :l", "Trace viewer")
	v.writeHelp(&b, ":teams :t", "Teams overview")
	v.writeHelp(&b, ":costs :c", "Cost dashboard")
	v.writeHelp(&b, ":jobs", "Your recurring jobs: which failed, when each last ran, their logs")
	v.writeHelp(&b, ":health", "The Health screen by itself (providers + infra); also a section of System")
	v.writeHelp(&b, ":system", "Services, model proxy, engines and roles, model calls")
	v.writeHelp(&b, ":quit :q", "Quit")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Providers"))
	b.WriteString("\n")
	v.writeHelp(&b, "Claude", "Full support (discover, embed, resume, trace, eval)")
	v.writeHelp(&b, "Codex", "Full support (discover, resume, trace)")
	v.writeHelp(&b, "K8s", "Discovery via Redis, spawn, tasks, health")

	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if v.height > 0 {
		v.offset = max(0, min(v.offset, len(lines)-v.height))
		lines = lines[v.offset:min(len(lines), v.offset+v.height)]
	}
	return strings.Join(lines, "\n")
}

// writeHelp writes one key and its description. A description longer than the
// width left after the key column wraps, its next lines under its first.
func (v *HelpView) writeHelp(b *strings.Builder, key, desc string) {
	const keyCol = 2 + 18
	b.WriteString("  ")
	b.WriteString(helpKeyStyle.Render(padRight(key, 18)))
	lines := []string{desc}
	if room := v.width - keyCol; room > 10 { // no width set: room is negative, no wrap
		lines = strings.Split(ansi.Wordwrap(desc, room, ""), "\n")
	}
	for i, line := range lines {
		if i > 0 {
			b.WriteString("\n" + strings.Repeat(" ", keyCol))
		}
		// Each line styled alone: a multi-line block would pad every line to
		// its widest.
		b.WriteString(helpDescStyle.Render(line))
	}
	b.WriteString("\n")
}
