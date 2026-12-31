package views

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/controller"
)

var (
	colorLogo       = lipgloss.Color("#5F87FF")
	colorActive     = lipgloss.Color("#22C55E")
	colorIdle       = lipgloss.Color("#6B7280")
	colorWaiting    = lipgloss.Color("#F59E0B")
	colorCost       = lipgloss.Color("#34D399")
	colorInfoBox    = lipgloss.Color("#1C1C2E")
	colorInfoBorder = lipgloss.Color("#3B3B5C")
	colorHeaderText = lipgloss.Color("#E5E7EB")
	colorMutedText  = lipgloss.Color("#9CA3AF")
	colorCrumb      = lipgloss.Color("#5F87FF")
	colorCrumbSep   = lipgloss.Color("#374151")
)

// ASCII art logo for the right side of the header.
var asciiLogo = []string{
	"       _                    ",
	"  __ _(_)_ __ _  ___ __    ",
	" / _` | | '  \\ || \\ \\ /   ",
	" \\__,_|_|_|_|_\\_,_/_\\_\\   ",
}

// HeaderView renders a header with info boxes and ASCII logo.
type HeaderView struct {
	agents   []agent.Agent
	crumbs   []string
	hintText string // contextual key hints for the current view
	width    int

	// Task summary counts
	taskPending   int
	taskActive    int
	taskCompleted int
	taskFailed    int

	// K8s status
	k8sStatus string // e.g. "connected", "disconnected (retry in 25s)", ""

	// OpenShell status
	openshellStatus string // e.g. "connected v0.0.66", "disconnected", ""

	// Recurring jobs that need a look
	jobsFailed  int
	jobsOverdue int

	// Notification state
	silenced bool

	// Attention counter
	attentionCount int

	// hooksMissing: the permission hooks are not installed (hint shown)
	hooksMissing bool
}

// NewHeaderView creates a new HeaderView.
func NewHeaderView() *HeaderView {
	return &HeaderView{
		crumbs: []string{"Agents"},
	}
}

// SetAgents updates the agent list used for stats.
func (h *HeaderView) SetAgents(agents []agent.Agent) {
	h.agents = agents
}

// SetCrumbs updates the breadcrumb trail.
func (h *HeaderView) SetCrumbs(crumbs []string) {
	h.crumbs = crumbs
}

// SetWidth sets the available width.
func (h *HeaderView) SetWidth(w int) {
	h.width = w
}

// SetHint sets the contextual key hint bar text.
func (h *HeaderView) SetHint(hint string) {
	h.hintText = hint
}

// SetK8sStatus updates the K8s connection status displayed in the header.
func (h *HeaderView) SetK8sStatus(status string) {
	h.k8sStatus = status
}

// SetOpenShellStatus updates the OpenShell gateway status in the header.
func (h *HeaderView) SetOpenShellStatus(status string) {
	h.openshellStatus = status
}

// SetTaskSummary updates the task counts displayed in the header.
func (h *HeaderView) SetTaskSummary(pending, active, completed, failed int) {
	h.taskPending = pending
	h.taskActive = active
	h.taskCompleted = completed
	h.taskFailed = failed
}

// SetJobs sets how many recurring jobs failed and how many are overdue; with neither the header leaves jobs out.
func (h *HeaderView) SetJobs(failed, overdue int) {
	h.jobsFailed, h.jobsOverdue = failed, overdue
}

// SetSilenced updates the notification mute state.
func (h *HeaderView) SetSilenced(silenced bool) {
	h.silenced = silenced
}

// SetAttentionCount updates the attention counter (agents waiting + recently done).
// SetHooksMissing shows, muted on the crumb line, that permission prompts
// need the hooks (controller.HooksHint).
func (h *HeaderView) SetHooksMissing(missing bool) {
	h.hooksMissing = missing
}

func (h *HeaderView) SetAttentionCount(n int) {
	h.attentionCount = n
}

