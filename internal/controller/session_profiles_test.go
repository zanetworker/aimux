package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/ledger/index"
	"github.com/zanetworker/aimux/internal/profile"
)

// What a profile means, in the words an owner reads beside a session: where it runs, what it reaches, what it
// loads of theirs, and which of that nothing holds on the host.
func TestDescribeProfile(t *testing.T) {
	base, _ := profile.Resolve("base", nil)
	got := DescribeProfile(base)
	want := []string{
		"runs on this machine",
		"starts clean: none of your settings, skills, hooks or MCP servers",
		"network: the model only (not enforced on this machine)",
		"no agent pinned: the one you start it with, if it can do what the profile asks",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("base:\n%s", strings.Join(got, "\n"))
	}
	coding, _ := profile.Resolve("coding", nil)
	if got := strings.Join(DescribeProfile(coding), "|"); got != "runs on this machine|your settings, skills, hooks and MCP servers|network: everything|no agent pinned: the one you start it with, if it can do what the profile asks" {
		t.Errorf("coding: %s", got)
	}
	work, _ := profile.Resolve("work-readonly", nil)
	got = DescribeProfile(work)
	joined := strings.Join(got, "|")
	if !strings.Contains(joined, "runs in a sandbox") || !strings.Contains(joined, "network: the model and the tool gateway") ||
		!strings.Contains(joined, "tools: ") || !strings.Contains(joined, "jira:readonly") || !strings.Contains(joined, "Claude Code only") || strings.Contains(joined, "not enforced") {
		t.Errorf("work-readonly: %s", joined)
	}
	// A pipeline's own network line binds none of its stages; a side-panel session never loads the owner's settings.
	pipeline, _ := profile.Resolve("research-with-work", nil)
	if got := strings.Join(DescribeProfile(pipeline), "|"); !strings.Contains(got, "network: each stage reaches what its own profile allows") {
		t.Errorf("pipeline: %s", got)
	}
	if got := strings.Join(DescribeProfile(profile.Manifest{Runs: "acp", Settings: profile.SettingsSpec{InheritUser: true}, Network: profile.NetworkSpec{Default: "deny"}}), "|"); !strings.Contains(got, "starts clean") {
		t.Errorf("acp with inherit_user: %s", got)
	}
	if ProfileNote(base) != "host · clean · network: the model only (not enforced)" {
		t.Errorf("note %q", ProfileNote(base))
	}
}

