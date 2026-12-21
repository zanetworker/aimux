package sessioncontext

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/history"
)

func newGrantStore(t *testing.T) *GrantStore {
	t.Helper()
	return &GrantStore{Path: filepath.Join(t.TempDir(), "aimux", "session-shares.json")}
}

func TestGrants_MissingFileIsEmpty(t *testing.T) {
	g, err := newGrantStore(t).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Projects) != 0 || len(g.Sessions) != 0 {
		t.Fatalf("grants = %+v, want none", g)
	}
}

func TestGrants_ShareProjectWritesOwnerOnlyFile(t *testing.T) {
	s := newGrantStore(t)
	if err := s.ShareProject("aimux", "/w/aimux"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v, want 0600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(s.Path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v, want 0700", di.Mode().Perm())
	}
	g, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Projects) != 1 || g.Projects[0].Alias != "aimux" || g.Projects[0].Path != "/w/aimux" {
		t.Fatalf("projects = %+v", g.Projects)
	}
	// Sharing again is idempotent; an alias already naming another path is refused.
	if err := s.ShareProject("aimux", "/w/aimux"); err != nil {
		t.Fatal(err)
	}
	if err := s.ShareProject("aimux", "/elsewhere/aimux"); err == nil {
		t.Fatal("an alias bound to another path was accepted")
	}
	if g, _ := s.Load(); len(g.Projects) != 1 {
		t.Fatalf("projects = %+v, want one", g.Projects)
	}
}

func TestGrants_RefusesBadInput(t *testing.T) {
	s := newGrantStore(t)
	for _, c := range []struct{ alias, path string }{{"", "/w/a"}, {"a", ""}, {"a", "relative/a"}, {"a/b", "/w/a"}, {"a", "/"}} {
		if err := s.ShareProject(c.alias, c.path); err == nil {
			t.Errorf("ShareProject(%q, %q) accepted", c.alias, c.path)
		}
	}
	if err := s.ShareSession(""); err == nil {
		t.Error("empty session id accepted")
	}
	if err := s.ShareSession("../x"); err == nil {
		t.Error("path-like session id accepted")
	}
}

func TestGrants_LoadRefusesFileOthersCanRead(t *testing.T) {
	s := newGrantStore(t)
	if err := s.ShareSession("abc"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.Path, 0o644); err != nil { //nolint:gosec // G302: readable by others on purpose
		t.Fatal(err)
	}
	_, err := s.Load()
	if err == nil || !strings.Contains(err.Error(), "owner-only") {
		t.Fatalf("Load = %v, want an owner-only refusal", err)
	}
}

func TestGrants_UnshareRemoves(t *testing.T) {
	s := newGrantStore(t)
	_ = s.ShareProject("aimux", "/w/aimux")
	_ = s.ShareSession("abc")
	if ok, err := s.UnshareProject("aimux"); err != nil || !ok {
		t.Fatalf("UnshareProject = %v %v", ok, err)
	}
	if ok, err := s.UnshareSession("abc"); err != nil || !ok {
		t.Fatalf("UnshareSession = %v %v", ok, err)
	}
	if ok, _ := s.UnshareSession("abc"); ok {
		t.Fatal("second unshare reported a removal")
	}
	g, _ := s.Load()
	if len(g.Projects)+len(g.Sessions) != 0 {
		t.Fatalf("grants = %+v, want none", g)
	}
}

func TestGrants_Match(t *testing.T) {
	g := Grants{Projects: []ProjectGrant{{Alias: "aimux", Path: "/w/aimux"}}, Sessions: []string{"one"}}
	cases := []struct {
		s     history.Session
		alias string
		ok    bool
	}{
		{history.Session{ID: "a", Cwd: "/w/aimux"}, "aimux", true},
		{history.Session{ID: "b", Cwd: "/w/aimux/internal"}, "aimux", true},
		{history.Session{ID: "c", Project: "/w/aimux"}, "", false},         // no cwd: a rebuilt project path never authorizes
		{history.Session{ID: "d", Cwd: "/w/aimux-worktrees/x"}, "", false}, // a sibling with the same prefix
		{history.Session{ID: "e", Cwd: "/w/other"}, "", false},             // not shared
		{history.Session{ID: "one", Cwd: "/w/other/thing"}, "thing", true}, // a single session: its folder's name
		{history.Session{ID: "one", Cwd: "/w/aimux/sub"}, "aimux", true},   // both: the project's alias
		{history.Session{ID: "f", Cwd: "/w/aimux/../other"}, "", false},    // cleaned before matching
	}
	for _, c := range cases {
		alias, ok := g.Match(c.s)
		if alias != c.alias || ok != c.ok {
			t.Errorf("Match(%s %q) = %q %v, want %q %v", c.s.ID, c.s.Cwd+c.s.Project, alias, ok, c.alias, c.ok)
		}
	}
}
