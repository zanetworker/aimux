package sandboxattach

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/profile"
)

const session = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"

func research(t *testing.T) profile.Manifest {
	t.Helper()
	m, err := profile.Resolve("research", nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func compiledFor(t *testing.T, m profile.Manifest, port int) profile.Compiled {
	t.Helper()
	c, err := profile.Compile(m, func(string) (string, []string, error) { return "", nil, errors.New("no sets") }, profile.GatewayAddr{EntrancePort: port})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A plan is a fresh sandbox of its own, named within OpenShell's rules, for a profile that runs in a sandbox and
// reaches the model through the entrance. Anything else is refused before anything is made.
func TestPlan(t *testing.T) {
	m := research(t)
	c := compiledFor(t, m, modelproxy.EntrancePort)
	a, err := Plan(m, c, modelproxy.EntrancePort, func() string { return session })
	if err != nil {
		t.Fatal(err)
	}
	if a.Session != session || a.Profile != "research" || a.Compiled.Sandbox != a.Sandbox || a.Compiled.Sandbox == c.Sandbox {
		t.Errorf("plan %+v", a)
	}
	if !profile.ValidSandboxName(a.Sandbox) || len(a.Sandbox) > 19 || !strings.HasPrefix(a.Sandbox, "ax-") {
		t.Errorf("sandbox name %q", a.Sandbox)
	}
	other, _ := Plan(m, c, modelproxy.EntrancePort, func() string { return session })
	if other.Sandbox == a.Sandbox {
		t.Errorf("two plans share the sandbox %q", a.Sandbox)
	}
	if a.BaseURL != "http://host.containers.internal:7387" {
		t.Errorf("base url %q", a.BaseURL)
	}
	// Claude Code starts with what the profile allows: research's web tools, no MCP server, none of the owner's settings.
	if args := strings.Join(a.ClaudeArgs, " "); !strings.Contains(args, "--session-id "+session) || !strings.Contains(args, "--tools WebSearch,WebFetch") || !strings.Contains(args, "--strict-mcp-config") || !strings.Contains(args, "--setting-sources") {
		t.Errorf("claude args %q", a.ClaudeArgs)
	}
	// A profile with tool sets needs the gateway's token in an MCP config, which a terminal session does not get yet.
	work, _ := profile.Resolve("work-readonly", nil)
	tooled, err := profile.Compile(work, func(set string) (string, []string, error) { return strings.Split(set, ":")[0], []string{"search"}, nil },
		profile.GatewayAddr{EntrancePort: modelproxy.EntrancePort})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Plan(work, tooled, modelproxy.EntrancePort, func() string { return session }); err == nil || !strings.Contains(err.Error(), "MCP tools") {
		t.Errorf("a profile with tool sets: %v", err)
	}

	host, _ := profile.Resolve("coding", nil)
	for name, tc := range map[string]struct {
		m    profile.Manifest
		c    profile.Compiled
		port int
		want error
	}{
		"a profile that runs on the host": {host, c, modelproxy.EntrancePort, ErrNotSandbox},
		"the entrance off":                {m, compiledFor(t, m, 0), 0, ErrEntranceOff},
		"a policy without the entrance":   {m, compiledFor(t, m, 0), modelproxy.EntrancePort, ErrEntranceOff},
		"a bad session id":                {m, c, modelproxy.EntrancePort, ErrBadSession},
	} {
		id := session
		if name == "a bad session id" {
			id = "not-a-uuid"
		}
		if _, err := Plan(tc.m, tc.c, tc.port, func() string { return id }); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

// openshellStandIn answers as OpenShell 0.1.7 does for the calls an attach makes, keeping which sandboxes exist.
type openshellStandIn struct {
	mu        sync.Mutex
	sandboxes map[string]bool
	calls     []string
	stdins    map[string]string // by verb
}

func (o *openshellStandIn) run(_ context.Context, stdin io.Reader, argv ...string) (io.ReadCloser, error) {
	in := ""
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		in = string(b)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	verb := argv[3] + " " + argv[4]
	o.calls = append(o.calls, strings.Join(argv, " "))
	o.stdins[verb] = in
	out := ""
	switch verb {
	case "sandbox create":
		for i, a := range argv {
			if a == "--name" {
				if o.sandboxes[argv[i+1]] {
					return &failed{err: errors.New("sandbox '" + argv[i+1] + "' already exists")}, nil
				}
				o.sandboxes[argv[i+1]] = true
			}
		}
	case "sandbox list":
		out = "NAME  CREATED  PHASE\n"
		for name := range o.sandboxes {
			out += name + "  2026-12-04 10:00:00  Ready\n"
		}
	case "sandbox delete":
		delete(o.sandboxes, argv[len(argv)-1])
	}
	return io.NopCloser(strings.NewReader(out)), nil
}

// failed is a command that exited non-zero: its error shows on Close, as sandboxlaunch.ExecRunner's does.
type failed struct{ err error }

func (f *failed) Read([]byte) (int, error) { return 0, io.EOF }
func (f *failed) Close() error             { return f.err }

// leaseServer is the model proxy's real lease control, on a real Unix socket; stop and start it to stand for a
// proxy restart, which forgets every lease.
type leaseServer struct {
	socket string
	table  *modelproxy.Leases
	srv    *http.Server
}

func startLeases(t *testing.T, socket string) *leaseServer {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	s := &leaseServer{socket: socket, table: modelproxy.NewLeases()}
	s.srv = &http.Server{Handler: modelproxy.LeaseControl(s.table), ReadHeaderTimeout: time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s
}

func (s *leaseServer) stop() { _ = s.srv.Close(); _ = os.Remove(s.socket) }

func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// An attach makes its sandbox, puts its pass, hands the pass over on stdin (never in a command line), renews it,
// puts it back after the proxy forgot it, and on close ends the pass and deletes the sandbox.
func TestStart_PassLifecycle(t *testing.T) {
	m := research(t)
	a, err := Plan(m, compiledFor(t, m, modelproxy.EntrancePort), modelproxy.EntrancePort, func() string { return session })
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDir(t)
	socket := filepath.Join(dir, "mp.sock")
	leases := startLeases(t, socket)
	o := &openshellStandIn{sandboxes: map[string]bool{}, stdins: map[string]string{}}
	policies := filepath.Join(dir, "policies")
	h, err := Start(context.Background(), a, Deps{Run: o.run, Leases: modelproxy.LeaseClient{Socket: socket}, RenewEvery: 20 * time.Millisecond, PolicyDir: policies})
	if err != nil {
		t.Fatal(err)
	}
	create := ""
	for _, c := range o.calls {
		if strings.Contains(c, " sandbox create ") {
			create = c
		}
	}
	if !strings.Contains(create, "--provider "+profile.EntranceProvider) || !strings.Contains(create, "--no-auto-providers") || !strings.Contains(create, "--policy "+filepath.Join(policies, h.Sandbox+".policy.yaml")) {
		t.Errorf("create %s", create)
	}
	pass := strings.TrimSpace(o.stdins["sandbox exec"])
	if len(pass) != 64 {
		t.Fatalf("the pass handed over: %q", pass)
	}
	if got, ok := leases.table.Lookup(pass, time.Now()); !ok || got.Session != session || got.Sandbox != a.Sandbox || got.Profile != "research" {
		t.Fatalf("lease %+v %v", got, ok)
	}
	for _, call := range o.calls {
		if strings.Contains(call, pass) {
			t.Errorf("the pass is in a command line: %s", call)
		}
	}
	argv := strings.Join(h.Argv(), " ")
	if strings.Contains(argv, pass) || !strings.Contains(argv, session) || !strings.Contains(argv, "--tty") || !strings.Contains(argv, a.Sandbox) {
		t.Errorf("attach command %s", argv)
	}

	// The proxy restarts: every lease is gone. The next renewal finds it unknown and puts it back.
	leases.stop()
	leases = startLeases(t, socket)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := leases.table.Lookup(pass, time.Now()); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pass was not put back after the proxy restarted")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := h.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := leases.table.Lookup(pass, time.Now()); ok {
		t.Error("the pass outlived the attach")
	}
	if o.sandboxes[h.Sandbox] {
		t.Error("the sandbox outlived the attach")
	}
	if left, _ := filepath.Glob(filepath.Join(policies, h.Sandbox+".*")); len(left) != 0 {
		t.Errorf("policy files left: %v", left)
	}
	leases.stop()
}

// A pass that cannot be put (the proxy does not answer) refuses the attach and leaves no sandbox behind.
func TestStart_RefusedWhenThePassCannotBePut(t *testing.T) {
	m := research(t)
	a, _ := Plan(m, compiledFor(t, m, modelproxy.EntrancePort), modelproxy.EntrancePort, func() string { return session })
	dir := shortDir(t)
	o := &openshellStandIn{sandboxes: map[string]bool{}, stdins: map[string]string{}}
	_, err := Start(context.Background(), a, Deps{Run: o.run, Leases: modelproxy.LeaseClient{Socket: filepath.Join(dir, "none.sock")}, PolicyDir: filepath.Join(dir, "policies")})
	if !errors.Is(err, modelproxy.ErrEntranceDown) {
		t.Fatalf("err %v", err)
	}
	if len(o.sandboxes) != 0 {
		t.Errorf("sandboxes left: %v", o.sandboxes)
	}
	if o.stdins["sandbox exec"] != "" {
		t.Error("a pass was handed over")
	}
}

// The command an attach runs, run for real by a shell: it reads the pass from the file, deletes the file, and
// starts Claude Code with the entrance and the pass in its own environment only.
func TestLaunchScript(t *testing.T) {
	home := t.TempDir()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho \"url=$ANTHROPIC_BASE_URL\"\necho \"headers=$ANTHROPIC_CUSTOM_HEADERS\"\necho \"args=$*\"\n"), 0o700); err != nil { // #nosec G306 -- a stand-in program
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".aimux"), 0o700); err != nil {
		t.Fatal(err)
	}
	pass := strings.Repeat("ab", 32)
	if err := os.WriteFile(filepath.Join(home, ".aimux", "lease"), []byte(pass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func() (string, error) {
		cmd := exec.Command("/bin/sh", "-c", launchScript("http://host.containers.internal:7387", `touch "$HOME/prepared"`, []string{"--session-id", session, "--setting-sources", "", "--tools", "WebSearch,WebFetch", "--mcp-config", `{"mcpServers":{}}`, "it's"})) // #nosec G204 -- the script under test
		cmd.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run()
	if err != nil || !strings.Contains(out, "url=http://host.containers.internal:7387") || !strings.Contains(out, "headers=X-Aimux-Lease: "+pass) || !strings.Contains(out, "args=--session-id "+session+" --setting-sources  --tools WebSearch,WebFetch --mcp-config {\"mcpServers\":{}} it's") {
		t.Fatalf("%v:\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".aimux", "lease")); !os.IsNotExist(err) {
		t.Error("the pass file is still there")
	}
	// The harness's own preparation ran before it started.
	if _, err := os.Stat(filepath.Join(home, "prepared")); err != nil {
		t.Errorf("the harness's preparation did not run: %v", err)
	}
	// A second start finds no pass: it says how to get one, and Claude Code does not start.
	out, err = run()
	if err == nil || strings.Contains(out, "headers=") || !strings.Contains(out, "start a new session") {
		t.Errorf("without a pass: %v\n%s", err, out)
	}
	if strings.Contains(launchScript("http://h:1", ":", []string{"--session-id", session}), pass) {
		t.Error("the script holds a pass")
	}
}

// A name already in use is never taken over: the attach picks another, and the sandbox already there is left alone,
// whatever happens to the attach.
func TestStart_NeverTakesOverASandbox(t *testing.T) {
	m := research(t)
	a, _ := Plan(m, compiledFor(t, m, modelproxy.EntrancePort), modelproxy.EntrancePort, func() string { return session })
	dir := shortDir(t)
	socket := filepath.Join(dir, "mp.sock")
	leases := startLeases(t, socket)
	defer leases.stop()
	o := &openshellStandIn{sandboxes: map[string]bool{a.Sandbox: true}, stdins: map[string]string{}} // someone else's
	h, err := Start(context.Background(), a, Deps{Run: o.run, Leases: modelproxy.LeaseClient{Socket: socket}, PolicyDir: filepath.Join(dir, "policies")})
	if err != nil {
		t.Fatal(err)
	}
	if h.Sandbox == a.Sandbox || h.Compiled.Sandbox != h.Sandbox || !profile.ValidSandboxName(h.Sandbox) {
		t.Fatalf("attached to %q, the plan named %q", h.Sandbox, a.Sandbox)
	}
	if err := h.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !o.sandboxes[a.Sandbox] || o.sandboxes[h.Sandbox] {
		t.Errorf("sandboxes after: %v", o.sandboxes)
	}
	// A failed start deletes only what it made: the pass cannot be put here, and the other sandbox stays.
	o.sandboxes = map[string]bool{"ax-other": true}
	_, err = Start(context.Background(), a, Deps{Run: o.run, Leases: modelproxy.LeaseClient{Socket: filepath.Join(dir, "none.sock")}, PolicyDir: filepath.Join(dir, "policies")})
	if err == nil || !o.sandboxes["ax-other"] || len(o.sandboxes) != 1 {
		t.Errorf("after a failed start: %v, %v", err, o.sandboxes)
	}
}

// Made tells the sandboxes an attach made, whose sessions only their attach can carry on, from every other.
func TestMade(t *testing.T) {
	name, err := sandboxName("research")
	if err != nil {
		t.Fatal(err)
	}
	if !Made(name) {
		t.Errorf("%s not recognised", name)
	}
	for _, other := range []string{"aimux-research", "my-box", "", "ax"} {
		if Made(other) {
			t.Errorf("%q taken for an attach's sandbox", other)
		}
	}
}

// The caller's permission flags go on to the harness in the sandbox; any other argument is refused, by name.
func TestPlan_PermissionArgs(t *testing.T) {
	m := research(t)
	c := compiledFor(t, m, modelproxy.EntrancePort)
	session := "1b4e28ba-2fa1-11d2-883f-0016d3cca427"
	a, err := Plan(m, c, modelproxy.EntrancePort, func() string { return session }, "--permission-mode", "default")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(a.ClaudeArgs); n < 2 || a.ClaudeArgs[n-2] != "--permission-mode" || a.ClaudeArgs[n-1] != "default" {
		t.Errorf("args %q", a.ClaudeArgs)
	}
	if _, err := Plan(m, c, modelproxy.EntrancePort, func() string { return session }, "--dangerously-skip-permissions", "-c"); err == nil || !strings.Contains(err.Error(), "-c") {
		t.Errorf("err %v", err)
	}
}
