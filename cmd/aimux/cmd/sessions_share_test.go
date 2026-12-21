package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/sessioncontext"
)

func shareRun(t *testing.T, store *sessioncontext.GrantStore, args ...string) (string, error) {
	t.Helper()
	discover := func(history.DiscoverOpts, string) ([]history.Session, error) {
		return []history.Session{{ID: "abc-123", Cwd: "/w/aimux"}, {ID: "def-456", Cwd: "/w/notes"}}, nil
	}
	var out bytes.Buffer
	var cmd = newSessionsShareCmds(discover, func() *sessioncontext.GrantStore { return store })
	parent := &cobra.Command{Use: "sessions", SilenceUsage: true, SilenceErrors: true}
	for _, c := range cmd {
		parent.AddCommand(c)
	}
	parent.SetOut(&out)
	parent.SetErr(&out)
	parent.SetArgs(args)
	err := parent.Execute()
	return out.String(), err
}

func TestSessionsShare_ProjectSessionUnshareShared(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	if out, err := shareRun(t, store, "share", "--project", "aimux"); err != nil || !strings.Contains(out, "/w/aimux") {
		t.Fatalf("share project: %q %v", out, err)
	}
	if out, err := shareRun(t, store, "share", "--session", "def"); err != nil || !strings.Contains(out, "def-456") {
		t.Fatalf("share session: %q %v", out, err)
	}
	g, _ := store.Load()
	if len(g.Projects) != 1 || g.Projects[0].Path != "/w/aimux" || len(g.Sessions) != 1 || g.Sessions[0] != "def-456" {
		t.Fatalf("grants = %+v", g)
	}
	out, err := shareRun(t, store, "shared")
	if err != nil || !strings.Contains(out, "aimux") || !strings.Contains(out, "def-456") {
		t.Fatalf("shared: %q %v", out, err)
	}
	if out, err := shareRun(t, store, "unshare", "--project", "aimux"); err != nil || !strings.Contains(out, "aimux") {
		t.Fatalf("unshare: %q %v", out, err)
	}
	if _, err := shareRun(t, store, "unshare", "--project", "aimux"); err == nil {
		t.Fatal("unsharing what is not shared succeeded")
	}
	if _, err := shareRun(t, store, "unshare", "--session", "def-456"); err != nil {
		t.Fatal(err)
	}
	if g, _ := store.Load(); len(g.Projects)+len(g.Sessions) != 0 {
		t.Fatalf("grants left: %+v", g)
	}
}

func TestSessionsShare_NeedsExactlyOneTarget(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	for _, args := range [][]string{{"share"}, {"share", "--project", "aimux", "--session", "abc"}, {"unshare"}} {
		if _, err := shareRun(t, store, args...); err == nil {
			t.Errorf("%v succeeded", args)
		}
	}
	if _, err := shareRun(t, store, "share", "--project", "ghost"); err == nil {
		t.Error("an unknown project was shared")
	}
	if g, _ := store.Load(); len(g.Projects)+len(g.Sessions) != 0 {
		t.Fatalf("a failed share wrote %+v", g)
	}
}

func TestSessionsShared_JSON(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	_ = store.ShareProject("aimux", "/w/aimux")
	jsonOutput = true
	defer func() { jsonOutput = false }()
	out, err := shareRun(t, store, "shared")
	if err != nil {
		t.Fatal(err)
	}
	var g sessioncontext.Grants
	if err := json.Unmarshal([]byte(out), &g); err != nil || len(g.Projects) != 1 || g.Projects[0].Alias != "aimux" {
		t.Fatalf("json %q: %v %+v", out, err, g)
	}
}

