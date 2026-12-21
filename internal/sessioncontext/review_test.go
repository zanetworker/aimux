package sessioncontext

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/history"
)

// A shares file that parses but breaks ShareProject's or ShareSession's
// rules (an empty path would match every folder) is refused, not used.
func TestGrants_LoadValidatesEntries(t *testing.T) {
	for name, body := range map[string]string{
		"empty path":     `{"projects":[{"alias":"all","path":""}]}`,
		"root path":      `{"projects":[{"alias":"all","path":"/"}]}`,
		"relative path":  `{"projects":[{"alias":"a","path":"w/a"}]}`,
		"bad alias":      `{"projects":[{"alias":"a/b","path":"/w/a"}]}`,
		"bad session id": `{"sessions":["../x"]}`,
	} {
		s := newGrantStore(t)
		if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Load(); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}

// Only a recorded cwd authorizes a project grant: Session.Project is
// rebuilt from Claude's folder name and can name another folder.
func TestGrants_MatchNeedsTheRecordedCwd(t *testing.T) {
	g := Grants{Projects: []ProjectGrant{{Alias: "team", Path: "/work/team"}}, Sessions: []string{"one"}}
	if _, ok := g.Match(history.Session{ID: "x", Project: "/work/team/private"}); ok {
		t.Fatal("a reconstructed project path authorized a project grant")
	}
	if alias, ok := g.Match(history.Session{ID: "one", Project: "/work/team/private"}); !ok || alias != "session" {
		t.Fatalf("single share without cwd = %q %v, want session", alias, ok)
	}
	if _, err := ResolveProject("private", "", []history.Session{{ID: "x", Project: "/work/team/private"}}); err == nil {
		t.Fatal("a project resolved from a reconstructed path")
	}
}

// Concurrent shares from separate stores (separate CLI processes) all
// land: the update holds a lock on the file, not only a mutex.
func TestGrants_UpdatesSerializeAcrossStores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shares.json")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := (&GrantStore{Path: path}).ShareSession(fmt.Sprintf("s-%d", i)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	g, err := (&GrantStore{Path: path}).Load()
	if err != nil || len(g.Sessions) != 20 {
		t.Fatalf("%d sessions kept (%v), want 20", len(g.Sessions), err)
	}
}

