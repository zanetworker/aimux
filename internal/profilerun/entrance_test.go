package profilerun

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/profile"
)

const entranceBase = "http://host.containers.internal:7387"

var leaseAddr = regexp.MustCompile(`^` + regexp.QuoteMeta(entranceBase) + `/l/([0-9a-f]{64})$`)

// entranceSandbox is newSandbox with profiles compiled for the sandbox entrance and the model proxy's real lease
// table served on a real Unix socket.
func entranceSandbox(t *testing.T) (*SandboxEngine, *sbBackend, *modelproxy.Leases, string) {
	t.Helper()
	e, b := newSandbox(t)
	compile := e.Compile
	e.Compile = func(p string) (profile.Compiled, error) {
		c, err := compile(p)
		c.Provider, c.Providers = profile.EntranceProvider, []string{profile.EntranceProvider}
		return c, err
	}
	dir, err := os.MkdirTemp("/tmp", "pe") // a Unix socket path must fit 104 bytes on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "model-proxy.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	leases := modelproxy.NewLeases()
	srv := &http.Server{Handler: modelproxy.LeaseControl(leases), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	e.ModelEntrance = func() (string, ModelLeases, error) {
		return entranceBase, modelproxy.LeaseClient{Socket: socket}, nil
	}
	return e, b, leases, socket
}

// Each turn reaches the model through the entrance with a lease of its own: put before claude starts, live for
// that session and sandbox while it runs, gone once it ends, never on a command line.
func TestSandboxEngine_TurnsUseTheEntranceWithALeaseEach(t *testing.T) {
	e, b, leases, _ := entranceSandbox(t)
	session, err := e.New(context.Background(), Meta{Profile: "work-readonly"}, "")
	if err != nil {
		t.Fatal(err)
	}
	var live []modelproxy.Lease
	b.onExec = func(addr string) {
		if m := leaseAddr.FindStringSubmatch(addr); m != nil {
			if l, ok := leases.Lookup(m[1], time.Now()); ok {
				live = append(live, l)
			}
		}
	}
	for range 2 {
		if _, _, err := sendCollect(t, e, session, "q"); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.execs) != 2 || len(live) != 2 {
		t.Fatalf("%d execs, %d with a live lease", len(b.execs), len(live))
	}
	if b.execs[0].modelAddr == b.execs[1].modelAddr {
		t.Error("two turns shared a lease")
	}
	for i, x := range b.execs {
		m := leaseAddr.FindStringSubmatch(x.modelAddr)
		if m == nil {
			t.Fatalf("exec %d: model address %q", i, x.modelAddr)
		}
		if live[i].Session != session || live[i].Sandbox != x.sandbox || live[i].Profile != "work-readonly" {
			t.Errorf("exec %d: lease %+v", i, live[i])
		}
		if _, ok := leases.Lookup(m[1], time.Now()); ok {
			t.Errorf("exec %d: lease still live after the turn", i)
		}
		for _, a := range x.args {
			if strings.Contains(a, m[1]) {
				t.Errorf("exec %d: lease on the command line", i)
			}
		}
	}
}

// With the entrance not answering, the turn is refused before claude starts, saying why: a sandbox compiled for
// the entrance has no other way to a model.
func TestSandboxEngine_EntranceDownRefusesTheTurn(t *testing.T) {
	e, b, _, socket := entranceSandbox(t)
	_ = os.Remove(socket)
	session, _ := e.New(context.Background(), Meta{Profile: "work-readonly"}, "")
	_, _, err := sendCollect(t, e, session, "q")
	if err == nil || !strings.Contains(err.Error(), "sandbox entrance") || len(b.execs) != 0 {
		t.Fatalf("err %v, %d execs", err, len(b.execs))
	}
}

// A profile compiled for the entrance with no entrance configured, or the other way round, is refused: the
// policy and the route must agree, or the turn would have no way to a model or two.
func TestSandboxEngine_EntranceAndPolicyMustAgree(t *testing.T) {
	e, b, _, _ := entranceSandbox(t)
	e.ModelEntrance = nil
	session, _ := e.New(context.Background(), Meta{Profile: "work-readonly"}, "")
	if _, _, err := sendCollect(t, e, session, "q"); err == nil || len(b.execs) != 0 {
		t.Errorf("entrance policy, no entrance: err %v, %d execs", err, len(b.execs))
	}
	e2, b2, _, _ := entranceSandbox(t)
	e2.Compile = func(p string) (profile.Compiled, error) { return compiledFor(p), nil } // the provider's own route
	session, _ = e2.New(context.Background(), Meta{Profile: "work-readonly"}, "")
	if _, _, err := sendCollect(t, e2, session, "q"); err == nil || len(b2.execs) != 0 {
		t.Errorf("entrance on, direct policy: err %v, %d execs", err, len(b2.execs))
	}
}

// A proxy restart empties its lease table; the running turn puts its lease back at the next renewal, which comes
// often enough that claude's retries ride it out (the address the sandbox holds stays good: same token).
func TestSandboxEngine_LeaseIsBackSoonAfterAProxyRestart(t *testing.T) {
	e, b, leases, _ := entranceSandbox(t)
	e.ModelRenewEvery = 20 * time.Millisecond
	release := make(chan struct{})
	b.block = release
	back := make(chan bool, 1)
	b.onExec = func(addr string) {
		m := leaseAddr.FindStringSubmatch(addr)
		go func() {
			leases.Delete(sessionOf(leases, m[1])) // the restart
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if _, ok := leases.Lookup(m[1], time.Now()); ok {
					back <- true
					close(release)
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			back <- false
			close(release)
		}()
	}
	session, _ := e.New(context.Background(), Meta{Profile: "work-readonly"}, "")
	if _, _, err := sendCollect(t, e, session, "q"); err != nil {
		t.Fatal(err)
	}
	if !<-back {
		t.Fatal("the lease was not put back after the proxy lost it")
	}
}

// sessionOf is the session a live token's lease is for.
func sessionOf(leases *modelproxy.Leases, token string) string {
	l, _ := leases.Lookup(token, time.Now())
	return l.Session
}

// The default renewal of a model lease is short: a lost lease must come back within Claude Code's retries.
func TestModelLeaseRenewsOften(t *testing.T) {
	if modelLeaseRenewEvery > 15*time.Second {
		t.Fatalf("model leases renew every %s", modelLeaseRenewEvery)
	}
}

// The entrance can be switched off while the engine runs: ModelEntrance answering an empty address means off,
// so a profile compiled for direct access runs, and one compiled for the entrance is refused.
func TestSandboxEngine_EntranceSwitchedOff(t *testing.T) {
	e, b, _, _ := entranceSandbox(t)
	e.ModelEntrance = func() (string, ModelLeases, error) { return "", nil, nil }
	session, _ := e.New(context.Background(), Meta{Profile: "work-readonly"}, "")
	if _, _, err := sendCollect(t, e, session, "q"); err == nil || len(b.execs) != 0 {
		t.Errorf("compiled for the entrance, entrance off: err %v, %d execs", err, len(b.execs))
	}
	e.Compile = func(p string) (profile.Compiled, error) { return compiledFor(p), nil }
	if _, _, err := sendCollect(t, e, session, "q"); err != nil || len(b.execs) != 1 || b.execs[0].modelAddr != "" {
		t.Errorf("direct, entrance off: err %v, execs %+v", err, b.execs)
	}
}
