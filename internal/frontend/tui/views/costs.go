package views

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/controller"
)

var (
	costValueStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399"))
	separatorStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#374151"))
	costHeaderStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#E5E7EB"))
	costMutedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))
)

// CostsView renders a cost dashboard aggregated by project.
type CostsView struct {
	instances []agent.Agent
	width     int
	height    int
}

// NewCostsView creates a new CostsView.
func NewCostsView() *CostsView {
	return &CostsView{}
}

// SetAgents updates the agents used for cost aggregation.
func (v *CostsView) SetAgents(agents []agent.Agent) {
	v.instances = agents
}

// textColumns are the widths of PROJECT, AGENT and MODEL: 20, 10 and 14, or,
// when the width is narrower than the table's 83, less (PROJECT gives up room
// first, to 8; then MODEL, to 6; then AGENT, to 6). The token and cost
// columns keep their width. With no width set the table is drawn whole.
func (v *CostsView) textColumns() (project, agentCol, model int) {
	project, agentCol, model = 20, 10, 14
	if v.width <= 0 {
		return
	}
	over := max(83-v.width, 0)
	take := func(col *int, least int) {
		give := min(over, *col-least)
		*col -= give
		over -= give
	}
	take(&project, 8)
	take(&model, 6)
	take(&agentCol, 6)
	return
}

// SetSize sets the available width and height.
func (v *CostsView) SetSize(w, h int) {
	v.width = w
	v.height = h
}

// View renders the costs table.
func (v *CostsView) View() string {
	if len(v.instances) == 0 {
		return costMutedStyle.Render("  No cost data available.")
	}

	rows := controller.CostsByProject(v.instances)
	for i := range rows {
		if rows[i].Provider == "" {
			rows[i].Provider = "unknown" // the TUI labels an empty provider; the web sends it empty
		}
	}

	var b strings.Builder
	projW, agentW, modelW := v.textColumns()

	// Header
	header := fmt.Sprintf("%-*s %-*s %-*s %12s %12s %10s",
		projW, "PROJECT", agentW, "AGENT", modelW, "MODEL", "TOKENS IN", "TOKENS OUT", "COST",
	)
	b.WriteString(costHeaderStyle.Render(header))
	b.WriteString("\n")

	var totalIn, totalOut int64
	var totalCost float64
	var totalFloor bool

	for _, row := range rows {
		totalIn += row.TokensIn
		totalOut += row.TokensOut
		totalCost += row.CostUSD

		totalFloor = totalFloor || row.CostFloor
		costStr := fmt.Sprintf("%10s", moneyText(row.CostUSD, row.CostFloor))
		line := fmt.Sprintf("%-*s %-*s %-*s %12s %12s ",
			projW, truncate(row.Project, projW),
			agentW, truncate(row.Provider, agentW),
			modelW, truncate(row.Model, modelW),
			formatTokens(row.TokensIn),
			formatTokens(row.TokensOut),
		)
		b.WriteString(line)
		b.WriteString(costValueStyle.Render(costStr))
		b.WriteString("\n")
	}

	// Separator
	sep := strings.Repeat("─", min(80, projW+agentW+modelW+12+12+10+5))
	b.WriteString(separatorStyle.Render(sep))
	b.WriteString("\n")

	// Total
	totalCostStr := fmt.Sprintf("%10s", moneyText(totalCost, totalFloor))
	total := fmt.Sprintf("%-*s %-*s %-*s %12s %12s ",
		projW, "TOTAL", agentW, "", modelW, "",
		formatTokens(totalIn),
		formatTokens(totalOut),
	)
	b.WriteString(costHeaderStyle.Render(total))
	b.WriteString(costValueStyle.Render(totalCostStr))
	b.WriteString("\n")

	return b.String()
}

// formatTokens formats a token count with K/M suffixes.
func formatTokens(n int64) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	}
	return fmt.Sprintf("%d", n)
}

// moneyText is a cost as the cost view shows it: ≥ in front when part of it was priced at the cheap end of a guess.
func moneyText(usd float64, floor bool) string {
	if floor {
		return fmt.Sprintf("≥$%.2f", usd)
	}
	return fmt.Sprintf("$%.2f", usd)
}
