package controller

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/profile"
)

// A launch from a profile gives the session an id of aimux's choosing, so that what started it can be written
// down before the harness has made a single call.
func TestHostLaunch_WithSession(t *testing.T) {
	base, err := HostProfileLaunch(hostProfile(func(m *profile.Manifest) { m.Name, m.Settings.InheritUser = "base", false }), "", "")
	if err != nil {
		t.Fatal(err)
	}
	const id = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	got := base.WithSession(id)
	if got.Session != id || !slices.Equal(got.Args, []string{"--setting-sources", "", "--strict-mcp-config", "--session-id", id}) {
		t.Fatalf("%+v", got)
	}
	if len(base.Args) != 3 || base.Session != "" {
		t.Errorf("the launch it was made from changed: %+v", base)
	}
	// A harness that takes no session id at start is left without one: nothing is recorded for it.
	codex, _ := HostProfileLaunch(hostProfile(func(m *profile.Manifest) { m.Harness = "codex" }), "", "")
	if got := codex.WithSession(id); got.Session != "" || len(got.Args) != 0 {
		t.Errorf("codex: %+v", got)
	}
	// Not an id: refused, never passed to a command line.
	if got := base.WithSession("x; rm -rf"); got.Session != "" || len(got.Args) != 3 {
		t.Errorf("a bad id was used: %+v", got)
	}
}

// What the launcher writes is read back by the same readers as everything else: the session's profile is in
// the timeline, and what the model proxy says of the session later does not erase it.
func TestRecordLaunch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	const id = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	now := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	launch := HostLaunch{Profile: "base", Digest: "sha256:00a31f87", Provider: "claude", Harness: "claude-code", Session: id}
	if err := RecordLaunch(dir, launch, now); err != nil {
		t.Fatal(err)
	}
	// A second launch right after, as two terminals would: both are written.
	other := launch
	other.Session, other.Profile = "9d1e2f3a-0b4c-4d5e-8f6a-7b8c9d0e1f2a", "coding"
	if err := RecordLaunch(dir, other, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	// The proxy's own line for the session, later, with no profile.
	w, err := ledger.OpenWriter(dir, "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	w.Write(ledger.Line{Kind: ledger.KindSession, Session: id, Harness: "claude-code", HarnessVersion: "2.1.340", Place: ledger.PlaceHost, At: now.Add(time.Minute), Learned: ledger.LearnedSeen})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	report, err := Timeline(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	s := report.Session
	if s.Profile != "base" || s.ProfileDigest != "sha256:00a31f87" || s.Place != ledger.PlaceHost || s.HarnessVersion != "2.1.340" {
		t.Errorf("session %+v", s)
	}
	if second, err := Timeline(dir, other.Session); err != nil || second.Session.Profile != "coding" {
		t.Errorf("the second launch: %+v %v", second.Session, err)
	}

	// Nothing to record: no session id (a harness that takes none).
	if err := RecordLaunch(dir, HostLaunch{Profile: "base", Harness: "codex"}, now); err != nil {
		t.Errorf("a launch with no session id: %v", err)
	}
	// A launch from no profile is recorded too: aimux started it.
	plain := PlainHostLaunch("claude").WithSession("11111111-2222-4333-8444-555555555555")
	if plain.Harness != "claude-code" || !plain.OwnerDefaults || len(plain.Args) != 2 {
		t.Fatalf("plain launch %+v", plain)
	}
	if err := RecordLaunch(dir, plain, now); err != nil {
		t.Fatal(err)
	}
	if got, err := Timeline(dir, plain.Session); err != nil || got.Session.Launcher != LaunchedBySpawn || got.Session.Profile != "" || got.Session.Harness != "claude-code" {
		t.Errorf("a plain launch: %+v %v", got.Session, err)
	}
	if PlainHostLaunch("something-else").WithSession("11111111-2222-4333-8444-555555555556").Session != "" {
		t.Error("a provider with no host was given a session id")
	}
	lines, _, err := ledger.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range lines {
		if l.Writer == LaunchWriter {
			n++
			if l.Kind != ledger.KindSession || l.Learned != ledger.LearnedSeen || l.Launcher != LaunchedBySpawn || l.Harness != "claude-code" {
				t.Errorf("line %+v", l)
			}
		}
	}
	if n != 3 {
		t.Errorf("%d lines by the launcher, want 3", n)
	}
}

// A ledger folder that cannot be made is said at once, not after waiting for a writer that will never free.
func TestRecordLaunch_APermanentErrorIsNotWaitedFor(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	launch := HostLaunch{Profile: "base", Harness: "claude-code", Session: "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"}
	start := time.Now()
	if err := RecordLaunch(filepath.Join(blocked, "ledger"), launch, start); err == nil {
		t.Fatal("no error for a ledger folder under a file")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("waited %s for an error that cannot clear", took)
	}
}

// A writer another launch holds is waited for, and the line is written once it frees.
func TestRecordLaunch_WaitsForAnotherLaunch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	held, err := ledger.OpenWriter(dir, LaunchWriter)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = held.Close()
	}()
	launch := HostLaunch{Profile: "base", Harness: "claude-code", Session: "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"}
	if err := RecordLaunch(dir, launch, time.Now()); err != nil {
		t.Fatal(err)
	}
	if lines, _, _ := ledger.ReadDir(dir); len(lines) != 1 || lines[0].Profile != "base" {
		t.Errorf("lines %+v", lines)
	}
}

