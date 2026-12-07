package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/zanetworker/aimux/internal/agent"
)

// TestCostsView_FitsItsWidth: at a width narrower than the table the project
// column gives up the room, so every line fits and the COST column stays.
func TestCostsView_FitsItsWidth(t *testing.T) {
	agents := []agent.Agent{
		{Name: "payments-api-service", WorkingDir: "/src/payments-api-service", ProviderName: "claude", Model: "claude-sonnet-4-6", EstCostUSD: 12.34, TokensIn: 120000, TokensOut: 3000},
	}
	for _, w := range []int{60, 70, 80, 83, 120} {
		v := NewCostsView()
		v.SetAgents(agents)
		v.SetSize(w, 20)
		out := v.View()
		for i, line := range strings.Split(out, "\n") {
			if got := lipgloss.Width(line); got > w {
				t.Errorf("width %d: line %d is %d wide: %q", w, i, got, line)
			}
		}
		if !strings.Contains(out, "$12.34") || !strings.Contains(out, "COST") {
			t.Errorf("width %d: the COST column is gone:\n%s", w, out)
		}
	}
}

func TestCostsView_NoSizeKeepsFullColumns(t *testing.T) {
	v := NewCostsView()
	v.SetAgents([]agent.Agent{{Name: "payments-reconciler1", WorkingDir: "/src/payments-reconciler1", ProviderName: "claude", EstCostUSD: 1}})
	if !strings.Contains(v.View(), "payments-reconciler1") {
		t.Errorf("with no size set the project keeps its 20 columns:\n%s", v.View())
	}
}

// TestCostsView_SeparatorSpansTheTable: the rule under the rows is as wide as
// the table, 80 at most.
func TestCostsView_SeparatorSpansTheTable(t *testing.T) {
	for _, tc := range []struct{ width, want int }{{0, 80}, {120, 80}, {70, 70}, {60, 60}} {
		v := NewCostsView()
		v.SetAgents([]agent.Agent{{Name: "a", WorkingDir: "/src/a", ProviderName: "claude", EstCostUSD: 1}})
		v.SetSize(tc.width, 20)
		var sep string
		for _, l := range strings.Split(v.View(), "\n") {
			if strings.Contains(l, "──") {
				sep = l
			}
		}
		if got := lipgloss.Width(sep); got != tc.want {
			t.Errorf("width %d: separator %d wide, want %d", tc.width, got, tc.want)
		}
	}
}
