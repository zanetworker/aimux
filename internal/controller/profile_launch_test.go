package controller

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/profile"
)

func hostProfile(over func(*profile.Manifest)) profile.Manifest {
	m := profile.Manifest{Name: "coding", Harness: "claude-code", Runs: "host",
		Network: profile.NetworkSpec{Default: "allow"}, Settings: profile.SettingsSpec{InheritUser: true}}
	if over != nil {
		over(&m)
	}
	return m
}

// A profile that runs on the host becomes a provider, a model and the harness's own flags. Nothing else holds
// a session on the owner's machine, so what the profile asks for beyond that is said, never silently dropped.
func TestHostProfileLaunch(t *testing.T) {
	got, err := HostProfileLaunch(hostProfile(nil), "", "")
	if err != nil || got.Provider != "claude" || got.Profile != "coding" || got.Digest == "" || len(got.Args) != 0 || len(got.NotEnforced) != 0 || got.Model != "" {
		t.Fatalf("%+v %v", got, err)
	}

	// A clean slate is a flag the harness honours; a pinned model is passed on.
	clean, err := HostProfileLaunch(hostProfile(func(m *profile.Manifest) {
		m.Name, m.Settings.InheritUser, m.Model.Name = "base", false, "claude-opus-5-5"
	}), "claude", "")
	if err != nil || !slices.Equal(clean.Args, []string{"--setting-sources", "", "--strict-mcp-config"}) || clean.Model != "claude-opus-5-5" {
		t.Fatalf("%+v %v", clean, err)
	}

	// Limits only a sandbox can hold are named, each once, in words an owner can act on.
	limited, err := HostProfileLaunch(hostProfile(func(m *profile.Manifest) {
		m.Network = profile.NetworkSpec{Default: "deny", Allow: []string{"model"}}
		m.Files = profile.FilesSpec{Read: []string{"/data"}, Write: []string{"/out"}}
	}), "", "")
	if err != nil || len(limited.NotEnforced) != 2 || !strings.Contains(limited.NotEnforced[0], "network") || !strings.Contains(limited.NotEnforced[1], "files") {
		t.Fatalf("%+v %v", limited, err)
	}
	for _, note := range limited.NotEnforced {
		if !strings.Contains(note, "sandbox") {
			t.Errorf("the note does not say what would hold it: %q", note)
		}
	}

	// Only a profile that starts with the owner's setup takes the owner's default permission mode.
	if !got.OwnerDefaults || clean.OwnerDefaults {
		t.Errorf("owner defaults: coding %v, base %v", got.OwnerDefaults, clean.OwnerDefaults)
	}

	// A profile's directory is carried, for a frontend to use when none was named.
	if withDir, _ := HostProfileLaunch(hostProfile(func(m *profile.Manifest) { m.Dir = "/work/project" }), "", ""); withDir.Dir != "/work/project" {
		t.Errorf("dir %q", withDir.Dir)
	}

	// A model the owner names is the one used when the profile pins none.
	if named, _ := HostProfileLaunch(hostProfile(nil), "", "claude-haiku-5-5"); named.Model != "claude-haiku-5-5" {
		t.Errorf("model %q", named.Model)
	}
	if same, err := HostProfileLaunch(hostProfile(func(m *profile.Manifest) { m.Model.Name = "claude-opus-5-5" }), "claude", "claude-opus-5-5"); err != nil || same.Model != "claude-opus-5-5" {
		t.Errorf("the same model named twice: %+v %v", same, err)
	}
	if codex, err := HostProfileLaunch(hostProfile(func(m *profile.Manifest) { m.Harness = "codex" }), "", ""); err != nil || codex.Provider != "codex" {
		t.Errorf("codex: %+v %v", codex, err)
	}
}

func TestHostProfileLaunch_RefusesWhatItCannotDo(t *testing.T) {
	for name, tc := range map[string]struct {
		m               profile.Manifest
		provider, model string
		want            error
		says            string
	}{
		"a sandboxed profile":                                 {hostProfile(func(m *profile.Manifest) { m.Name, m.Runs = "research", "sandbox" }), "", "", ErrProfileNotHost, "research"},
		"another provider than its":                           {hostProfile(nil), "codex", "", ErrProfileConflict, "claude"},
		"another model than its":                              {hostProfile(func(m *profile.Manifest) { m.Model.Name = "claude-opus-5-5" }), "", "claude-haiku-5-5", ErrProfileConflict, "claude-opus-5-5"},
		"a migrated profile of another provider":              {hostProfile(func(m *profile.Manifest) { m.Model.Provider = "codex" }), "", "", ErrProfileUnsupported, "codex"},
		"a harness with no provider here":                     {hostProfile(func(m *profile.Manifest) { m.Harness = "gemini-cli" }), "", "", ErrProfileUnsupported, "gemini-cli"},
		"a harness nothing launches":                          {hostProfile(func(m *profile.Manifest) { m.Harness = "gemini-next" }), "", "", ErrProfileUnsupported, "gemini-next"},
		"tool sets, on the host":                              {hostProfile(func(m *profile.Manifest) { m.Tools = []string{"jira:readonly"} }), "", "", ErrProfileUnsupported, "tool"},
		"a clean slate for a harness that has no flag for it": {hostProfile(func(m *profile.Manifest) { m.Harness, m.Settings.InheritUser = "codex", false }), "", "", ErrProfileUnsupported, "settings"},
	} {
		got, err := HostProfileLaunch(tc.m, tc.provider, tc.model)
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.says) || got.Provider != "" {
			t.Errorf("%s: %+v, err %v; want %v mentioning %q", name, got, err, tc.want, tc.says)
		}
	}
}

