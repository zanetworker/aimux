package views

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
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

// View renders the help screen.
func (v *HelpView) View() string {
	var b strings.Builder

	activeStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E")).Bold(true)
	idleStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))
	waitingStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Bold(true)
	unknownStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))

	b.WriteString(helpTitleStyle.Render("Status Icons"))
	b.WriteString("\n")
	writeHelp(&b, activeStyle.Render("▶")+" working", "Running a turn")
	writeHelp(&b, idleStyle.Render("■")+" idle", "Open, waiting for your next message")
	writeHelp(&b, waitingStyle.Render("⏸")+" needs you", "A permission prompt waits (alerts: aimux remote hooks install)")
	errorStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Bold(true)
	writeHelp(&b, errorStyle.Render("✕")+" Error", "Agent crashed or context overflow")
	writeHelp(&b, unknownStyle.Render("?")+" Unknown", "Agent status could not be determined")
	if v.hooksMissing {
		b.WriteString(unknownStyle.Render("  "+controller.HooksHint) + "\n")
	}
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Agent List"))
	b.WriteString("\n")
	writeHelp(&b, "j/k", "Move cursor down/up")
	writeHelp(&b, "Enter", "Open split view (trace + session)")
	writeHelp(&b, "t", "Open trace viewer (full screen)")
	writeHelp(&b, "w", "Open the timeline: every model and tool call on a clock, from the ledger")
	writeHelp(&b, "c", "Cost dashboard")
	writeHelp(&b, "T", "Tasks view")
	writeHelp(&b, "S", "Sessions browser (past sessions)")
	writeHelp(&b, "M / H", "System: what is worth a look, harnesses and sandboxes, services, proxy, engines")
	writeHelp(&b, "R", "Profiles: every profile, what each means in plain words, how to start it")
	writeHelp(&b, "M", "System: services, model proxy, engines, model calls")
	writeHelp(&b, ":new / :n", "Launch new agent (provider, dir, options)")
	writeHelp(&b, "x", "Kill selected agent (with confirmation)")
	writeHelp(&b, "s", "Sort: cycle Name/Cost/Age/Model/PID")
	writeHelp(&b, "m", "Mute/unmute agent notifications")
	writeHelp(&b, "/", "Filter agents by name, dir, model")
	writeHelp(&b, "Esc", "Clear filter / go back")
	writeHelp(&b, "g/G", "Jump to top / bottom")
	writeHelp(&b, "?", "This help screen")
	writeHelp(&b, "a", "Attend: jump to next agent needing attention")
	writeHelp(&b, "o", "Toggle archived agents visibility")
	writeHelp(&b, "*", "Star/pin selected session")
	writeHelp(&b, "B", "Starred sessions view")
	writeHelp(&b, "C", "Copy session ID to clipboard")
	writeHelp(&b, "F", "Focus the agent's own terminal pane (iTerm2)")
	writeHelp(&b, "d", "Toggle git diff preview in right panel")
	writeHelp(&b, "Tab", "Switch focus to preview panel")
	writeHelp(&b, "q", "Quit aimux")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Split View (Enter on agent)"))
	b.WriteString("\n")
	writeHelp(&b, "Tab", "Switch focus: TRACE <-> SESSION")
	writeHelp(&b, "Ctrl+f", "Toggle fullscreen / split view")
	writeHelp(&b, "Ctrl+g", "Exit back to agent list")
	b.WriteString(helpDimStyle.Render("  When TRACE focused: j/k, Enter, +, / work on turns\n"))
	b.WriteString(helpDimStyle.Render("  When SESSION focused: all keys go to the agent\n"))
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Trace Viewer"))
	b.WriteString("\n")
	writeHelp(&b, "Enter", "Expand/collapse turn")
	writeHelp(&b, "Space / n / p", "Next / next / previous turn")
	b.WriteString(helpDimStyle.Render("  Scrolling within expanded turn:\n"))
	writeHelp(&b, "j / k", "1 line down / up")
	writeHelp(&b, "J / K", "10 lines down / up")
	writeHelp(&b, "d / u", "Half page down / up")
	writeHelp(&b, "g / G", "First / last turn")
	writeHelp(&b, "c", "Collapse all turns")
	writeHelp(&b, "/", "Search turns by keyword, Esc to clear")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Annotations (in trace viewer)"))
	b.WriteString("\n")
	writeHelp(&b, "a", "Annotate: cycle GOOD -> BAD -> WASTE -> remove")
	b.WriteString(helpDimStyle.Render("  Labels appear as colored badges in the turn header.\n"))
	b.WriteString(helpDimStyle.Render("  Annotations auto-save to ~/.aimux/evaluations/\n"))
	b.WriteString(helpDimStyle.Render("  Use :export to write all turns + labels as JSONL.\n"))
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Commands"))
	b.WriteString("\n")
	writeHelp(&b, ":new / :n", "Launch new agent")
	writeHelp(&b, ":export", "Export trace + annotations as JSONL")
	writeHelp(&b, ":instances :i", "Agent list")
	writeHelp(&b, ":logs :l", "Trace viewer")
	writeHelp(&b, ":teams :t", "Teams overview")
	writeHelp(&b, ":costs :c", "Cost dashboard")
	writeHelp(&b, ":health", "The Health screen by itself (providers + infra); also a section of System")
	writeHelp(&b, ":system", "Services, model proxy, engines and roles, model calls")
	writeHelp(&b, ":quit :q", "Quit")
	b.WriteString("\n")

	b.WriteString(helpTitleStyle.Render("Providers"))
	b.WriteString("\n")
	writeHelp(&b, "Claude", "Full support (discover, embed, resume, trace, eval)")
	writeHelp(&b, "Codex", "Full support (discover, resume, trace)")
	writeHelp(&b, "K8s", "Discovery via Redis, spawn, tasks, health")

	return b.String()
}

func writeHelp(b *strings.Builder, key, desc string) {
	b.WriteString("  ")
	b.WriteString(helpKeyStyle.Render(padRight(key, 18)))
	b.WriteString(helpDescStyle.Render(desc))
	b.WriteString("\n")
}
