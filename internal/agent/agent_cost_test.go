package agent

import "testing"

// A cost nothing measured is shown as --, never as $0.00.
func TestFormatCost_Unknown(t *testing.T) {
	for _, tc := range []struct {
		a    Agent
		want string
	}{
		{Agent{EstCostUSD: 1.5}, "$1.50"},
		{Agent{EstCostUSD: 1.5, CostFloor: true}, "≥$1.50"},
		{Agent{CostUnknown: true}, "--"},
		{Agent{}, "$0.00"},
	} {
		if got := tc.a.FormatCost(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.a, got, tc.want)
		}
	}
}

// A sandbox row is a sandbox listed with no session of its own; a session in a sandbox, or a host session, is not.
func TestSandboxRow(t *testing.T) {
	for _, tc := range []struct {
		a    Agent
		want bool
	}{
		{Agent{SandboxName: "box"}, true},
		{Agent{SandboxName: "box", SessionID: "s"}, false},
		{Agent{SessionID: "s"}, false},
		{Agent{}, false},
	} {
		if got := tc.a.SandboxRow(); got != tc.want {
			t.Errorf("%+v: SandboxRow %v, want %v", tc.a, got, tc.want)
		}
	}
}

// A sandbox row's ledger cost is its sandbox's total, not one session's: SandboxTotal says so; a session's row, or a
// sandbox row whose cost the ledger did not give, is not.
func TestAgent_SandboxTotal(t *testing.T) {
	cases := []struct {
		a    Agent
		want bool
	}{
		{Agent{SandboxName: "box", CostFromLedger: true}, true},
		{Agent{SandboxName: "box", CostUnknown: true}, false},
		{Agent{SandboxName: "box", SessionID: "q1", CostFromLedger: true}, false},
		{Agent{SessionID: "q1", CostFromLedger: true}, false},
	}
	for i, c := range cases {
		if got := c.a.SandboxTotal(); got != c.want {
			t.Errorf("case %d: %v; want %v", i, got, c.want)
		}
	}
}