// One plan for a local launch, whoever asks: from a profile or from none, refused for the same reasons, and
// recorded with what of aimux started it.
func TestPlanHostSpawn(t *testing.T) {
	resolve := func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }
	const id = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	newID := func() string { return id }
	plain, err := PlanHostSpawn("", "claude", "opus", LaunchedByTUI, resolve, newID)
	if err != nil || plain.Profile != "" || plain.Provider != "claude" || plain.Model != "opus" || plain.Session != id || plain.Launcher != LaunchedByTUI || !plain.OwnerDefaults {
		t.Fatalf("plain: %+v %v", plain, err)
	}
	base, err := PlanHostSpawn("base", "", "", LaunchedByDashboard, resolve, newID)
	if err != nil || base.Profile != "base" || base.Provider != "claude" || base.Session != id || base.OwnerDefaults || len(base.NotEnforced) != 1 {
		t.Fatalf("base: %+v %v", base, err)
	}
	for name, args := range map[string][2]string{"a sandbox profile": {"research", ""}, "a profile that is not there": {"nope", ""}, "a clean profile under codex": {"base", "codex"}} {
		if got, err := PlanHostSpawn(args[0], args[1], "", LaunchedByTUI, resolve, newID); err == nil || got.Provider != "" {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	dir := filepath.Join(t.TempDir(), "ledger")
	if err := RecordLaunch(dir, base, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, err := Timeline(dir, id); err != nil || got.Session.Launcher != LaunchedByDashboard || got.Session.Profile != "base" {
		t.Errorf("recorded: %+v %v", got.Session, err)
	}
}

// A launch from a profile that leaves out the owner's setup is recorded before it starts, and not started when
// that fails: without the line a later resume could not tell it from an ordinary session and would load the
// owner's setup. Any other launch is left to the caller to record after it starts, as before.
func TestRecordBeforeStart(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(blocked, "ledger")
	base, _ := profile.Resolve("base", nil)
	coding, _ := profile.Resolve("coding", nil)
	cleanLaunch, err := HostProfileLaunch(base, "claude", "")
	if err != nil {
		t.Fatal(err)
	}
	cleanLaunch = cleanLaunch.WithSession("3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10")
	ownerLaunch, err := HostProfileLaunch(coding, "claude", "")
	if err != nil {
		t.Fatal(err)
	}
	ownerLaunch = ownerLaunch.WithSession("22222222-3333-4444-8555-666666666666")

	// A clean launch with a ledger that cannot be written: not started, and why.
	recorded, err := RecordBeforeStart(broken, cleanLaunch, time.Now())
	if err == nil || recorded {
		t.Fatalf("clean launch, broken ledger: recorded %v, err %v", recorded, err)
	}
	for _, want := range []string{"base", "not started", "again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	// One that loads the owner's setup is not the caller's to stop: nothing written yet, no error.
	if recorded, err := RecordBeforeStart(broken, ownerLaunch, time.Now()); err != nil || recorded {
		t.Errorf("owner launch: recorded %v, err %v", recorded, err)
	}
	if recorded, err := RecordBeforeStart(broken, PlainHostLaunch("claude").WithSession("44444444-5555-4666-8777-888888888888"), time.Now()); err != nil || recorded {
		t.Errorf("plain launch: recorded %v, err %v", recorded, err)
	}
	// No home known: the ledger folder would be relative to wherever aimux runs, where no resume would read it.
	if recorded, err := RecordBeforeStart(filepath.Join("", ".aimux", "ledger"), cleanLaunch, time.Now()); err == nil || recorded {
		t.Errorf("clean launch, relative ledger: recorded %v, err %v", recorded, err)
	}
	if recorded, err := RecordBeforeStart(filepath.Join("", ".aimux", "ledger"), ownerLaunch, time.Now()); err != nil || recorded {
		t.Errorf("owner launch, relative ledger: recorded %v, err %v", recorded, err)
	}
	// A clean launch with a ledger that works: written now, so the caller does not write it again.
	dir := filepath.Join(t.TempDir(), "ledger")
	if recorded, err := RecordBeforeStart(dir, cleanLaunch, time.Now()); err != nil || !recorded {
		t.Fatalf("clean launch: recorded %v, err %v", recorded, err)
	}
	p := &SessionProfiles{LedgerDir: dir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}
	if got, _ := p.CleanProfile(cleanLaunch.Session); got != "base" {
		t.Errorf("after the record, CleanProfile = %q", got)
	}
}
