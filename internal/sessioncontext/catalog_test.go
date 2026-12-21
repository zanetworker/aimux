package sessioncontext

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/provider"
)

// rig is a projects folder of real Claude Code transcripts, the real
// Claude store over it, and a grants file.
type rig struct {
	t        *testing.T
	projects string
	grants   *GrantStore
	svc      *Service
	now      time.Time
	mu       sync.Mutex
	searched [][]string // ids each search was limited to
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, projects: filepath.Join(t.TempDir(), "projects"), now: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
	r.grants = &GrantStore{Path: filepath.Join(t.TempDir(), "shares.json")}
	claude := &provider.Claude{ProjectsDir: r.projects}
	r.svc = &Service{Grants: r.grants, Root: r.projects, Tail: claude, Scanner: NewScanner(nil),
		Sessions: func(context.Context) ([]history.Session, error) { return claude.Sessions(history.DiscoverOpts{}) },
		Now:      func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now },
		Search: func(_ context.Context, q string, limit int, ids []string) ([]string, error) {
			r.mu.Lock()
			r.searched = append(r.searched, ids)
			r.mu.Unlock()
			if q == "nothing" {
				return nil, nil
			}
			return ids[:min(1, len(ids))], nil
		}}
	return r
}

func (r *rig) advance(d time.Duration) { r.mu.Lock(); r.now = r.now.Add(d); r.mu.Unlock() }

