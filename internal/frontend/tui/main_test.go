package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestMain gives the whole package an empty temp HOME and clears the AIMUX_*
// variables (AIMUX_PROFILE_DIR points the profiles elsewhere), so no test
// reads or writes the owner's ~/.aimux or ~/.claude, including tests that
// call NewApp (which reads the config and the startup cache from HOME). A
// test may still set its own HOME with t.Setenv.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "aimux-tui-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "temp HOME:", err)
		os.Exit(1)
	}
	if err := os.Setenv("HOME", home); err != nil {
		fmt.Fprintln(os.Stderr, "set HOME:", err)
		os.Exit(1)
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "AIMUX_") {
			_ = os.Unsetenv(name)
		}
	}
	// Screens show clock times (a trace's turns) in the local zone: one zone
	// for everyone, so golden screens match on every machine.
	time.Local = time.UTC
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