// View renders the header.
func (h *HeaderView) View() string {
	infoBoxes := h.renderInfoBoxes()
	logo := h.renderLogo()
	crumbBar := h.renderCrumbs()

	// Too narrow for the boxes: their figures on one line, not wrapped boxes.
	if lipgloss.Width(infoBoxes) > h.width {
		result := h.renderSummaryLine() + "\n" + crumbBar
		if h.hintText != "" {
			sep := lipgloss.NewStyle().Foreground(lipgloss.Color("#374151")).Render(strings.Repeat("─", h.width))
			result += "\n" + h.renderHintBar() + "\n" + sep
		}
		return result
	}

	// Hide logo if terminal is too narrow to fit both info boxes and logo
	infoW := lipgloss.Width(infoBoxes)
	logoW := lipgloss.Width(logo)
	if infoW+logoW+2 > h.width {
		logo = "" // hide logo for narrow terminals
	}

	// Join info boxes and logo horizontally
	topRow := lipgloss.JoinHorizontal(lipgloss.Top, infoBoxes, h.fillGap(infoBoxes, logo), logo)

	// Ensure the top row fills the width
	topRow = lipgloss.NewStyle().Width(h.width).Render(topRow)

	result := topRow + "\n" + crumbBar
	if h.hintText != "" {
		sep := lipgloss.NewStyle().Foreground(lipgloss.Color("#374151")).Render(strings.Repeat("─", h.width))
		result += "\n" + h.renderHintBar() + "\n" + sep
	}
	return result
}

// Height returns the rendered height of the header (for layout calculations).
// Must match the actual number of newlines in View() output.
// Height is the number of lines View draws: the info boxes (4) or, when they
// do not fit the width, the summary line (1); the breadcrumbs (1); the hint
// bar and its separator (2) when a hint is set. The app gives the rest of the
// screen to the current view, so it must match what is drawn.
func (h *HeaderView) Height() int {
	return lipgloss.Height(h.View())
}

func (h *HeaderView) renderHintBar() string {
	keyStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#5F87FF")).
		Bold(true)
	descStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#6B7280"))

	// Parse hint text: "Key:desc  Key:desc" -> styled output
	parts := strings.Fields(h.hintText)
	var rendered []string
	for _, part := range parts {
		if idx := strings.Index(part, ":"); idx > 0 {
			key := part[:idx]
			desc := part[idx+1:]
			rendered = append(rendered, keyStyle.Render(key)+" "+descStyle.Render(desc))
		} else {
			rendered = append(rendered, descStyle.Render(part))
		}
	}

	prefix := lipgloss.NewStyle().Foreground(lipgloss.Color("#374151")).Render(" ❯ ")
	// Cut to the width with a mark that there is more (? lists every key):
	// the terminal would cut it anyway, without the mark.
	return ansi.Truncate(prefix+strings.Join(rendered, "  "), h.width, "…")
}

// headerFigures are what the header says about the agents, drawn as boxes or,
// when they do not fit, as one summary line.
type headerFigures struct {
	active, idle, waiting, errors int
	cost                          float64 // controller.TotalCost: the priced ledger where it knows a session
	costFloor                     bool    // part of the cost is the cheap end of a guess: shown with ≥
	providers                     string  // "claude:2 codex:1", in name order; "-" for none
}

func (h *HeaderView) figures() headerFigures {
	var f headerFigures
	providers := make(map[string]int)
	for _, a := range h.agents {
		switch a.Status {
		case agent.StatusActive:
			f.active++
		case agent.StatusIdle:
			f.idle++
		case agent.StatusWaitingPermission:
			f.waiting++
		case agent.StatusError:
			f.errors++
		}
		if a.ProviderName != "" {
			providers[a.ProviderName]++
		}
	}
	f.cost, f.costFloor = controller.TotalCost(h.agents)
	// In name order: map order would reshuffle it on every redraw.
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	var parts []string
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s:%d", name, providers[name]))
	}
	f.providers = "-"
	if len(parts) > 0 {
		f.providers = strings.Join(parts, " ")
	}
	return f
}

// renderSummaryLine is the info boxes' figures on one line, for a terminal
// too narrow for the boxes, cut to the width.
func (h *HeaderView) renderSummaryLine() string {
	f := h.figures()
	labelStyle := lipgloss.NewStyle().Foreground(colorMutedText)
	valueStyle := lipgloss.NewStyle().Foreground(colorHeaderText).Bold(true)
	// Attention first: it is what the owner must not miss, and the line is cut
	// at the width from the right.
	line := " " + labelStyle.Render("Agents") + " " + valueStyle.Render(fmt.Sprintf("%d", len(h.agents))) + "  "
	if h.attentionCount > 0 {
		line += lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Bold(true).Render(fmt.Sprintf("⚠ %d", h.attentionCount)) + "  "
	}
	line += lipgloss.NewStyle().Foreground(colorActive).Render(fmt.Sprintf("●%d working", f.active)) + " " +
		lipgloss.NewStyle().Foreground(colorWaiting).Render(fmt.Sprintf("◐%d needs you", f.waiting)) + " " +
		lipgloss.NewStyle().Foreground(colorIdle).Render(fmt.Sprintf("○%d idle", f.idle)) + " " +
		lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Render(fmt.Sprintf("✕%d err", f.errors))
	// Then the other boxes, label and value on one line (a lost connection
	// matters more than the cost), then the cost and the providers: the line
	// is cut from the right.
	for _, box := range []string{h.renderJobs(), h.openShellBox(), h.k8sBox(), h.renderTaskSummary()} {
		if box != "" {
			line += "  " + strings.ReplaceAll(box, "\n", " ")
		}
	}
	line += "  " + lipgloss.NewStyle().Foreground(colorCost).Bold(true).Render(moneyText(f.cost, f.costFloor)) + "  " +
		valueStyle.Render(f.providers)
	return ansi.Truncate(line, h.width, "…")
}

