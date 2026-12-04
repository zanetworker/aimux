package cmd

import (
	"bytes"
	"context"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shortHome is a home folder whose socket path fits a Unix socket's 104 bytes on macOS, which t.TempDir's does not.
func shortHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "mp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	return home
}

// The entrance opens a listener and a control socket: a launcher puts a lease on the socket, and a request with
// that lease reaches the proxy's handler through the listener, with the owner's login and without the lease.
func TestStartSandboxEntrance(t *testing.T) {
	home := shortHome(t)
	seenCh := make(chan http.Header, 2)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seenCh <- r.Header.Clone(); w.WriteHeader(http.StatusOK) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entrance, err := startSandboxEntrance(ctx, home, "127.0.0.1:0", next, "proxy-key")
	if err != nil {
		t.Fatal(err)
	}
	defer entrance.Close()
	socket := filepath.Join(home, ".aimux", "model-proxy.sock")
	if entrance.Socket != socket {
		t.Fatalf("socket %q, want %q", entrance.Socket, socket)
	}
	viaSocket := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	token := strings.Repeat("ab", 32)
	req, _ := http.NewRequest(http.MethodPut, "http://model-proxy/v1/leases", strings.NewReader(`{"session":"0fd19e22-3d75-4a7e-9c1f-111111111111","sandbox":"eng-coding","token":"`+token+`"}`))
	res, err := viaSocket.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	put := struct{ Token string }{token}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("put a lease: HTTP %d", res.StatusCode)
	}
	call := func(token string) int {
		body := `{"model":"claude-sonnet-5-5","messages":[]}`
		r, _ := http.NewRequest(http.MethodPost, "http://"+entrance.Addr+"/v1/messages", bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer claude-codes-own-login")
		r.Header.Set(modelproxy.LeaseHeader, token)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		return res.StatusCode
	}
	// Just started: a malformed lease is refused; an unknown well-formed one is "restarting, retry" (503), since
	// its holder may be putting it back. Neither reaches the proxy.
	if code := call("not-a-lease"); code != http.StatusUnauthorized || len(seenCh) != 0 {
		t.Fatalf("a malformed lease: HTTP %d, reached the proxy %v", code, len(seenCh) != 0)
	}
	if code := call(strings.Repeat("0", 64)); code != http.StatusServiceUnavailable || len(seenCh) != 0 {
		t.Fatalf("an unknown lease just after the start: HTTP %d, reached the proxy %v", code, len(seenCh) != 0)
	}
	if code := call(put.Token); code != http.StatusOK {
		t.Fatalf("the lease: HTTP %d", code)
	}
	if seen := <-seenCh; seen.Get("Authorization") != "Bearer claude-codes-own-login" {
		t.Fatalf("the lease: Authorization %q", seen.Get("Authorization"))
	}
}

// A second proxy on the same home is refused the control socket rather than taking it over.
func TestStartSandboxEntrance_OneAtATime(t *testing.T) {
	home := shortHome(t)
	ctx := context.Background()
	first, err := startSandboxEntrance(ctx, home, "127.0.0.1:0", http.NotFoundHandler(), "proxy-key")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := startSandboxEntrance(ctx, home, "127.0.0.1:0", http.NotFoundHandler(), "proxy-key"); err == nil {
		second.Close()
		t.Fatal("a second entrance took the control socket")
	} else if !strings.Contains(err.Error(), "another model proxy is running") {
		t.Fatalf("error %v", err)
	}
}

// The entrance answers Claude models through the Anthropic engine, so it is refused without it, before anything
// is opened, rather than sending a sandbox's Claude conversation to Codex.
func TestModelProxyServe_EntranceNeedsAnthropic(t *testing.T) {
	cmd := newModelProxyServeCmd()
	cmd.SetArgs([]string{"--sandbox-entrance", "--port", "0"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--anthropic") {
		t.Fatalf("serve --sandbox-entrance without --anthropic: %v", err)
	}
}