// session writes a transcript for id that ran in cwd; build adds turns.
func (r *rig) session(id, cwd string, extra map[string]any, build func(*transcript)) string {
	r.t.Helper()
	tr := newTranscript(r.t)
	tr.extra = map[string]any{"cwd": cwd, "sessionId": id}
	for k, v := range extra {
		tr.extra[k] = v
	}
	build(tr)
	dir := filepath.Join(r.projects, strings.ReplaceAll(cwd, "/", "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(tr.lines, "\n")+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return p
}

func chat(q, a string) func(*transcript) {
	return func(tr *transcript) { tr.user(q).reply(a, "") }
}

func TestCatalog_ListsOnlySharedEligibleSessionsWithoutLeakingThem(t *testing.T) {
	r := newRig(t)
	r.session("aaaa-1", "/w/aimux", nil, chat("PROMPT-SECRET-TITLE how do I fix the router", "like this"))
	r.session("aaaa-2", "/w/aimux/internal", nil, chat("second", "ok"))
	r.session("bbbb-1", "/w/other", nil, chat("not shared", "no"))
	r.session("cccc-1", "/w/aimux", map[string]any{"entrypoint": "sdk-cli"}, chat("automated run", "x"))
	// Subagent and hidden sessions: TestEligible (Discover's subagent rule is heuristic).
	if err := r.grants.ShareProject("aimux", "/w/aimux"); err != nil {
		t.Fatal(err)
	}
	got, err := r.svc.Catalog(context.Background(), "wingman", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("catalog = %+v, want the two shared sessions", got)
	}
	raw, _ := json.Marshal(got)
	for _, leak := range []string{"aaaa-1", "aaaa-2", "/w/aimux", "PROMPT-SECRET-TITLE", "how do I fix", r.projects, "cccc", "dddd", "bbbb"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("catalog response holds %q: %s", leak, raw)
		}
	}
	for _, e := range got {
		if e.Project != "aimux" || e.Label == "" || e.Ref == "" || e.Time.IsZero() {
			t.Errorf("entry %+v", e)
		}
	}
	if got[0].Ref == got[1].Ref {
		t.Fatal("two entries share a reference")
	}
}

func TestCatalog_LabelIsAWrittenTitleNeverThePrompt(t *testing.T) {
	r := newRig(t)
	p := r.session("aaaa-1", "/w/aimux", nil, chat("PROMPT-WORDS here", "ok"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	if len(got) != 1 || strings.Contains(got[0].Label, "PROMPT-WORDS") {
		t.Fatalf("catalog = %+v", got)
	}
	if err := history.UpdateMeta(p, func(m *history.Meta) { m.Title = "Router fix"; m.TitleBy = "owner" }); err != nil {
		t.Fatal(err)
	}
	got, _ = r.svc.Catalog(context.Background(), "wingman", "", 10)
	if len(got) != 1 || got[0].Label != "Router fix" {
		t.Fatalf("catalog = %+v, want the owner's title", got)
	}
	// A title holding a credential is not shown.
	_ = history.UpdateMeta(p, func(m *history.Meta) { m.Title = "debug " + fakeGitHubToken })
	got, _ = r.svc.Catalog(context.Background(), "wingman", "", 10)
	if len(got) != 1 || strings.Contains(got[0].Label, "ghp_") {
		t.Fatalf("catalog = %+v", got)
	}
}

func TestCatalog_SingleSessionShareAndLimit(t *testing.T) {
	r := newRig(t)
	r.session("aaaa-1", "/w/aimux", nil, chat("a", "b"))
	r.session("eeee-1", "/w/notes", nil, chat("a", "b"))
	r.session("eeee-2", "/w/notes", nil, chat("a", "b"))
	_ = r.grants.ShareSession("eeee-1")
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	if len(got) != 1 || got[0].Project != "notes" {
		t.Fatalf("catalog = %+v, want eeee-1 as notes", got)
	}
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	if got, _ := r.svc.Catalog(context.Background(), "wingman", "", 1); len(got) != 1 {
		t.Fatalf("limit 1 gave %d", len(got))
	}
	if got, _ := r.svc.Catalog(context.Background(), "wingman", "", 0); len(got) != 0 {
		t.Fatalf("limit 0 gave %d", len(got))
	}
}

func TestCatalog_QuerySearchesOnlyEligibleSessions(t *testing.T) {
	r := newRig(t)
	r.session("aaaa-1", "/w/aimux", nil, chat("a", "b"))
	r.session("bbbb-1", "/w/other", nil, chat("a", "b"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, err := r.svc.Catalog(context.Background(), "wingman", "router", 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("catalog = %+v %v", got, err)
	}
	if len(r.searched) != 1 || len(r.searched[0]) != 1 || r.searched[0][0] != "aaaa-1" {
		t.Fatalf("search limited to %v, want only the shared session", r.searched)
	}
	if got, _ := r.svc.Catalog(context.Background(), "wingman", "nothing", 10); len(got) != 0 {
		t.Fatalf("no hits gave %+v", got)
	}
	// With nothing shared, search is never asked.
	r2 := newRig(t)
	r2.session("aaaa-1", "/w/aimux", nil, chat("a", "b"))
	_, _ = r2.svc.Catalog(context.Background(), "wingman", "router", 10)
	if len(r2.searched) != 0 {
		t.Fatalf("searched %v with nothing shared", r2.searched)
	}
}

func TestCatalog_UnreadableGrantsFail(t *testing.T) {
	r := newRig(t)
	_ = r.grants.ShareSession("x")
	_ = os.Chmod(r.grants.Path, 0o644) //nolint:gosec // G302: the test makes the file readable by others on purpose
	if _, err := r.svc.Catalog(context.Background(), "wingman", "", 10); err == nil {
		t.Fatal("catalog served from a shares file others can read")
	}
}

func codeOf(err error) string {
	e, _ := errcode.Of(err)
	if e == nil {
		return ""
	}
	return e.Code
}

func TestAttach_ResolvesForTheSameClientWithinTTL(t *testing.T) {
	r := newRig(t)
	r.session("aaaa-1", "/w/aimux", nil, chat("what did we decide", "use the queue"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	ref := got[0].Ref

	if _, err := r.svc.Attach(context.Background(), ref, "other"); codeOf(err) != errcode.AttachmentExpired {
		t.Fatalf("another client: %v, want attachment_expired", err)
	}
	a, err := r.svc.Attach(context.Background(), ref, "wingman")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.Text, "use the queue") || a.Project != "aimux" || a.Label != got[0].Label {
		t.Fatalf("attachment = %+v", a)
	}
	// Reusable within the TTL (a retry), gone after it.
	if _, err := r.svc.Attach(context.Background(), ref, "wingman"); err != nil {
		t.Fatalf("retry within TTL: %v", err)
	}
	r.advance(RefTTL + time.Second)
	if _, err := r.svc.Attach(context.Background(), ref, "wingman"); codeOf(err) != errcode.AttachmentExpired {
		t.Fatalf("after TTL: %v, want attachment_expired", err)
	}
	if _, err := r.svc.Attach(context.Background(), "made-up", "wingman"); codeOf(err) != errcode.AttachmentExpired {
		t.Fatalf("unknown ref: %v", err)
	}
}

func TestAttach_ReauthorizesWhenUsed(t *testing.T) {
	r := newRig(t)
	p := r.session("aaaa-1", "/w/aimux", nil, chat("q", "a"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	if _, err := r.grants.UnshareProject("aimux"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Attach(context.Background(), got[0].Ref, "wingman"); codeOf(err) != errcode.AttachmentNotShared {
		t.Fatalf("after unshare: %v, want attachment_not_shared", err)
	}
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, _ = r.svc.Catalog(context.Background(), "wingman", "", 10)
	_ = history.UpdateMeta(p, func(m *history.Meta) { m.Hidden = true })
	if _, err := r.svc.Attach(context.Background(), got[0].Ref, "wingman"); codeOf(err) != errcode.AttachmentNotShared {
		t.Fatalf("after hiding: %v, want attachment_not_shared", err)
	}
}

func TestAttach_SessionListFailureFails(t *testing.T) {
	r := newRig(t)
	r.session("aaaa-1", "/w/aimux", nil, chat("q", "a"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	r.svc.Sessions = func(context.Context) ([]history.Session, error) { return nil, errors.New("disk gone") }
	if _, err := r.svc.Attach(context.Background(), got[0].Ref, "wingman"); codeOf(err) != errcode.AttachmentFailed {
		t.Fatalf("err = %v, want attachment_failed", err)
	}
}

func TestAttach_NewServiceKnowsNoOldReference(t *testing.T) {
	r := newRig(t)
	r.session("aaaa-1", "/w/aimux", nil, chat("q", "a"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	restarted := &Service{Grants: r.svc.Grants, Root: r.svc.Root, Tail: r.svc.Tail, Scanner: r.svc.Scanner, Sessions: r.svc.Sessions, Now: r.svc.Now}
	if _, err := restarted.Attach(context.Background(), got[0].Ref, "wingman"); codeOf(err) != errcode.AttachmentExpired {
		t.Fatalf("after restart: %v, want attachment_expired", err)
	}
}

func TestEligible(t *testing.T) {
	root := "/h/.claude/projects"
	ok := history.Session{ID: "a", Provider: "claude", FilePath: root + "/-w-a/a.jsonl", Cwd: "/w/a"}
	if !Eligible(ok, root) {
		t.Fatal("a plain local session is not eligible")
	}
	for name, s := range map[string]history.Session{
		"codex":     {ID: "a", Provider: "codex", FilePath: ok.FilePath},
		"subagent":  {ID: "a", Provider: "claude", FilePath: ok.FilePath, IsSubagent: true},
		"automated": {ID: "a", Provider: "claude", FilePath: ok.FilePath, Automated: true},
		"hidden":    {ID: "a", Provider: "claude", FilePath: ok.FilePath, Hidden: true},
		"archived":  {ID: "a", Provider: "claude", FilePath: "/h/.aimux/archive/-w-a/a.jsonl"},
		"escape":    {ID: "a", Provider: "claude", FilePath: root + "/../x/a.jsonl"},
		"analyzer":  {ID: "a", Provider: "claude", FilePath: ok.FilePath, FirstPrompt: "YOU ARE A SESSION ANALYZER"},
		"no file":   {ID: "a", Provider: "claude"},
	} {
		if Eligible(s, root) {
			t.Errorf("%s is eligible", name)
		}
	}
	if Eligible(ok, "") {
		t.Error("eligible without a root")
	}
}
