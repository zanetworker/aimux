//go:build e2e

package e2e

import (
	"bytes"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/zanetworker/aimux/internal/modelproxy"
)

// --session here uses the same destination-shell preparation as a pane. No model is called:
// the real proxy serves only its health, and the recording claude executable prints its arguments.
func TestSpawnPickerReadsDestinationRoute(t *testing.T) {
	proxy := httptest.NewServer(modelproxy.NewHandler(modelproxy.NewCodexBackend(modelproxy.CodexOptions{Command: "false"}), "test"))
	defer proxy.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(modelproxy.ContextWindowVar, "475000")
	t.Setenv(modelproxy.ContextWindowMarker, "475000")
	t.Setenv("CODEX_HOME", home)
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	for _, k := range modelproxy.OtherProviderVars {
		t.Setenv(k, "")
	}
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(home, name)
		if err := os.WriteFile(p, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("models_cache.json", `{"models":[{"slug":"gpt-6.2-sol","context_window":500000}]}`)
	write("claude", "#!/bin/sh\nprintf '%s\\n' \"$@\" \"window=${CLAUDE_CODE_MAX_CONTEXT_TOKENS-unset}\" >&2\n")
	for _, tc := range []struct {
		name, caller, dest string
		picker             bool
	}{
		{"destination proxied", "", proxy.URL, true},
		{"destination direct", proxy.URL, "", false},
		{"destination unavailable", proxy.URL, "http://127.0.0.1:1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_BASE_URL", tc.caller)
			shell := write("destination-shell", "#!/bin/sh\nexport ANTHROPIC_BASE_URL='"+tc.dest+"'\nexec /bin/sh -c \"$2\"\n")
			cmd := exec.Command(binaryPath, "spawn", "claude", "--session", "here", "--shell", shell, "--dir", home, "--mode", "plan")
			master, slave, err := pty.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer master.Close()
			defer slave.Close()
			cmd.Stdin, cmd.Stdout = slave, slave
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err = cmd.Run()
			out := stderr.Bytes()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			args := strings.Fields(string(out))
			wantWindow := "window=475000"
			if tc.picker {
				wantWindow = "window=unset"
			}
			if !slices.Contains(args, wantWindow) {
				t.Errorf("args %s; want %s (generated settings supply the window when present)", out, wantWindow)
			}
			if slices.Contains(args, "--settings") != tc.picker || !slices.Contains(args, "plan") || strings.Count(string(out), "--session-id") != 1 {
				t.Fatalf("child args: %q; want picker %v, plan and one id", out, tc.picker)
			}
		})
	}
}
