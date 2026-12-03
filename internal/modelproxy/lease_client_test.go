package modelproxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// socketLeases serves LeaseControl over a real Unix socket and returns its path and table.
func socketLeases(t *testing.T) (string, *Leases) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lc") // a Unix socket path must fit 104 bytes on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "model-proxy.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	leases := NewLeases()
	srv := &http.Server{Handler: LeaseControl(leases), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return path, leases
}

// A launcher puts a lease with its own token, renews it and ends it, through the socket; the proxy's table
// follows each step.
func TestLeaseClient_PutRenewDelete(t *testing.T) {
	path, leases := socketLeases(t)
	c := LeaseClient{Socket: path}
	token, _ := NewLeaseToken()
	ctx := context.Background()
	if err := c.Put(ctx, Lease{Session: testSession, Sandbox: "eng-coding", Profile: "coding"}, token); err != nil {
		t.Fatal(err)
	}
	if l, ok := leases.Lookup(token, time.Now()); !ok || l.Sandbox != "eng-coding" {
		t.Fatalf("lease not in the table: %+v %v", l, ok)
	}
	if err := c.Renew(ctx, testSession); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, testSession); err != nil {
		t.Fatal(err)
	}
	if _, ok := leases.Lookup(token, time.Now()); ok {
		t.Error("a deleted lease still works")
	}
	if err := c.Renew(ctx, testSession); !errors.Is(err, ErrUnknownLease) {
		t.Errorf("renewing an ended lease: %v, want ErrUnknownLease (the launcher puts it again)", err)
	}
}

// A refused lease and a proxy that is not there are errors that say so, and never carry the token.
func TestLeaseClient_Errors(t *testing.T) {
	path, _ := socketLeases(t)
	token, _ := NewLeaseToken()
	err := LeaseClient{Socket: path}.Put(context.Background(), Lease{Session: "not-an-id", Sandbox: "s"}, token)
	if err == nil || containsToken(err, token) {
		t.Errorf("a refused lease: %v", err)
	}
	err = LeaseClient{Socket: filepath.Join(t.TempDir(), "none.sock")}.Put(context.Background(), Lease{Session: testSession, Sandbox: "s"}, token)
	if !errors.Is(err, ErrEntranceDown) || containsToken(err, token) {
		t.Errorf("no proxy: %v, want ErrEntranceDown", err)
	}
}

func containsToken(err error, token string) bool {
	return err != nil && len(token) > 0 && contains(err.Error(), token)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
