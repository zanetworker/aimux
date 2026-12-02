package modelproxy

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const testSession = "0fd19e22-3d75-4a7e-9c1f-111111111111"

func newLease(t *testing.T, l *Leases, at time.Time) string {
	t.Helper()
	token, err := l.Put(Lease{Session: testSession, Sandbox: "eng-coding", Profile: "coding"}, at)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// A lease is found by its token until it expires, and gives back who the caller is.
func TestLeases_LookupUntilExpiry(t *testing.T) {
	l := NewLeases()
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	token := newLease(t, l, at)
	if len(token) != 64 {
		t.Fatalf("token %d characters, want 64 hex", len(token))
	}
	got, ok := l.Lookup(token, at.Add(LeaseTTL-time.Second))
	if !ok || got.Session != testSession || got.Sandbox != "eng-coding" || got.Profile != "coding" {
		t.Fatalf("lookup before expiry: %+v %v", got, ok)
	}
	if _, ok := l.Lookup(token, at.Add(LeaseTTL)); ok {
		t.Error("a lease was found at its expiry")
	}
}

// An empty, short or unknown token never matches, even when a lease exists.
func TestLeases_NothingMatchesAnEmptyOrUnknownToken(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	token := newLease(t, l, at)
	for _, bad := range []string{"", " ", token[:63], token + "0", strings.ToUpper(token), "Bearer " + token} {
		if _, ok := l.Lookup(bad, at); ok {
			t.Errorf("token %q matched", bad)
		}
	}
	if _, err := l.Put(Lease{}, at); err == nil {
		t.Error("a lease with no session was stored")
	}
	if _, err := l.Put(Lease{Session: "not-a-uuid"}, at); err == nil {
		t.Error("a lease with a session that is not an id was stored")
	}
}

// Renewing moves the expiry; deleting by session ends every lease of that session; a new lease for a session
// retires the one before it, so a session holds one token at a time.
func TestLeases_RenewDeleteAndReplace(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	first := newLease(t, l, at)
	if err := l.Renew(testSession, at.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Lookup(first, at.Add(LeaseTTL+5*time.Minute)); !ok {
		t.Error("a renewed lease expired at its first expiry")
	}
	second := newLease(t, l, at)
	if _, ok := l.Lookup(first, at); ok {
		t.Error("the earlier token still works after a new lease for the same session")
	}
	l.Delete(testSession)
	if _, ok := l.Lookup(second, at); ok {
		t.Error("a deleted session's lease still works")
	}
	if err := l.Renew(testSession, at); !errors.Is(err, ErrUnknownLease) {
		t.Errorf("renewing a deleted lease: %v", err)
	}
}

// An expired lease cannot be renewed back to life, and is dropped.
func TestLeases_ExpiredIsNotRenewed(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	token := newLease(t, l, at)
	if err := l.Renew(testSession, at.Add(LeaseTTL)); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renewing an expired lease: %v", err)
	}
	if _, ok := l.Lookup(token, at); ok {
		t.Error("an expired lease came back")
	}
}
