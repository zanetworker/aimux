package terminal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenShellConnectArgs(t *testing.T) {
	tests := []struct {
		name     string
		sandbox  string
		gateway  string
		insecure bool
		want     []string
	}{
		{
			name:    "bare sandbox, no gateway",
			sandbox: "ax-cl-1234",
			want:    []string{"sandbox", "exec", "--name", "ax-cl-1234", "--tty", "--", "bash", "-l"},
		},
		{
			name:    "with gateway endpoint",
			sandbox: "ax-cl-1234",
			gateway: "http://127.0.0.1:8090",
			want:    []string{"sandbox", "exec", "--name", "ax-cl-1234", "--tty", "--gateway-endpoint", "http://127.0.0.1:8090", "--", "bash", "-l"},
		},
		{
			name:     "insecure gateway",
			sandbox:  "ax-cl-1234",
			gateway:  "https://gw.example.com",
			insecure: true,
			want:     []string{"sandbox", "exec", "--name", "ax-cl-1234", "--tty", "--gateway-endpoint", "https://gw.example.com", "--gateway-insecure", "--", "bash", "-l"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := openshellConnectArgs(tt.sandbox, tt.gateway, tt.insecure)
			if strings.Join(got, " ") != strings.Join(tt.want, " ") {
				t.Errorf("openshellConnectArgs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOpenShellConnectArgs_EmptySandbox(t *testing.T) {
	got := openshellConnectArgs("", "", false)
	// With exec mode, --name "" produces an empty arg which callers should avoid.
	// Verify the structure is correct (sandbox exec --name <empty> --tty -- bash -l).
	if len(got) < 3 || got[0] != "sandbox" || got[1] != "exec" {
		t.Errorf("unexpected args structure: %v", got)
	}
}

// A session's own command runs in a real pty, sees a terminal, and on Close gets a SIGTERM it can clean up on,
// never a SIGKILL: closing the pane ends the session, and the command ends its pass and deletes its sandbox.
func TestNewOpenShellCommand_RunsInAPtyAndStopsGently(t *testing.T) {
	done := filepath.Join(t.TempDir(), "cleaned-up")
	script := `trap 'echo cleaned > ` + done + `; exit 0' TERM HUP; [ -t 0 ] && [ -t 1 ] && echo "on a terminal"; while :; do sleep 0.1; done`
	b, err := NewSessionCommand("research", []string{"/bin/sh", "-c", script}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	n, err := b.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "on a terminal") {
		t.Errorf("read %q, %v", buf[:n], err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(done); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the command was not given a SIGTERM to clean up on")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := NewOpenShellCommand("", []string{"/bin/true"}, 80, 24); err == nil {
		t.Error("no error for a missing sandbox name")
	}
	if _, err := NewOpenShellCommand("ax-test", nil, 80, 24); err == nil {
		t.Error("no error for an empty command")
	}
}
