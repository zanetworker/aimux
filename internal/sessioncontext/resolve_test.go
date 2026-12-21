package sessioncontext

import (
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/history"
)

func TestResolveProject(t *testing.T) {
	ss := []history.Session{
		{ID: "a", Cwd: "/w/aimux"}, {ID: "b", Cwd: "/w/aimux/internal"}, {ID: "c", Cwd: "/x/notes"},
		{ID: "d", Cwd: "/w/notes"}, {ID: "e", Cwd: "/w/aimux"},
	}
	if p, err := ResolveProject("aimux", "", ss); err != nil || p != "/w/aimux" {
		t.Fatalf("aimux = %q %v", p, err)
	}
	if _, err := ResolveProject("notes", "", ss); err == nil || !strings.Contains(err.Error(), "/x/notes") || !strings.Contains(err.Error(), "/w/notes") {
		t.Fatalf("ambiguous notes: %v, want both paths named", err)
	}
	if p, err := ResolveProject("notes", "/w/notes", ss); err != nil || p != "/w/notes" {
		t.Fatalf("notes with path = %q %v", p, err)
	}
	if _, err := ResolveProject("ghost", "", ss); err == nil {
		t.Fatal("an alias no session folder has resolved")
	}
	// An explicit path needs no session there yet, but must be absolute.
	if p, err := ResolveProject("new", "/w/new/", nil); err != nil || p != "/w/new" {
		t.Fatalf("explicit path = %q %v", p, err)
	}
	if _, err := ResolveProject("new", "rel/new", nil); err == nil {
		t.Fatal("a relative path resolved")
	}
}

func TestResolveSession(t *testing.T) {
	ss := []history.Session{{ID: "abc-1"}, {ID: "abc-2"}, {ID: "xyz-9"}}
	if id, err := ResolveSession("xyz", ss); err != nil || id != "xyz-9" {
		t.Fatalf("xyz = %q %v", id, err)
	}
	if _, err := ResolveSession("abc", ss); err == nil {
		t.Fatal("an ambiguous prefix resolved")
	}
	if id, err := ResolveSession("abc-1", ss); err != nil || id != "abc-1" {
		t.Fatalf("exact = %q %v", id, err)
	}
	if _, err := ResolveSession("nope", ss); err == nil {
		t.Fatal("an unknown id resolved")
	}
	if _, err := ResolveSession("", ss); err == nil {
		t.Fatal("an empty id resolved")
	}
}
