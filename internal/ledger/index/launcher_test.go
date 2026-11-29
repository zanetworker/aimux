package index

import (
	"testing"

	"github.com/zanetworker/aimux/internal/ledger"
)

// A session line the launcher wrote before it named itself is still a session aimux spawn started.
func TestLauncherOf(t *testing.T) {
	for _, tc := range []struct {
		line ledger.Line
		want string
	}{
		{ledger.Line{Writer: "launcher"}, "spawn"},
		{ledger.Line{Writer: "launcher", Launcher: "spawn"}, "spawn"},
		{ledger.Line{Writer: "model-proxy"}, ""},
	} {
		if got := launcherOf(tc.line); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.line, got, tc.want)
		}
	}
}
