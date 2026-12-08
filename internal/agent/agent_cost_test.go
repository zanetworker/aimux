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
