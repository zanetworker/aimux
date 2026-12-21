package profilerun

import (
	"os"
	"testing"
)

// MarkAttached records that a conversation had a session attached, kept
// across store instances (a restart); an unknown session is an error.
func TestStore_MarkAttached(t *testing.T) {
	s := newStore(t)
	if err := s.Put("p1", Meta{Profile: "page", Client: "wingman", URL: "https://a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkAttached("p1"); err != nil {
		t.Fatal(err)
	}
	m, ok := (&Store{Path: s.Path}).Get("p1")
	if !ok || !m.Attached || m.URL != "https://a" || m.Client != "wingman" {
		t.Fatalf("meta = %+v %v", m, ok)
	}
	if err := s.MarkAttached("nope"); err == nil {
		t.Fatal("an unknown session was marked")
	}
}

// Lookup tells a recorded session from a missing one, and fails on an
// unreadable store.
func TestStore_LookupPresence(t *testing.T) {
	s := newStore(t)
	_ = s.Put("p1", Meta{Profile: "page"})
	if m, ok, err := s.Lookup("p1"); err != nil || !ok || m.Profile != "page" {
		t.Fatalf("p1 = %+v %v %v", m, ok, err)
	}
	if _, ok, err := s.Lookup("gone"); err != nil || ok {
		t.Fatalf("gone = %v %v, want missing", ok, err)
	}
	if err := os.WriteFile(s.Path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Lookup("p1"); err == nil {
		t.Fatal("an unreadable store looked up without error")
	}
}

// AttachTracked is kept with the rest of the record.
func TestStore_AttachTrackedPersists(t *testing.T) {
	s := newStore(t)
	if err := s.Put("p1", Meta{Profile: "page", AttachTracked: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkAttached("p1"); err != nil {
		t.Fatal(err)
	}
	if m, ok := (&Store{Path: s.Path}).Get("p1"); !ok || !m.AttachTracked || !m.Attached {
		t.Fatalf("meta = %+v", m)
	}
}
