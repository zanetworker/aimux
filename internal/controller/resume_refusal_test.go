package controller

import (
	"github.com/zanetworker/aimux/internal/discovery"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger/index"
	"github.com/zanetworker/aimux/internal/profile"
)

// ResumeRefusal is the one answer every resume path asks before building a resume command: none for a plain
// session, a refusal naming the profile for one started clean, and a refusal for an id that is no session's
// or a ledger that cannot be read.
func TestResumeRefusal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	base, _ := profile.Resolve("base", nil)
	const clean, plain = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10", "22222222-3333-4444-8555-666666666666"
	if err := RecordLaunch(dir, HostLaunch{Profile: "base", Digest: base.Digest(), Harness: "claude-code", Session: clean}, now); err != nil {
		t.Fatal(err)
	}
	if err := RecordLaunch(dir, PlainHostLaunch("claude").WithSession(plain), now); err != nil {
		t.Fatal(err)
	}
	p := &SessionProfiles{LedgerDir: dir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}

	if got := ResumeRefusal(p, plain); got != "" {
		t.Errorf("plain session refused: %q", got)
	}
	// Codex names its sessions with lowercase version-7 UUIDs (session_meta's id, also in the rollout file name):
	// resumable too.
	if got := ResumeRefusal(p, "01a26ad9-13b4-7f13-95d4-240e1308484b"); got != "" {
		t.Errorf("Codex session refused: %q", got)
	}
	if got := ResumeRefusal(p, "0aaaaaaa-0000-4000-8000-000000000000"); got != "" {
		t.Errorf("session not in the ledger refused: %q", got)
	}
	if got := ResumeRefusal(p, clean); !strings.Contains(got, `"base"`) || !strings.Contains(got, "aimux spawn --profile base") {
		t.Errorf("clean session: %q, want the profile and aimux spawn --profile base", got)
	}
	for _, id := range []string{"session.backup", "--dangerously-skip-permissions", "-x", "not-a-uuid", "3F0C2B1E-8A57-4D0E-9C1F-6B2A7D5E4C10 "} {
		if got := ResumeRefusal(p, id); !strings.HasPrefix(got, "Cannot resume") {
			t.Errorf("id %q: %q, want Cannot resume", id, got)
		}
	}
	if got := ResumeRefusal(p, ""); got != "" {
		t.Errorf("no id: %q (the caller says there is none)", got)
	}
	if got := ResumeRefusal(nil, clean); got != "" {
		t.Errorf("no profile reader: %q", got)
	}
	broken := filepath.Join(t.TempDir(), "ledger")
	if err := os.MkdirAll(filepath.Join(broken, index.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ResumeRefusal(&SessionProfiles{LedgerDir: broken}, clean); !strings.Contains(got, "cannot read the ledger") {
		t.Errorf("unreadable ledger: %q", got)
	}
}

// CleanProfile decides from the ledger it just read, not from the shared reading a list shows: a reading from
// before the session was recorded must not hide its profile.
func TestCleanProfile_ReadsTheLedgerItself(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	p := &SessionProfiles{LedgerDir: dir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}
	p.Refresh() // an empty reading, as a list's background refresh leaves
	base, _ := profile.Resolve("base", nil)
	const clean = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	if err := RecordLaunch(dir, HostLaunch{Profile: "base", Digest: base.Digest(), Harness: "claude-code", Session: clean}, time.Now()); err != nil {
		t.Fatal(err)
	}
	stale := p.shown
	got, err := p.CleanProfile(clean)
	if err != nil || got != "base" {
		t.Fatalf("CleanProfile = %q, %v", got, err)
	}
	p.mu.Lock()
	same := len(p.shown) == len(stale)
	p.mu.Unlock()
	if !same {
		t.Error("CleanProfile replaced the reading the lists show")
	}
}

// writeFolderSession writes a Claude Code transcript for id, recorded in cwd, last written at.
func writeFolderSession(t *testing.T, projects, cwd, id string, at time.Time) {
	t.Helper()
	dir := filepath.Join(projects, discovery.ProjectDirKey(cwd)) // where Claude Code keeps cwd's sessions
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := at.UTC().Format(time.RFC3339)
	line := `{"type":"user","sessionId":"` + id + `","cwd":"` + cwd + `","timestamp":"` + ts + `","message":{"role":"user","content":"hello"}}` + "\n"
	f := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(f, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f, at, at); err != nil {
		t.Fatal(err)
	}
}

// A resume that names no session (claude --continue) takes the newest session of the folder: it is refused when
// that one was started from a clean profile, allowed when it was not or when the folder has none, and refused when
// the folder's sessions cannot be read, since then which one it would take is not known.
func TestContinueTarget(t *testing.T) {
	ledgerDir := filepath.Join(t.TempDir(), "ledger")
	projects := t.TempDir()
	base, _ := profile.Resolve("base", nil)
	const clean, plain = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10", "22222222-3333-4444-8555-666666666666"
	if err := RecordLaunch(ledgerDir, HostLaunch{Profile: "base", Digest: base.Digest(), Harness: "claude-code", Session: clean}, time.Now()); err != nil {
		t.Fatal(err)
	}
	p := &SessionProfiles{LedgerDir: ledgerDir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}
	now := time.Now()
	writeFolderSession(t, projects, "/work/app", plain, now.Add(-time.Hour))
	writeFolderSession(t, projects, "/work/app", clean, now.Add(-time.Minute)) // the newest

	if id, got := ContinueTarget(p, "/work/app", projects); id != "" || !strings.Contains(got, `"base"`) {
		t.Errorf("newest is clean: %q, %q; want refused naming base", id, got)
	}
	writeFolderSession(t, projects, "/work/app", plain, now) // the plain one is newest now
	// The session checked is the one resumed, by its id: claude --continue would choose again.
	if id, got := ContinueTarget(p, "/work/app", projects); id != plain || got != "" {
		t.Errorf("newest is plain: %q, %q; want %s", id, got, plain)
	}
	if id, got := ContinueTarget(p, "/work/empty", projects); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("no sessions in the folder: %q, %q; want refused (nothing checked to resume)", id, got)
	}
	if id, got := ContinueTarget(p, "", projects); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("no folder: %q, %q; want refused (which session is not known)", id, got)
	}
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if id, got := ContinueTarget(p, "/work/app", notADir); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("unreadable sessions: %q, %q; want refused", id, got)
	}
}