// Sessions started from a profile carry it in the agent list: its name and a line saying what it means. A session with no profile is left alone, and so is everything when there is no ledger.
func TestSessionProfiles_Apply(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	const started, gone = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10", "9d1e2f3a-0b4c-4d5e-8f6a-7b8c9d0e1f2a"
	base, _ := profile.Resolve("base", nil)
	const changed = "5a5a5a5a-1111-4222-8333-444444444444"
	for id, l := range map[string]HostLaunch{
		started: {Profile: "base", Digest: base.Digest()},
		gone:    {Profile: "deleted-since", Digest: "sha256:x"},
		changed: {Profile: "coding", Digest: "sha256:what-coding-was-then"},
	} {
		l.Harness, l.Session = "claude-code", id
		if err := RecordLaunch(dir, l, now); err != nil {
			t.Fatal(err)
		}
	}
	agents := []agent.Agent{
		{SessionID: started, Badges: []agent.BadgeValue{{Label: "ci", Value: "ok"}}},
		{SessionID: "0aaaaaaa-0000-4000-8000-000000000000"},
		{SessionID: gone},
		{},
		{SessionID: changed},
	}
	p := &SessionProfiles{LedgerDir: dir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}
	// Before anything was read a list is shown as it is, and a reading starts on the side.
	p.Apply(agents)
	if agents[0].Profile != "" {
		t.Errorf("a profile before the first reading: %+v", agents[0])
	}
	p.Refresh()
	p.Apply(agents)
	// A profile that is no longer what the session started from is named, and not described as it is today.
	if agents[4].Profile != "coding" || agents[4].ProfileNote != ProfileChangedNote {
		t.Errorf("a profile changed since: %+v", agents[4])
	}
	a := agents[0]
	if a.Profile != "base" || a.ProfileNote != "host · clean · network: the model only (not enforced)" || len(a.Badges) != 1 {
		t.Errorf("started from base: %+v", a)
	}
	if agents[1].Profile != "" || agents[3].Profile != "" {
		t.Errorf("sessions with no profile: %+v %+v", agents[1], agents[3])
	}
	if a.Launcher != LaunchedBySpawn {
		t.Errorf("launcher %q", a.Launcher)
	}
	// A profile that no longer resolves is still named; there is nothing to say of what it means.
	if agents[2].Profile != "deleted-since" || agents[2].ProfileNote != "" {
		t.Errorf("a profile deleted since: %+v", agents[2])
	}
	// The owner's default mode reaches a session with no profile and not one started clean, changed or deleted.
	fresh := &SessionProfiles{LedgerDir: dir, Resolve: p.Resolve}
	for id, want := range map[string]string{started: "", gone: "", changed: "", "0aaaaaaa-0000-4000-8000-000000000000": "bypass", "": "bypass"} {
		if got := fresh.DefaultMode(id, "bypass"); got != want {
			t.Errorf("default mode of %q: %q, want %q", id, got, want)
		}
	}
	// A session aimux started from no profile is marked as started by aimux, and takes the owner's default.
	plain := PlainHostLaunch("claude").WithSession("22222222-3333-4444-8555-666666666666")
	if err := RecordLaunch(dir, plain, now); err != nil {
		t.Fatal(err)
	}
	spawned := []agent.Agent{{SessionID: plain.Session}}
	fresh.Refresh()
	fresh.Apply(spawned)
	if spawned[0].Launcher != LaunchedBySpawn || spawned[0].Profile != "" || fresh.DefaultMode(plain.Session, "bypass") != "bypass" {
		t.Errorf("a plain spawn: %+v, default mode %q", spawned[0], fresh.DefaultMode(plain.Session, "bypass"))
	}
	// A session recorded after the last reading is still found: the ledger is read at the question.
	const later = "77777777-2222-4333-8444-555555555555"
	if err := RecordLaunch(dir, HostLaunch{Profile: "base", Digest: base.Digest(), Harness: "claude-code", Session: later}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := fresh.DefaultMode(later, "bypass"); got != "" {
		t.Errorf("a clean session recorded since the last reading: %q", got)
	}
	// A ledger that cannot be read is not a session with no profile.
	broken := filepath.Join(t.TempDir(), "ledger")
	if err := os.MkdirAll(filepath.Join(broken, index.Name), 0o700); err != nil { // a folder where the index file goes
		t.Fatal(err)
	}
	if got := (&SessionProfiles{LedgerDir: broken}).DefaultMode(started, "bypass"); got != "" {
		t.Errorf("with a ledger that cannot be read: %q", got)
	}
	if got := (*SessionProfiles)(nil).DefaultMode(started, "bypass"); got != "bypass" {
		t.Errorf("with no reader: %q", got)
	}
	// No reader at all: nothing changes.
	(*SessionProfiles)(nil).Apply(agents)
	// No ledger: nothing changes and nothing is created.
	none := []agent.Agent{{SessionID: started}}
	(&SessionProfiles{LedgerDir: filepath.Join(t.TempDir(), "absent")}).Apply(none)
	if none[0].Profile != "" {
		t.Errorf("with no ledger: %+v", none[0])
	}
}

// CleanProfile names the profile a session was started from when that profile does not load the owner's
// setup (or changed or is gone since): resuming it with the owner's setup would undo what it held back.
func TestSessionProfiles_CleanProfile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	base, _ := profile.Resolve("base", nil)
	const clean, changed, gone = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10", "5a5a5a5a-1111-4222-8333-444444444444", "9d1e2f3a-0b4c-4d5e-8f6a-7b8c9d0e1f2a"
	for id, l := range map[string]HostLaunch{
		clean:   {Profile: "base", Digest: base.Digest()},
		changed: {Profile: "coding", Digest: "sha256:what-coding-was-then"},
		gone:    {Profile: "deleted-since", Digest: "sha256:x"},
	} {
		l.Harness, l.Session = "claude-code", id
		if err := RecordLaunch(dir, l, now); err != nil {
			t.Fatal(err)
		}
	}
	plain := PlainHostLaunch("claude").WithSession("22222222-3333-4444-8555-666666666666")
	if err := RecordLaunch(dir, plain, now); err != nil {
		t.Fatal(err)
	}
	coding, _ := profile.Resolve("coding", nil) // loads the owner's setup
	const owners = "44444444-5555-4666-8777-888888888888"
	if err := RecordLaunch(dir, HostLaunch{Profile: "coding", Digest: coding.Digest(), Harness: "claude-code", Session: owners}, now); err != nil {
		t.Fatal(err)
	}
	p := &SessionProfiles{LedgerDir: dir, Resolve: func(name string) (profile.Manifest, error) { return profile.Resolve(name, nil) }}
	for id, want := range map[string]string{owners: "", clean: "base", changed: "coding", gone: "deleted-since", plain.Session: "", "0aaaaaaa-0000-4000-8000-000000000000": "", "": ""} {
		got, err := p.CleanProfile(id)
		if err != nil || got != want {
			t.Errorf("CleanProfile(%q) = %q, %v; want %q", id, got, err, want)
		}
	}
	// No ledger: nothing was started from a profile.
	if got, err := (&SessionProfiles{LedgerDir: filepath.Join(t.TempDir(), "none")}).CleanProfile(clean); got != "" || err != nil {
		t.Errorf("no ledger: %q, %v", got, err)
	}
	// A ledger that cannot be read is not knowing, and says so.
	broken := filepath.Join(t.TempDir(), "ledger")
	if err := os.MkdirAll(filepath.Join(broken, index.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (&SessionProfiles{LedgerDir: broken}).CleanProfile(clean); err == nil {
		t.Error("an unreadable ledger gave no error")
	}
	if got, err := (*SessionProfiles)(nil).CleanProfile(clean); got != "" || err != nil {
		t.Errorf("no reader: %q, %v", got, err)
	}
}