// A transcript that is a link out of the store (to an archived or
// excluded transcript) is never listed or read.
func TestCatalog_SymlinkedTranscriptRefused(t *testing.T) {
	r := newRig(t)
	outside := filepath.Join(t.TempDir(), "archive", "x.jsonl")
	tr := newTranscript(t)
	tr.extra = map[string]any{"cwd": "/w/aimux", "sessionId": "link-1"}
	tr.user("q").reply("ARCHIVED-MARKER", "")
	if err := os.MkdirAll(filepath.Dir(outside), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte(strings.Join(tr.lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.projects, "-w-aimux")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link-1.jsonl")); err != nil {
		t.Fatal(err)
	}
	r.session("real-1", "/w/aimux", nil, chat("q", "a"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, err := r.svc.Catalog(context.Background(), "wingman", "", 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("catalog = %+v %v, want only the real transcript", got, err)
	}
}

// A session whose metadata sidecar exists but cannot be read (it may say
// hidden) is left out, also when a reference to it is used later.
func TestCatalog_UnreadableMetadataFailsClosed(t *testing.T) {
	r := newRig(t)
	p := r.session("aaaa-1", "/w/aimux", nil, chat("q", "a"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	if len(got) != 1 {
		t.Fatalf("catalog = %+v", got)
	}
	if err := os.WriteFile(history.MetaPath(p), []byte(`{"hidden": tru`), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, _ := r.svc.Catalog(context.Background(), "wingman", "", 10); len(again) != 0 {
		t.Fatalf("a session with unreadable metadata is listed: %+v", again)
	}
	if _, err := r.svc.Attach(context.Background(), got[0].Ref, "wingman"); codeOf(err) != errcode.AttachmentNotShared {
		t.Fatalf("attach = %v, want attachment_not_shared", err)
	}
}

// Every exposed field is scanned whole: a title holding a URL password
// past the label's cut, and a folder name holding a token.
func TestCatalog_ScansFullMetadata(t *testing.T) {
	r := newRig(t)
	p := r.session("aaaa-1", "/w/aimux", nil, chat("q", "a"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	long := strings.Repeat("x", 70) + " postgres://admin:hunter2pass@db.internal/x" // gitleaks:allow (synthetic fixture)
	_ = history.UpdateMeta(p, func(m *history.Meta) { m.Title = long; m.TitleBy = "owner" })
	got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10)
	if len(got) != 1 || got[0].Label != "Untitled session" {
		t.Fatalf("catalog = %+v, want the neutral label", got)
	}
	dir := "/w/" + fakeGitHubToken
	r.session("bbbb-1", dir, nil, chat("q", "a"))
	_ = r.grants.ShareSession("bbbb-1")
	got, _ = r.svc.Catalog(context.Background(), "wingman", "", 10)
	for _, e := range got {
		if strings.Contains(e.Project, "ghp_") || strings.Contains(e.Label, "ghp_") {
			t.Fatalf("entry exposes a token: %+v", e)
		}
	}
}

// Messages Claude Code puts in the user's turn are never attached as the
// owner's words.
func TestExtract_LeavesOutMachineUserMessages(t *testing.T) {
	tr := newTranscript(t)
	tr.user("real question").reply("real answer", "")
	for _, m := range []string{"Stop hook feedback: HOOK-MARKER", "[SYSTEM NOTIFICATION - NOT USER INPUT] NOTE-MARKER", "Another Claude session sent a message: PEER-MARKER"} {
		tr.user(m).reply("ack", "")
	}
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, err := extractOf(t, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"HOOK-MARKER", "NOTE-MARKER", "PEER-MARKER"} {
		if strings.Contains(got, bad) {
			t.Errorf("context holds %s:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "real question") {
		t.Fatalf("context:\n%s", got)
	}
}

// The byte cap keeps the newest exchange: older ones give way first.
func TestExtract_ByteCapKeepsTheNewest(t *testing.T) {
	tr := newTranscript(t)
	tr.user("old").reply(strings.Repeat("古", 3000), "")
	tr.user("older-ish").reply(strings.Repeat("古", 3000), "")
	tr.user("NEWEST-QUESTION").reply("NEWEST-ANSWER", "")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, _ := extractOf(t, s)
	if len(got) > maxBytes || !strings.Contains(got, "NEWEST-QUESTION") || !strings.Contains(got, "NEWEST-ANSWER") {
		t.Fatalf("%d bytes, newest kept %v", len(got), strings.Contains(got, "NEWEST-ANSWER"))
	}
}

// A blocked attachment's message names the kind of credential (never the
// value), so clients can tell it from a scanner failure.
func TestExtract_BlockedMessageNamesTheKind(t *testing.T) {
	tr := newTranscript(t)
	tr.user("q").reply("use "+fakeGitHubToken, "")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	_, err := extractOf(t, s)
	e, ok := errcode.Of(err)
	if !ok || !strings.Contains(e.Message, "API key or access token") || strings.Contains(e.Message, fakeGitHubToken) {
		t.Fatalf("message = %v", err)
	}
	_, err = Extract(claudeTail, s, failingScanner{})
	if e, _ := errcode.Of(err); e == nil || !strings.Contains(e.Message, "scan failed") {
		t.Fatalf("scanner failure message = %v", err)
	}
}

// Authorization values in the environment are registered whole, so the
// credential alone (or Basic's decoded password) is found.
func TestScan_AuthorizationEnvValues(t *testing.T) {
	basicCred := base64.StdEncoding.EncodeToString([]byte("svcuser:SYNTHpassword77"))
	sc := NewScanner([]string{
		"SERVICE_AUTHORIZATION=Basic " + basicCred,
		"OTHER_AUTH=Bearer opaqueSYNTHETICtoken",
	})
	for _, text := range []string{"cred " + basicCred, "pw SYNTHpassword77", "tok opaqueSYNTHETICtoken"} {
		if reason, err := sc.Scan(text); err != nil || reason == "" {
			t.Errorf("Scan(%q) = %q %v, want blocked", text, reason, err)
		}
	}
}

// A bearer value is found whatever its characters' order: letters then
// digits, or letters only.
func TestScan_BearerAnyOrdering(t *testing.T) {
	sc := NewScanner(nil)
	for _, text := range []string{
		"Authorization: Bearer abcdefghijklmnop12345678",
		"Authorization: Bearer AbCdEfGhIjKlMnOpQrStUv",
		"Bearer eyJhbGciOiJIUzI1NiJ9.e30.ZRrHA1JJJW8opsbCGfG_HACGpVUMN_a9IV7pAx_Zmeo",
	} {
		if reason, _ := sc.Scan(text); reason == "" {
			t.Errorf("Scan(%q) passed", text)
		}
	}
	for _, text := range []string{"use a bearer token", "Bearer authentication is configured", "the bearer of bad news", "Bearer internationalization"} {
		if reason, _ := sc.Scan(text); reason != "" {
			t.Errorf("Scan(%q) = %q, want clean prose", text, reason)
		}
	}
}