// A launch record the index could not read may be the one that names a clean profile: with any such line in the
// launcher's file, no session is known to be ordinary, so every resume is refused, naming the file.
func TestResumeRefusal_UnreadLaunchRecordsFailClosed(t *testing.T) {
	ledgerDir := filepath.Join(t.TempDir(), "ledger")
	const plain = "22222222-3333-4444-8555-666666666666"
	if err := RecordLaunch(ledgerDir, PlainHostLaunch("claude").WithSession(plain), time.Now()); err != nil {
		t.Fatal(err)
	}
	p := &SessionProfiles{LedgerDir: ledgerDir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}
	if got := ResumeRefusal(p, plain); got != "" {
		t.Fatalf("intact ledger: %q", got)
	}
	f, err := os.OpenFile(filepath.Join(ledgerDir, LaunchWriter+".jsonl"), os.O_APPEND|os.O_WRONLY, 0) // #nosec G304 -- this test's own ledger
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{not json\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if got := ResumeRefusal(p, plain); !strings.Contains(got, "launcher.jsonl") {
		t.Errorf("a launch line the index could not read: %q, want refused naming launcher.jsonl", got)
	}
}

// A session whose clean profile has changed or is gone since is still refused, but its advice does not send the
// owner to start one from that profile, which may no longer exist or may now load the owner's setup.
func TestResumeRefusal_ChangedOrGoneProfileAdvice(t *testing.T) {
	ledgerDir := filepath.Join(t.TempDir(), "ledger")
	const changed, gone = "5a5a5a5a-1111-4222-8333-444444444444", "9d1e2f3a-0b4c-4d5e-8f6a-7b8c9d0e1f2a"
	for id, l := range map[string]HostLaunch{
		changed: {Profile: "base", Digest: "sha256:what-base-was-then"},
		gone:    {Profile: "deleted-since", Digest: "sha256:x"},
	} {
		l.Harness, l.Session = "claude-code", id
		if err := RecordLaunch(ledgerDir, l, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	p := &SessionProfiles{LedgerDir: ledgerDir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}
	for id, name := range map[string]string{changed: "base", gone: "deleted-since"} {
		got := ResumeRefusal(p, id)
		if !strings.HasPrefix(got, "Not resumed") || !strings.Contains(got, `"`+name+`"`) || !strings.Contains(got, "changed or is gone") || strings.Contains(got, "aimux spawn --profile") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The newest transcript of the folder decides, read or not: one with no usable id (a file named .jsonl) or one
// that cannot be read is refused, never passed over for an older session or left to --continue.
func TestContinueTarget_NewestTranscriptMustBeKnown(t *testing.T) {
	p := &SessionProfiles{LedgerDir: filepath.Join(t.TempDir(), "ledger")}
	const plain, other = "22222222-3333-4444-8555-666666666666", "44444444-5555-4666-8777-888888888888"
	now := time.Now()

	projects := t.TempDir()
	writeFolderSession(t, projects, "/work/app", plain, now.Add(-time.Hour))
	folder := filepath.Join(projects, "-work-app")
	nameless := filepath.Join(folder, ".jsonl")
	if err := os.WriteFile(nameless, []byte(`{"type":"user","cwd":"/work/app","message":{"role":"user","content":"x"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, got := ContinueTarget(p, "/work/app", projects); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("newest transcript has no id: %q, %q; want refused", id, got)
	}

	projects = t.TempDir()
	writeFolderSession(t, projects, "/work/app", plain, now.Add(-time.Hour))
	writeFolderSession(t, projects, "/work/app", other, now)
	unreadable := filepath.Join(projects, "-work-app", other+".jsonl")
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })
	if f, err := os.Open(unreadable); err == nil { // #nosec G304 -- this test's file
		_ = f.Close()
		t.Skip("this process reads a file it has no permission for (root)")
	}
	if id, got := ContinueTarget(p, "/work/app", projects); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("newest transcript unreadable: %q, %q; want refused, not the older session", id, got)
	}
}

// Launch lines the index holds no row for are not knowing either: a last line with no newline (the index waits
// for the rest), a line with no session (unmatched), and a ledger folder that is not absolute.
func TestResumeRefusal_UnindexedLaunchRecordsFailClosed(t *testing.T) {
	const plain = "22222222-3333-4444-8555-666666666666"
	setup := func(t *testing.T, extra string) *SessionProfiles {
		ledgerDir := filepath.Join(t.TempDir(), "ledger")
		if err := RecordLaunch(ledgerDir, PlainHostLaunch("claude").WithSession(plain), time.Now()); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(filepath.Join(ledgerDir, LaunchWriter+".jsonl"), os.O_APPEND|os.O_WRONLY, 0) // #nosec G304 -- this test's own ledger
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(extra); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		return &SessionProfiles{LedgerDir: ledgerDir}
	}
	data, err := os.ReadFile(filepath.Join(func() string { // a whole, valid launch line, to cut its newline off
		d := filepath.Join(t.TempDir(), "ledger")
		_ = RecordLaunch(d, HostLaunch{Profile: "base", Digest: "sha256:x", Harness: "claude-code", Session: "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"}, time.Now())
		return d
	}(), LaunchWriter+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSuffix(string(data), "\n")
	if got := ResumeRefusal(setup(t, line), plain); !strings.Contains(got, "line 2 of") || !strings.Contains(got, "launcher.jsonl") {
		t.Errorf("a launch line with no newline: %q, want refused, naming line 2", got)
	}
	noSession := strings.Replace(line, `"session":"3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"`, `"session":""`, 1) + "\n"
	if got := ResumeRefusal(setup(t, noSession), plain); !strings.Contains(got, "launcher.jsonl") {
		t.Errorf("a launch line with no session: %q, want refused", got)
	}
	noKind := strings.Replace(line, `"kind":"session",`, ``, 1) + "\n"
	if noKind == line+"\n" {
		t.Fatalf("the launch line has no kind to remove: %s", line)
	}
	if got := ResumeRefusal(setup(t, noKind), plain); !strings.Contains(got, "launcher.jsonl") {
		t.Errorf("a launch line with no kind: %q, want refused", got)
	}
	otherKind := strings.Replace(line, `"kind":"session"`, `"kind":"later"`, 1) + "\n"
	if got := ResumeRefusal(setup(t, otherKind), plain); !strings.Contains(got, "launcher.jsonl") {
		t.Errorf("a launch line of a kind this build does not know: %q, want refused", got)
	}
	if got := ResumeRefusal(&SessionProfiles{LedgerDir: filepath.Join(".aimux", "ledger")}, plain); !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("a relative ledger folder: %q, want refused", got)
	}
}

// A transcript kept as a link counts by its target's time, as Discover reads it: an old link to a session written
// a moment ago is the newest.
func TestContinueTarget_FollowsLinks(t *testing.T) {
	p := &SessionProfiles{LedgerDir: filepath.Join(t.TempDir(), "ledger")}
	const plain, linked = "22222222-3333-4444-8555-666666666666", "44444444-5555-4666-8777-888888888888"
	projects := t.TempDir()
	now := time.Now()
	writeFolderSession(t, projects, "/work/app", plain, now.Add(-time.Minute))
	elsewhere := t.TempDir()
	writeFolderSession(t, elsewhere, "/work/app", linked, now) // the real file, written last
	link := filepath.Join(projects, "-work-app", linked+".jsonl")
	if err := os.Symlink(filepath.Join(elsewhere, "-work-app", linked+".jsonl"), link); err != nil {
		t.Fatal(err)
	}
	old := unix.NsecToTimeval(now.Add(-time.Hour).UnixNano())
	if err := unix.Lutimes(link, []unix.Timeval{old, old}); err != nil {
		t.Skipf("this system cannot date a link itself: %v", err)
	}
	if id, got := ContinueTarget(p, "/work/app", projects); id != linked || got != "" {
		t.Errorf("an old link to the newest session: %q, %q; want %s", id, got, linked)
	}
}

// Every launch line must be whole and its own: an id that is no session id, a profile without its digest or a
// digest without its profile refuses every resume, naming the line; a later line for the same session never
// erases an earlier one's profile, and one naming another profile is a conflict.
func TestLaunchRecords_StrictLines(t *testing.T) {
	const clean = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	base, _ := profile.Resolve("base", nil)
	write := func(t *testing.T, lines ...HostLaunch) string {
		dir := filepath.Join(t.TempDir(), "ledger")
		for _, l := range lines {
			l.Harness = "claude-code"
			if err := RecordLaunch(dir, l, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	resolve := func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }
	refusal := func(dir, id string) string {
		return ResumeRefusal(&SessionProfiles{LedgerDir: dir, Resolve: resolve}, id)
	}
	const plain = "22222222-3333-4444-8555-666666666666"
	for name, l := range map[string]HostLaunch{
		"an id that is no session id": {Profile: "base", Digest: base.Digest(), Session: clean + " "},
		"a profile without its digest": {Profile: "base", Session: clean},
		"a digest without its profile": {Digest: base.Digest(), Session: clean},
	} {
		dir := write(t, PlainHostLaunch("claude").WithSession(plain), l)
		if got := refusal(dir, plain); !strings.Contains(got, "line 2 of") {
			t.Errorf("%s: %q, want every resume refused, naming line 2", name, got)
		}
	}
	// A later plain line for the session keeps the earlier profile.
	dir := write(t, HostLaunch{Profile: "base", Digest: base.Digest(), Session: clean}, HostLaunch{Session: clean})
	if got := refusal(dir, clean); !strings.Contains(got, `"base"`) {
		t.Errorf("a later plain line: %q, want still refused for base", got)
	}
	// The same launch written twice is no conflict.
	dir = write(t, HostLaunch{Profile: "base", Digest: base.Digest(), Session: clean}, HostLaunch{Profile: "base", Digest: base.Digest(), Session: clean})
	if got := refusal(dir, clean); !strings.Contains(got, `"base"`) {
		t.Errorf("the same launch twice: %q, want refused for base, not as a conflict", got)
	}
	// The same profile name with another digest is another profile.
	dir = write(t, HostLaunch{Profile: "base", Digest: base.Digest(), Session: clean}, HostLaunch{Profile: "base", Digest: "sha256:other", Session: clean})
	if got := refusal(dir, clean); !strings.Contains(got, "line 2 of") {
		t.Errorf("base under two digests: %q, want refused as a conflict on line 2", got)
	}
	coding, _ := profile.Resolve("coding", nil)
	dir = write(t, HostLaunch{Profile: "base", Digest: base.Digest(), Session: clean}, HostLaunch{Profile: "coding", Digest: coding.Digest(), Session: clean})
	if got := refusal(dir, clean); !strings.Contains(got, "line 2 of") {
		t.Errorf("two profiles for one session: %q, want refused as a conflict on line 2", got)
	}
}

// The folder is found as Claude Code names it (every character but a letter or digit is a -), and the newest
// transcript must say inside it that it is the session its name says: a transcript renamed to another id, or one
// that names no session, is refused.
func TestContinueTarget_FolderKeyAndTranscriptIdentity(t *testing.T) {
	ledgerDir := filepath.Join(t.TempDir(), "ledger")
	base, _ := profile.Resolve("base", nil)
	const clean, plain = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10", "22222222-3333-4444-8555-666666666666"
	if err := RecordLaunch(ledgerDir, HostLaunch{Profile: "base", Digest: base.Digest(), Harness: "claude-code", Session: clean}, time.Now()); err != nil {
		t.Fatal(err)
	}
	p := &SessionProfiles{LedgerDir: ledgerDir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}

	projects := t.TempDir()
	writeFolderSession(t, projects, "/work/my_app", plain, time.Now())
	if id, got := ContinueTarget(p, "/work/my_app", projects); id != plain || got != "" {
		t.Errorf("a folder with _ in its name: %q, %q; want %s", id, got, plain)
	}

	// The clean session's transcript renamed to a plain id.
	projects = t.TempDir()
	writeFolderSession(t, projects, "/work/app", clean, time.Now())
	folder := filepath.Join(projects, discovery.ProjectDirKey("/work/app"))
	if err := os.Rename(filepath.Join(folder, clean+".jsonl"), filepath.Join(folder, plain+".jsonl")); err != nil {
		t.Fatal(err)
	}
	if id, got := ContinueTarget(p, "/work/app", projects); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("a clean transcript renamed to a plain id: %q, %q; want refused", id, got)
	}

	// A transcript that names no session.
	if err := os.WriteFile(filepath.Join(folder, plain+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, got := ContinueTarget(p, "/work/app", projects); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("a transcript naming no session: %q, %q; want refused", id, got)
	}
}

// A launch line missing from the launcher's file (its numbers jump) may be the clean launch: every resume is
// refused.
func TestLaunchRecords_GapInNumbering(t *testing.T) {
	ledgerDir := filepath.Join(t.TempDir(), "ledger")
	const a, b, c = "22222222-3333-4444-8555-666666666666", "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10", "44444444-5555-4666-8777-888888888888"
	for _, id := range []string{a, b, c} {
		if err := RecordLaunch(ledgerDir, PlainHostLaunch("claude").WithSession(id), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	p := &SessionProfiles{LedgerDir: ledgerDir}
	if got := ResumeRefusal(p, a); got != "" {
		t.Fatalf("whole file: %q", got)
	}
	file := filepath.Join(ledgerDir, LaunchWriter+".jsonl")
	data, err := os.ReadFile(file) // #nosec G304 -- this test's own ledger
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	if err := os.WriteFile(file, []byte(lines[0]+lines[2]), 0o600); err != nil { // #nosec G703 -- this test's own ledger; line 2 lost
		t.Fatal(err)
	}
	if got := ResumeRefusal(p, a); !strings.Contains(got, "line 2 of") || !strings.Contains(got, "launcher.jsonl") {
		t.Errorf("a lost line: %q, want every resume refused, naming line 2", got)
	}
}

// An empty launcher file records no launch and refuses nothing.
func TestLaunchRecords_EmptyFile(t *testing.T) {
	ledgerDir := filepath.Join(t.TempDir(), "ledger")
	if err := os.MkdirAll(ledgerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ledgerDir, LaunchWriter+".jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResumeRefusal(&SessionProfiles{LedgerDir: ledgerDir}, "22222222-3333-4444-8555-666666666666"); got != "" {
		t.Errorf("empty launcher file: %q", got)
	}
}

// Wingman's page sessions hold untrusted web content and run with none of the owner's setup: a resume that names
// no session never takes one, wherever its folder is looked up from. Without a projects folder given, Claude
// Code's under the home folder is read; and the transcript must say it was recorded in the folder asked about,
// since two folders can share one key (/work/my_app and /work/my-app).
func TestContinueTarget_WingmanHomeAndRecordedFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := &SessionProfiles{LedgerDir: filepath.Join(home, ".aimux", "ledger")}
	const plain = "22222222-3333-4444-8555-666666666666"
	projects := filepath.Join(home, ".claude", "projects")
	page := filepath.Join(home, ".aimux", "wingman", "sessions", "s1")
	writeFolderSession(t, projects, page, plain, time.Now())
	if id, got := ContinueTarget(p, page, ""); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("a Wingman page session: %q, %q; want refused", id, got)
	}

	writeFolderSession(t, projects, "/work/my-app", plain, time.Now())
	if id, got := ContinueTarget(p, "/work/my-app", ""); id != plain || got != "" { // projectsDir "" reads ~/.claude/projects
		t.Errorf("under the home folder: %q, %q; want %s", id, got, plain)
	}
	if id, got := ContinueTarget(p, "/work/my_app", ""); id != "" || !strings.HasPrefix(got, "Not resumed") {
		t.Errorf("another folder with the same key: %q, %q; want refused", id, got)
	}
}
