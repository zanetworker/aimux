package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/server"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/search"
	"github.com/zanetworker/aimux/internal/sessionmcp"
)

func TestBuildAgentsServer_MissingRedisURL(t *testing.T) {
	_, err := buildAgentsServer(agentsFlags{backend: "k8s"}, &config.Config{})
	if err == nil || !strings.Contains(err.Error(), "redis") {
		t.Errorf("err = %v, want one mentioning redis", err)
	}
}

func TestMCPServeCmd_AgentsFlag(t *testing.T) {
	f := newMCPServeCmd().Flags().Lookup("agents")
	if f == nil || f.DefValue != "false" {
		t.Fatalf("--agents flag = %+v, want a bool defaulting to false", f)
	}
}

func testService(t *testing.T) *search.Service {
	t.Helper()
	return &search.Service{DBPath: filepath.Join(t.TempDir(), "search.db"), ProjectsDir: t.TempDir()}
}

func toolNames(srv *mcplib.MCPServer) string {
	var names []string
	for name := range srv.ListTools() {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

const sessionTools = "continue_session,create_virtual_session,get_session,list_sessions,search_sessions"

func TestNewServeMCP_SessionsOnly(t *testing.T) {
	var notes bytes.Buffer
	srv := newServeMCP(false, agentsFlags{}, &config.Config{}, testService(t), nil, sessionmcp.LedgerReaders{}, &notes)
	if got := toolNames(srv); got != sessionTools {
		t.Errorf("tools = %s, want %s", got, sessionTools)
	}
}

// mcp serve's catalog: the registry's providers (Claude, under home) and
// the sessions remote serve created, so the phone's sessions list too.
func TestMCPCatalog(t *testing.T) {
	home := t.TempDir()
	c := mcpCatalog(home)
	if len(c.Providers) != 1 || c.Providers[0].Store.Name() != "claude" || c.Providers[0].Live == nil {
		t.Fatalf("providers %+v, want Claude with its live sessions", c.Providers)
	}
	if want := filepath.Join(home, ".aimux", "remote-created.json"); c.Created == nil || c.Created.Path != want {
		t.Fatalf("created %+v, want %s", c.Created, want)
	}
	var notes bytes.Buffer
	if got := toolNames(newServeMCP(false, agentsFlags{}, &config.Config{}, testService(t), c, sessionmcp.LedgerReaders{}, &notes)); got != sessionTools {
		t.Errorf("tools = %s, want %s", got, sessionTools)
	}
}

func TestNewServeMCP_AgentsFailureKeepsSessions(t *testing.T) {
	var notes bytes.Buffer
	srv := newServeMCP(true, agentsFlags{backend: "k8s"}, &config.Config{}, testService(t), nil, sessionmcp.LedgerReaders{}, &notes)
	if got := toolNames(srv); got != sessionTools {
		t.Errorf("tools = %s, want only the session tools", got)
	}
	if !strings.Contains(notes.String(), "agents tools disabled") {
		t.Errorf("notes = %q, want the agents failure explained", notes.String())
	}
}

func TestSessionMCP_NoClusterDeps(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/zanetworker/aimux/internal/sessionmcp").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	bad := regexp.MustCompile(`internal/mcpserver|k8s.io/|redis`)
	for _, line := range strings.Split(string(out), "\n") {
		if bad.MatchString(line) {
			t.Errorf("sessionmcp depends on %s", line)
		}
	}
}

func TestMCPServeCmd_Flags(t *testing.T) {
	cmd := newMCPServeCmd()

	flags := []string{
		"redis-url",
		"kubeconfig",
		"namespace",
		"team-id",
		"max-agents",
		"max-cost",
	}

	for _, name := range flags {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("missing flag --%s on serve subcommand", name)
		}
	}
}

// The openshell executor must never touch the server's stdin/stdout: they
// carry JSON-RPC under `mcp serve --agents`.
func TestMCPExecutor_KeepsStdioClean(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "openshell")
	// #nosec G306 -- a fake binary in a test temp dir must be executable
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho LEAK\ncat >/dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	var stderr bytes.Buffer
	execErr := mcpExecutor(bin, &stderr).ExecInSandbox(context.Background(), "x", []string{"true"})
	os.Stdout = orig
	_ = w.Close()
	leaked, _ := io.ReadAll(r)
	if execErr != nil {
		t.Fatalf("exec: %v", execErr)
	}
	if len(leaked) != 0 {
		t.Errorf("child wrote %q to stdout", leaked)
	}
	if !strings.Contains(stderr.String(), "LEAK") {
		t.Errorf("child output should go to stderr, got %q", stderr.String())
	}
}

// With a home, the server also offers the two ledger tools, which read what `aimux cost` and `aimux timeline` read.
func TestServeMCP_LedgerTools(t *testing.T) {
	var notes bytes.Buffer
	dir := filepath.Join(t.TempDir(), "ledger")
	srv := newServeMCP(false, agentsFlags{}, &config.Config{}, testService(t), nil, mcpLedger(dir), &notes)
	if got := toolNames(srv); got != "continue_session,create_virtual_session,get_session,get_session_timeline,get_usage,list_sessions,search_sessions" {
		t.Errorf("tools = %s", got)
	}
	// No ledger yet: usage is an empty report, a session is not found.
	readers := mcpLedger(dir)
	if report, err := readers.Usage("24h", "tool", ""); err != nil || report.(controller.ToolReport).Files != 0 {
		t.Errorf("usage with no ledger: %+v %v", report, err)
	}
	if _, err := readers.Session("nope", "call"); !errors.Is(err, controller.ErrNoSession) {
		t.Errorf("session with no ledger: %v", err)
	}
}
