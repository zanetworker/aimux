package modelproxy

import (
	"context"
	"errors"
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
	if err := l.RenewToken(successor, at.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Lookup(successor, at.Add(LeaseTTL+5*time.Minute)); !ok {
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