// openShellBox and k8sBox are the boxes' contents, or "" when not connected
// to either.
func (h *HeaderView) openShellBox() string {
	if h.openshellStatus == "" {
		return ""
	}
	return h.renderOpenShellStatus()
}

func (h *HeaderView) k8sBox() string {
	if h.k8sStatus == "" {
		return ""
	}
	return h.renderK8sStatus()
}

func (h *HeaderView) renderInfoBoxes() string {
	f := h.figures()
	active, idle, waiting, errors := f.active, f.idle, f.waiting, f.errors

	boxStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorInfoBorder).
		Background(colorInfoBox).
		Padding(0, 1)

	labelStyle := lipgloss.NewStyle().Foreground(colorMutedText)
	valueStyle := lipgloss.NewStyle().Foreground(colorHeaderText).Bold(true)

	// Agent count box with labeled status icons
	activeStr := lipgloss.NewStyle().Foreground(colorActive).Render(fmt.Sprintf("●%d working", active))
	waitingStr := lipgloss.NewStyle().Foreground(colorWaiting).Render(fmt.Sprintf("◐%d needs you", waiting))
	idleStr := lipgloss.NewStyle().Foreground(colorIdle).Render(fmt.Sprintf("○%d idle", idle))
	errorStr := lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Render(fmt.Sprintf("✕%d err", errors))

	agentBox := boxStyle.Render(
		labelStyle.Render("Agents") + " " +
			valueStyle.Render(fmt.Sprintf("%d", len(h.agents))) + "\n" +
			activeStr + " " + waitingStr + " " + idleStr + " " + errorStr,
	)

	// Cost box — color-coded by threshold
	costStyle := lipgloss.NewStyle().Foreground(colorCost).Bold(true)
	var costStyled string
	totalCost, costFloor := controller.TotalCost(h.agents)
	costText := fmt.Sprintf("$%.2f", totalCost)
	if costFloor {
		costText = "≥" + costText // part of it was priced at the cheap end of a guess
	}
	switch {
	case totalCost <= 0:
		costStyled = lipgloss.NewStyle().Foreground(colorIdle).Render(costText)
	case totalCost < 10:
		costStyled = costStyle.Render(costText)
	case totalCost < 50:
		costStyled = lipgloss.NewStyle().Foreground(colorWaiting).Bold(true).Render(costText)
	default:
		costStyled = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Bold(true).Render(costText)
	}
	costBox := boxStyle.Render(
		labelStyle.Render("Cost") + "\n" +
			costStyled,
	)

	providerBox := boxStyle.Render(
		labelStyle.Render("Providers") + "\n" +
			valueStyle.Render(f.providers),
	)

	boxes := lipgloss.JoinHorizontal(lipgloss.Top, agentBox, " ", costBox, " ", providerBox)

	if h.openshellStatus != "" {
		osBox := boxStyle.Render(h.renderOpenShellStatus())
		boxes = lipgloss.JoinHorizontal(lipgloss.Top, boxes, " ", osBox)
	}
	if h.k8sStatus != "" {
		k8sBox := boxStyle.Render(h.renderK8sStatus())
		boxes = lipgloss.JoinHorizontal(lipgloss.Top, boxes, " ", k8sBox)
	}

	if taskSummary := h.renderTaskSummary(); taskSummary != "" {
		taskBox := boxStyle.Render(taskSummary)
		boxes = lipgloss.JoinHorizontal(lipgloss.Top, boxes, " ", taskBox)
	}

	if jobs := h.renderJobs(); jobs != "" {
		boxes = lipgloss.JoinHorizontal(lipgloss.Top, boxes, " ", boxStyle.Render(jobs))
	}

	// Attention box (only show when count > 0)
	if h.attentionCount > 0 {
		attentionStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Bold(true)
		attentionBox := boxStyle.Render(
			labelStyle.Render("Attention") + "\n" +
				attentionStyle.Render(fmt.Sprintf("⚠ %d need action", h.attentionCount)),
		)
		boxes = lipgloss.JoinHorizontal(lipgloss.Top, boxes, " ", attentionBox)
	}

	return boxes
}

