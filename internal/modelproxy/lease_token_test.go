package modelproxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Renew and end name the lease by its token: the holder of a lease a newer one replaced (a turn that ended, an
// attach that went stale) can neither keep its own alive nor end its successor's.
func TestLeases_RenewAndDeleteByToken(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	old := newLease(t, l, at)
	successor := newLease(t, l, at) // same session: the old token is retired
	if err := l.RenewToken(old, at); !errors.Is(err, ErrUnknownLease) {
		t.Errorf("renewing a retired token: %v", err)
	}
	l.DeleteToken(old)
	if _, ok := l.Lookup(successor, at); !ok {
		t.Fatal("ending a retired token ended its successor")
	}
	if err := l.RenewToken(successor, at.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Lookup(successor, at.Add(LeaseTTL+20*time.Second)); !ok {
		t.Error("the renewed lease expired at its first expiry")
	}
	l.DeleteToken(successor)
	if _, ok := l.Lookup(successor, at); ok {
		t.Error("an ended lease still works")
	}
	for _, bad := range []string{"", "short", successor + "0"} {
		if err := l.RenewToken(bad, at); !errors.Is(err, ErrUnknownLease) {
			t.Errorf("renewing %q: %v", bad, err)
		}
	}
}

// Through the socket, the same: the client names the token, in the body, never in the path.
func TestLeaseClient_ByToken(t *testing.T) {
	path, leases := socketLeases(t)
	c := LeaseClient{Socket: path}
	ctx := context.Background()
	old, _ := NewLeaseToken()
	successor, _ := NewLeaseToken()
	lease := Lease{Session: testSession, Sandbox: "eng-coding"}
	if err := c.Put(ctx, lease, old); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx, lease, successor); err != nil {
		t.Fatal(err)
	}
	if err := c.Renew(ctx, old); !errors.Is(err, ErrUnknownLease) {
		t.Errorf("renewing the retired token: %v", err)
	}
	if err := c.Delete(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, ok := leases.Lookup(successor, time.Now()); !ok {
		t.Fatal("ending the retired token ended its successor")
	}
	if err := c.Renew(ctx, successor); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, successor); err != nil {
		t.Fatal(err)
	}
	if _, ok := leases.Lookup(successor, time.Now()); ok {
		t.Error("an ended lease still works")
	}
}

// Putting a lease again (after a restart) only fills an empty slot: a holder whose lease a newer one replaced
// cannot put its own back over the successor. A fresh put replaces, as a new turn does.
func TestLeases_PutAgainDoesNotReplace(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	old := newLease(t, l, at)
	successor := newLease(t, l, at)
	err := l.PutAgain(Lease{Session: testSession, Sandbox: "eng-coding"}, old, at)
	if !errors.Is(err, ErrLeaseReplaced) {
		t.Fatalf("putting a replaced lease back: %v", err)
	}
	if _, ok := l.Lookup(successor, at); !ok {
		t.Fatal("the successor was replaced")
	}
	l.deleteSession(testSession) // the proxy restarted
	if err := l.PutAgain(Lease{Session: testSession, Sandbox: "eng-coding"}, successor, at); err != nil {
		t.Fatalf("putting back after a restart: %v", err)
	}
	if _, ok := l.Lookup(successor, at); !ok {
		t.Error("the lease is not back")
	}
}

// One token serves one session.
func TestLeases_TokenOfAnotherSession(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	token := newLease(t, l, at)
	if err := l.Put(Lease{Session: "11111111-2222-4333-8444-555555555555", Sandbox: "s"}, token, at); err == nil {
		t.Error("a token already held by another session was taken")
	}
}

// Through the socket: put-again is refused while another lease holds the session; a proxy that does not know the
// token routes (an older build) is said as such, not taken for a lost lease.
func TestLeaseClient_PutAgainAndOlderProxy(t *testing.T) {
	path, _ := socketLeases(t)
	c := LeaseClient{Socket: path}
	ctx := context.Background()
	old, _ := NewLeaseToken()
	successor, _ := NewLeaseToken()
	lease := Lease{Session: testSession, Sandbox: "eng-coding"}
	_ = c.Put(ctx, lease, old)
	_ = c.Put(ctx, lease, successor)
	if err := c.PutAgain(ctx, lease, old); !errors.Is(err, ErrLeaseReplaced) {
		t.Errorf("put again over a successor: %v", err)
	}
	older := olderProxySocket(t)
	if err := (LeaseClient{Socket: older}).Renew(ctx, successor); err == nil || errors.Is(err, ErrUnknownLease) || !strings.Contains(err.Error(), "upgrade") {
		t.Errorf("an older proxy: %v", err)
	}
}

// olderProxySocket serves only the routes an older build had: PUT /v1/leases and the session-keyed ones.
func olderProxySocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "model-proxy.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/leases", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"expires":"2026-12-04T12:00:00Z"}`)) // an older build's answer: no api
	})
	mux.HandleFunc("POST /v1/leases/{session}/renew", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return path
}

// A proxy a build behind accepts the put, so the put itself checks the API the proxy speaks: an older one is
// refused before the turn starts, naming the upgrade, rather than failing later at a renewal or not at all.
func TestLeaseClient_PutRefusesAnOlderProxy(t *testing.T) {
	token, _ := NewLeaseToken()
	err := LeaseClient{Socket: olderProxySocket(t)}.Put(context.Background(), Lease{Session: testSession, Sandbox: "s"}, token)
	if !errors.Is(err, ErrOlderProxy) {
		t.Errorf("put on an older proxy: %v", err)
	}
}

// A proxy that takes the lease in the address (API 2) cannot read it from the header: it is a build behind.
func TestLeaseClient_PutRefusesAnAddressLeaseProxy(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "l2")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "model-proxy.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"expires":"2026-12-04T12:00:00Z","api":2}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	token, _ := NewLeaseToken()
	if err := (LeaseClient{Socket: path}).Put(context.Background(), Lease{Session: testSession, Sandbox: "s"}, token); !errors.Is(err, ErrOlderProxy) {
		t.Errorf("put on an API 2 proxy: %v", err)
	}
}