// The flags of a profile reach the command, before the prompt.
func TestBuildLaunchSpec_ExtraArgsComeBeforeThePrompt(t *testing.T) {
	spec := BuildLaunchSpec(profileTestHarness{}, LaunchRequest{Dir: "/tmp", Prompt: "hello", ExtraArgs: []string{"--setting-sources", ""}})
	args := spec.Cmd.Args
	i, j := slices.Index(args, "--setting-sources"), slices.Index(args, "hello")
	if i < 0 || j < 0 || i > j || args[i+1] != "" {
		t.Fatalf("args %q", args)
	}
}

// profileTestHarness is a harness whose command is a real one: `claude` with a model flag, as the provider builds it.
type profileTestHarness struct{}

func (profileTestHarness) Name() string { return "claude" }
func (profileTestHarness) SpawnCommand(_, _, _ string) *exec.Cmd {
	return exec.Command("claude", "--model", "opus")
}
func (profileTestHarness) OTELEnv(string) string { return "" }

// The launch from a profile names no harness itself: which harnesses exist, what launches each and what each
// can do is the adapters' knowledge (internal/harnessconfig). A harness name written out here is a second
// place to edit when one is added.
func TestProfileLaunch_NamesNoHarness(t *testing.T) {
	names := []string{}
	for _, h := range harnessconfig.Hosts() {
		names = append(names, `"`+h.Name()+`"`, `"`+h.Provider()+`"`)
	}
	for _, file := range []string{"profile_launch.go", "profile_record.go"} {
		src, err := os.ReadFile(file) // #nosec G304 -- two fixed file names of this package
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			code, _, _ := strings.Cut(line, "//")
			for _, name := range names {
				if strings.Contains(code, name) {
					t.Errorf("%s:%d names the harness %s", file, i+1, name)
				}
			}
		}
	}
}

// A harness that starts on the host but cannot start clean or take a session id is still launched from a
// profile that needs neither, and the launch says nothing false about it.
func TestHostProfileLaunch_AHarnessWithFewerCapabilities(t *testing.T) {
	m := hostProfile(func(m *profile.Manifest) { m.Harness = "codex" })
	got, err := HostProfileLaunch(m, "", "")
	if err != nil || got.Provider != "codex" || got.Harness != "codex" || len(got.Args) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if withID := got.WithSession("3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"); withID.Session != "" {
		t.Errorf("a session id was given to a harness that takes none: %+v", withID)
	}
}

// A profile that pins no harness runs under whichever one the launch asks for; the contract is the same.
func TestHostProfileLaunch_HarnessIsChosenAtLaunch(t *testing.T) {
	neutral := hostProfile(func(m *profile.Manifest) { m.Harness = "" })
	for provider, harness := range map[string]string{"": harnessconfig.Hosts()[0].Name(), "claude": "claude-code", "codex": "codex"} {
		got, err := HostProfileLaunch(neutral, provider, "")
		if err != nil || got.Harness != harness || (provider != "" && got.Provider != provider) || got.Digest != neutral.Digest() {
			t.Errorf("asked for %q: %+v %v", provider, got, err)
		}
	}
	// What a harness cannot do is refused for that harness, not for the profile.
	clean := hostProfile(func(m *profile.Manifest) { m.Harness, m.Settings.InheritUser = "", false })
	if got, err := HostProfileLaunch(clean, "claude", ""); err != nil || len(got.Args) == 0 {
		t.Errorf("a clean start under Claude Code: %+v %v", got, err)
	}
	if _, err := HostProfileLaunch(clean, "codex", ""); !errors.Is(err, ErrProfileUnsupported) || !strings.Contains(err.Error(), "codex") {
		t.Errorf("a clean start under Codex: %v", err)
	}
	// A migrated v1 profile carries its provider: that is the choice when nothing else is asked for.
	migrated := hostProfile(func(m *profile.Manifest) { m.Harness, m.Model.Provider = "", "codex" })
	if got, err := HostProfileLaunch(migrated, "", ""); err != nil || got.Harness != "codex" {
		t.Errorf("a migrated Codex profile: %+v %v", got, err)
	}
	if _, err := HostProfileLaunch(migrated, "claude", ""); !errors.Is(err, ErrProfileConflict) {
		t.Errorf("a migrated Codex profile asked to run Claude: %v", err)
	}
	if _, err := HostProfileLaunch(neutral, "gemini", ""); !errors.Is(err, ErrProfileUnsupported) || !strings.Contains(err.Error(), "gemini") {
		t.Errorf("a provider nothing starts from a profile: %v", err)
	}
}

// What `aimux profile migrate` really writes for a v1 profile: a child of base, which starts clean. Under
// Claude Code that launches; under Codex it is refused for the clean start, since Codex has none registered.
func TestHostProfileLaunch_AMigratedV1Profile(t *testing.T) {
	migrated, _ := profile.MigrateV1([]profile.Profile{
		{Name: "mine", Provider: "claude", Model: "opus", Dir: "/work"},
		{Name: "theirs", Provider: "codex"},
	})
	user := map[string]profile.Manifest{}
	for _, m := range migrated {
		user[m.Name] = m
	}
	mine, err := profile.Resolve("mine", user)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := HostProfileLaunch(mine, "", ""); err != nil || got.Provider != "claude" || got.Model != "opus" || got.Dir != "/work" || len(got.Args) == 0 {
		t.Errorf("a migrated Claude profile: %+v %v", got, err)
	}
	theirs, err := profile.Resolve("theirs", user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HostProfileLaunch(theirs, "", ""); !errors.Is(err, ErrProfileUnsupported) || !strings.Contains(err.Error(), "codex") {
		t.Errorf("a migrated Codex profile: %v", err)
	}
}
