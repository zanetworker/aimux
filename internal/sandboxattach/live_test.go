//go:build sandboxlive

package sandboxattach

// The live check of an interactive sandbox session, run by hand against the local OpenShell gateway and a model
// proxy started with --sandbox-entrance (its lease socket at AIMUX_LEASE_SOCKET):
//
//	aimux model proxy serve --port 7399 --anthropic --sandbox-entrance &
//	AIMUX_LEASE_SOCKET=~/.aimux/model-proxy.sock go test -tags sandboxlive -run Live -v ./internal/sandboxattach/
//
// It starts a research sandbox through Start, runs Claude Code in it once through the same pass hand-over and launch
// command an attach uses (in print mode, so no terminal is needed), and ends the session. It prints the session id,
// for aimux timeline.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/sandboxlaunch"
)

func TestLive_OneSessionThroughTheEntrance(t *testing.T) {
	socket := os.Getenv("AIMUX_LEASE_SOCKET")
	if socket == "" {
		t.Skip("AIMUX_LEASE_SOCKET is not set")
	}
	m := research(t)
	a, err := Plan(m, compiledFor(t, m, modelproxy.EntrancePort), modelproxy.EntrancePort, uuid.NewString)
	if err != nil {
		t.Fatal(err)
	}
	run := sandboxlaunch.ExecRunner()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	h, err := Start(ctx, a, Deps{Run: run, Leases: modelproxy.LeaseClient{Socket: socket}, PolicyDir: filepath.Join(t.TempDir(), "policies")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Close(context.Background()); err != nil {
			t.Errorf("close: %v", err)
		}
	}()
	t.Logf("session %s in sandbox %s", h.Session, h.Sandbox)
	// The attach's own command, with Claude Code in print mode for one answer.
	argv := h.Argv()
	script := argv[len(argv)-1] + ` -p 'Reply with the single word OK and nothing else.'`
	cmd := exec.CommandContext(ctx, "openshell", "-g", "local", "sandbox", "exec", "--name", h.Sandbox, "--no-tty", "--", "sh", "-c", script) // #nosec G204 -- the attach's command
	out, err := cmd.CombinedOutput()
	t.Logf("claude said: %s", strings.TrimSpace(string(out)))
	if err != nil || !strings.Contains(string(out), "OK") {
		t.Fatalf("claude in the sandbox: %v", err)
	}
}
