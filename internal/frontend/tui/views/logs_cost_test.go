package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/agent"
)

// The trace's summary shows the row's cost beside one session's turns. A sandbox row's ledger cost is every session
// recorded in the sandbox, so it is labelled the sandbox's total; a session's cost is its total; with no cost the
// turns' own costs are summed, which are the shown session's.
func TestLogsView_CostLabel(t *testing.T) {
	turns := []TraceTurn{{Number: 1, CostUSD: 0.10}}
	cases := []struct {
		name string
		a    agent.Agent
		want string
	}{
		{"sandbox row priced from the ledger", agent.Agent{SandboxName: "box", Location: "remote", EstCostUSD: 4, CostFromLedger: true}, "$4.00 sandbox total"},
		{"a session's row", agent.Agent{SessionID: "q1", EstCostUSD: 0.4, CostFromLedger: true}, "$0.40 total"},
		{"sandbox row the ledger priced at nothing: the turns' own sum", agent.Agent{SandboxName: "box", Location: "remote", CostFromLedger: true}, "$0.10 total"},
		{"sandbox row nothing measured", agent.Agent{SandboxName: "box", Location: "remote", CostUnknown: true}, "$0.10 total"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := NewLogsView(0, "", nil)
			v.SetSize(200, 40)
			v.turns = turns
			v.SetCostOf(c.a)
			got := ansi.Strip(v.renderStats())
			if !strings.Contains(got, c.want) {
				t.Errorf("summary %q; want it to contain %q", got, c.want)
			}
			if !strings.Contains(c.want, "sandbox") && strings.Contains(got, "sandbox") {
				t.Errorf("summary %q; a session's cost is not a sandbox total", got)
			}
		})
	}
}