// renderTaskSummary returns the formatted task summary content, or "" if no tasks exist.
func (h *HeaderView) renderTaskSummary() string {
	total := h.taskPending + h.taskActive + h.taskCompleted + h.taskFailed
	if total == 0 {
		return ""
	}

	labelStyle := lipgloss.NewStyle().Foreground(colorMutedText)
	var parts []string

	if h.taskPending > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(colorIdle).Render(fmt.Sprintf("○ %d pending", h.taskPending)))
	}
	if h.taskActive > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(colorWaiting).Render(fmt.Sprintf("● %d running", h.taskActive)))
	}
	if h.taskCompleted > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(colorActive).Render(fmt.Sprintf("✓ %d done", h.taskCompleted)))
	}
	if h.taskFailed > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Render(fmt.Sprintf("✗ %d failed", h.taskFailed)))
	}

	return labelStyle.Render("Tasks") + "\n" + strings.Join(parts, "  ")
}

// renderJobs is how many recurring jobs need a look, or "" when none does.
func (h *HeaderView) renderJobs() string {
	var parts []string
	if h.jobsFailed > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Render(fmt.Sprintf("✕%d failed", h.jobsFailed)))
	}
	if h.jobsOverdue > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(colorWaiting).Render(fmt.Sprintf("!%d overdue", h.jobsOverdue)))
	}
	if len(parts) == 0 {
		return ""
	}
	return lipgloss.NewStyle().Foreground(colorMutedText).Render("Jobs") + "\n" + strings.Join(parts, " ")
}

// renderK8sStatus returns the formatted K8s connection status.
func (h *HeaderView) renderK8sStatus() string {
	labelStyle := lipgloss.NewStyle().Foreground(colorMutedText)
	var statusColor lipgloss.Color
	var icon string
	switch {
	case strings.HasPrefix(h.k8sStatus, "connected"):
		statusColor = colorActive
		icon = "●"
	case strings.HasPrefix(h.k8sStatus, "connecting"):
		statusColor = colorWaiting
		icon = "◐"
	default:
		statusColor = lipgloss.Color("#EF4444")
		icon = "○"
	}
	return labelStyle.Render("K8s") + "\n" +
		lipgloss.NewStyle().Foreground(statusColor).Render(icon+" "+h.k8sStatus)
}

func (h *HeaderView) renderOpenShellStatus() string {
	labelStyle := lipgloss.NewStyle().Foreground(colorMutedText)
	var statusColor lipgloss.Color
	var icon string
	switch {
	case strings.HasPrefix(h.openshellStatus, "connected"):
		statusColor = colorActive
		icon = "●"
	default:
		statusColor = lipgloss.Color("#EF4444")
		icon = "○"
	}
	return labelStyle.Render("OpenShell") + "\n" +
		lipgloss.NewStyle().Foreground(statusColor).Render(icon+" "+h.openshellStatus)
}

func (h *HeaderView) renderLogo() string {
	logoStyle := lipgloss.NewStyle().
		Foreground(colorLogo).
		Bold(true).
		Padding(0, 1)

	return logoStyle.Render(strings.Join(asciiLogo, "\n"))
}

func (h *HeaderView) fillGap(left, right string) string {
	leftW := lipgloss.Width(left)
	rightW := lipgloss.Width(right)
	gap := h.width - leftW - rightW
	if gap < 1 {
		gap = 1
	}
	return strings.Repeat(" ", gap)
}

func (h *HeaderView) renderCrumbs() string {
	crumbStyle := lipgloss.NewStyle().Foreground(colorCrumb).Bold(true)
	sepStyle := lipgloss.NewStyle().Foreground(colorCrumbSep)

	var parts []string
	for i, c := range h.crumbs {
		parts = append(parts, crumbStyle.Render(c))
		if i < len(h.crumbs)-1 {
			parts = append(parts, sepStyle.Render(" > "))
		}
	}

	line := " " + strings.Join(parts, "")
	if h.hooksMissing {
		hint := lipgloss.NewStyle().Foreground(colorMutedText).Render(controller.HooksHint + " ")
		line += h.fillGap(line, hint) + hint
	}
	return line
}
