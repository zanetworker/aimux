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
	token, err := NewLeaseToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Put(Lease{Session: testSession, Sandbox: "eng-coding", Profile: "coding"}, token, at); err != nil {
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
	good, _ := NewLeaseToken()
	for name, bad := range map[string]struct {
		l     Lease
		token string
	}{
		"no session":      {Lease{Sandbox: "s"}, good},
		"not an id":       {Lease{Session: "not-a-uuid", Sandbox: "s"}, good},
		"no sandbox":      {Lease{Session: testSession}, good},
		"empty token":     {Lease{Session: testSession, Sandbox: "s"}, ""},
		"short token":     {Lease{Session: testSession, Sandbox: "s"}, good[:63]},
		"not a hex token": {Lease{Session: testSession, Sandbox: "s"}, strings.Repeat("z", 64)},
	} {
		if err := l.Put(bad.l, bad.token, at); err == nil {
			t.Errorf("%s: stored", name)
		}
	}
}

// Renewing moves the expiry; deleting by session ends every lease of that session; a new lease for a session
// retires the one before it, so a session holds one token at a time.
func TestLeases_RenewDeleteAndReplace(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	first := newLease(t, l, at)
	if err := l.RenewToken(first, at.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Lookup(first, at.Add(LeaseTTL+20*time.Second)); !ok {
		t.Error("a renewed lease expired at its first expiry")
	}
	second := newLease(t, l, at)
	if _, ok := l.Lookup(first, at); ok {
		t.Error("the earlier token still works after a new lease for the same session")
	}
	l.DeleteToken(second)
	if _, ok := l.Lookup(second, at); ok {
		t.Error("a deleted session's lease still works")
	}
	if err := l.RenewToken(second, at); !errors.Is(err, ErrUnknownLease) {
		t.Errorf("renewing a deleted lease: %v", err)
	}
}

// An expired lease cannot be renewed back to life, and is dropped.
func TestLeases_ExpiredIsNotRenewed(t *testing.T) {
	l := NewLeases()
	at := time.Now()
	token := newLease(t, l, at)
	if err := l.RenewToken(token, at.Add(LeaseTTL)); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renewing an expired lease: %v", err)
	}
	if _, ok := l.Lookup(token, at); ok {
		t.Error("an expired lease came back")
	}
}

// A launcher puts the same token again after the proxy restarted (an empty table), and the sandbox, which holds
// only that token, goes on.
func TestLeases_TheSameTokenAfterARestart(t *testing.T) {
	at := time.Now()
	token := newLease(t, NewLeases(), at)
	restarted := NewLeases()
	if err := restarted.Put(Lease{Session: testSession, Sandbox: "eng-coding"}, token, at); err != nil {
		t.Fatal(err)
	}
	if _, ok := restarted.Lookup(token, at); !ok {
		t.Error("the token put again does not work")
	}
}

// A lease lives 60 s, counted on the wall clock: Go's monotonic clock stops while a Mac sleeps, so an expiry
// read from it would outlive the minute.
func TestLeases_SixtySecondsOnTheWallClock(t *testing.T) {
	if LeaseTTL != time.Minute {
		t.Fatalf("LeaseTTL %s, want 60s", LeaseTTL)
	}
	l := NewLeases()
	at := time.Now() // carries a monotonic reading
	token := newLease(t, l, at)
	h := l.bySession[testSession]
	if strings.Contains(h.expires.String(), "m=") {
		t.Errorf("expiry %s carries a monotonic reading", h.expires)
	}
	// A time with the same monotonic reading but a later wall clock (as after a sleep) is past the expiry.
	afterSleep := at.Add(10 * time.Second).Round(0).Add(time.Minute)
	if _, ok := l.Lookup(token, afterSleep); ok {
		t.Error("a lease outlived 60 s of wall time")
	}
}