// Unsharing one grant says when another still covers it.
func TestSessionsUnshare_ReportsRemainingCoverage(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	_ = store.ShareProject("aimux", "/w/aimux")
	_ = store.ShareSession("abc-123")
	out, err := shareRun(t, store, "unshare", "--session", "abc-123")
	if err != nil || !strings.Contains(out, "still shared through project aimux") {
		t.Fatalf("unshare session: %q %v", out, err)
	}
	_ = store.ShareProject("inner", "/w/aimux/internal")
	out, err = shareRun(t, store, "unshare", "--project", "inner")
	if err != nil || !strings.Contains(out, "still shared through project aimux") {
		t.Fatalf("unshare nested project: %q %v", out, err)
	}
	_, _ = store.UnshareProject("aimux")
	_ = store.ShareSession("def-456")
	if out, _ := shareRun(t, store, "unshare", "--session", "def-456"); strings.Contains(out, "still shared") {
		t.Fatalf("nothing else covers it: %q", out)
	}
}

// Removing a project names the narrower grants inside it that still share
// sessions there.
func TestSessionsUnshare_NamesNarrowerGrants(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	_ = store.ShareProject("aimux", "/w/aimux")
	_ = store.ShareProject("inner", "/w/aimux/internal")
	_ = store.ShareSession("abc-123")
	out, err := shareRun(t, store, "unshare", "--project", "aimux")
	if err != nil || !strings.Contains(out, "Stopped sharing aimux") || !strings.Contains(out, "project inner") || !strings.Contains(out, "session abc-123") {
		t.Fatalf("unshare parent: %q %v", out, err)
	}
}

// When the sessions cannot be listed after a project is removed, unshare
// says single shares inside it could not be checked.
func TestSessionsUnshare_SaysWhenCoverageIsUnknown(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	_ = store.ShareProject("aimux", "/w/aimux")
	_ = store.ShareSession("abc-123")
	failing := func(history.DiscoverOpts, string) ([]history.Session, error) { return nil, errors.New("disk gone") }
	var out bytes.Buffer
	parent := &cobra.Command{Use: "sessions", SilenceUsage: true, SilenceErrors: true}
	for _, c := range newSessionsShareCmds(failing, func() *sessioncontext.GrantStore { return store }) {
		parent.AddCommand(c)
	}
	parent.SetOut(&out)
	parent.SetArgs([]string{"unshare", "--project", "aimux"})
	if err := parent.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "could not be checked") {
		t.Fatalf("output %q", out.String())
	}
}

// A single share whose session discovery did not find (an unreadable
// folder) is reported as unchecked, not silently passed over.
func TestSessionsUnshare_ReportsSharesNotFound(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	_ = store.ShareProject("aimux", "/w/aimux")
	_ = store.ShareSession("abc-123")
	_ = store.ShareSession("zzz-999") // not in discovery
	out, err := shareRun(t, store, "unshare", "--project", "aimux")
	if err != nil || !strings.Contains(out, "session abc-123") || !strings.Contains(out, "zzz-999") || !strings.Contains(out, "could not be checked") {
		t.Fatalf("output %q %v", out, err)
	}
}

// A single share whose session recorded no folder cannot be placed inside
// or outside the removed project: it is reported as unchecked.
func TestSessionsUnshare_ReportsSharesWithoutAFolder(t *testing.T) {
	store := &sessioncontext.GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	_ = store.ShareProject("aimux", "/w/aimux")
	_ = store.ShareSession("nocwd-1")
	discover := func(history.DiscoverOpts, string) ([]history.Session, error) {
		return []history.Session{{ID: "nocwd-1"}}, nil
	}
	var out bytes.Buffer
	parent := &cobra.Command{Use: "sessions", SilenceUsage: true, SilenceErrors: true}
	for _, c := range newSessionsShareCmds(discover, func() *sessioncontext.GrantStore { return store }) {
		parent.AddCommand(c)
	}
	parent.SetOut(&out)
	parent.SetArgs([]string{"unshare", "--project", "aimux"})
	if err := parent.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "nocwd-1") || !strings.Contains(out.String(), "could not be checked") {
		t.Fatalf("output %q", out.String())
	}
}
