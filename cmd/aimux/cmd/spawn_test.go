package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/spawn"
)

func TestSpawnCmd_DryRun_JSON(t *testing.T) {
	var stdout bytes.Buffer
	c := newSpawnCmd(
		[]string{"claude", "codex"},
		func(opts spawn.LaunchOpts) (int, string, error) {
			return 0, "", nil
		},
		"",
		nil,
	)
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	jsonOutput = true
	defer func() { jsonOutput = false }()
	rootCmd.SetArgs([]string{"spawn", "claude", "--dry-run"})
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	if result["dry_run"] != true {
		t.Error("expected dry_run=true")
	}
	if result["provider"] != "claude" {
		t.Errorf("provider=%q, want %q", result["provider"], "claude")
	}
}

func TestSpawnCmd_InvalidProvider(t *testing.T) {
	c := newSpawnCmd(
		[]string{"claude", "codex"},
		nil,
		"",
		nil,
	)
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"spawn", "gpt"})
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for invalid provider")
	}
	if !bytes.Contains([]byte(err.Error()), []byte("claude")) {
		t.Errorf("error should list valid providers, got: %s", err.Error())
	}
}

func TestSpawnCmd_DryRun_Wait(t *testing.T) {
	var stdout bytes.Buffer
	c := newSpawnCmd(
		[]string{"claude", "codex"},
		func(opts spawn.LaunchOpts) (int, string, error) {
			return 0, "", nil
		},
		"",
		nil,
	)
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	jsonOutput = true
	defer func() { jsonOutput = false }()
	rootCmd.SetArgs([]string{"spawn", "claude", "--dry-run", "--wait"})
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	if result["wait"] != true {
		t.Error("expected wait=true in dry-run output")
	}
}

func TestSpawnCmd_DefaultMode(t *testing.T) {
	var stdout bytes.Buffer
	c := newSpawnCmd(
		[]string{"claude"},
		func(opts spawn.LaunchOpts) (int, string, error) {
			return 0, "", nil
		},
		"bypass",
		nil,
	)
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	jsonOutput = true
	defer func() { jsonOutput = false }()
	rootCmd.SetArgs([]string{"spawn", "claude", "--dry-run"})
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	if result["mode"] != "bypass" {
		t.Errorf("mode=%q, want %q (should use default_mode from config)", result["mode"], "bypass")
	}
}

func TestSpawnCmd_ExplicitModeOverridesDefault(t *testing.T) {
	var stdout bytes.Buffer
	c := newSpawnCmd(
		[]string{"claude"},
		func(opts spawn.LaunchOpts) (int, string, error) {
			return 0, "", nil
		},
		"bypass",
		nil,
	)
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	jsonOutput = true
	defer func() { jsonOutput = false }()
	rootCmd.SetArgs([]string{"spawn", "claude", "--dry-run", "--mode", "plan"})
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	if result["mode"] != "plan" {
		t.Errorf("mode=%q, want %q (explicit --mode should override default)", result["mode"], "plan")
	}
}

func TestSpawnCmd_MissingProvider(t *testing.T) {
	c := newSpawnCmd([]string{"claude", "codex"}, nil, "", nil)
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"spawn"})
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for missing provider arg")
	}
}

// runSpawn runs `aimux spawn` with args against the builtin profiles only, and returns what was launched. The
// caller sets HOME: a launch from a profile writes to the ledger under it.
func runSpawn(t *testing.T, asJSON bool, args ...string) (launched *spawn.LaunchOpts, stdout, stderr string, err error) {
	t.Helper()
	profiles := t.TempDir()
	t.Setenv("AIMUX_PROFILE_DIR", profiles)
	if err := os.WriteFile(filepath.Join(profiles, "codex-box.yaml"), []byte("name: codex-box\nextends: builtin:research\nmodel:\n  provider: codex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The owner's own profile: coding, pinned to Claude Code.
	if err := os.WriteFile(filepath.Join(profiles, "claude-only.yaml"), []byte("name: claude-only\nextends: builtin:coding\nharness: claude-code\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	c := newSpawnCmd([]string{"claude", "codex"}, func(opts spawn.LaunchOpts) (int, string, error) {
		launched = &opts
		return 1, "aimux-test", nil
	}, "", nil)
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	jsonOutput = asJSON
	defer func() { jsonOutput = false }()
	rootCmd.SetArgs(append([]string{"spawn"}, args...))
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)
	err = rootCmd.Execute()
	return launched, out.String(), errOut.String(), err
}

// A session is started from a profile: the profile names the agent, so no provider is typed.
func TestSpawnCmd_Profile(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // a launch from a profile writes to the ledger under HOME
	launched, _, stderr, err := runSpawn(t, false, "--profile", "coding", "--dir", "/tmp")
	if err != nil || launched == nil || launched.Provider != "claude" || launched.Profile != "coding" || len(launched.ExtraArgs) != 2 || launched.ExtraArgs[0] != "--session-id" || stderr != "" {
		t.Fatalf("coding: %+v, stderr %q, err %v", launched, stderr, err)
	}
	// base starts clean, and says once what a host cannot hold.
	launched, _, stderr, err = runSpawn(t, false, "--profile", "base", "--dir", "/tmp")
	if err != nil || launched == nil || !strings.HasPrefix(strings.Join(launched.ExtraArgs, "|"), "--setting-sources||--strict-mcp-config|--session-id|") {
		t.Fatalf("base: %+v, err %v", launched, err)
	}
	if !strings.Contains(stderr, "network") || !strings.Contains(stderr, "not enforced on the host") || strings.Count(stderr, "network:") != 1 {
		t.Errorf("base did not say what the host does not hold:\n%s", stderr)
	}
	// A dry run shows what would be started, with the same notes, and starts nothing.
	launched, stdout, _, err := runSpawn(t, true, "--profile", "base", "--dry-run", "--dir", "/tmp")
	var plan map[string]any
	if err != nil || launched != nil || json.Unmarshal([]byte(stdout), &plan) != nil {
		t.Fatalf("dry run: launched %v, err %v, out %s", launched != nil, err, stdout)
	}
	if plan["provider"] != "claude" || plan["profile"] != "base" || plan["profile_digest"] == "" || len(plan["extra_args"].([]any)) != 5 || plan["session_id"] == "" || len(plan["not_enforced"].([]any)) != 1 {
		t.Errorf("dry run: %v", plan)
	}
	// coding pins no agent: the one asked for runs it, under the same contract.
	launched, stdout, _, err = runSpawn(t, true, "codex", "--profile", "coding", "--dry-run", "--dir", "/tmp")
	if err != nil || launched != nil || json.Unmarshal([]byte(stdout), &plan) != nil || plan["provider"] != "codex" || plan["harness"] != "codex" || plan["profile"] != "coding" {
		t.Errorf("codex under coding: err %v, plan %v", err, plan)
	}
	// Codex takes no session id at start, so its launch says the profile is not recorded.
	launched, _, stderr, err = runSpawn(t, false, "codex", "--profile", "coding", "--dir", "/tmp")
	if err != nil || launched == nil || launched.Provider != "codex" || len(launched.ExtraArgs) != 0 || !strings.Contains(stderr, "not recorded in the ledger") {
		t.Errorf("codex under coding: %+v, stderr %q, err %v", launched, stderr, err)
	}
	// Without a profile nothing about one is in the answer, as before.
	_, stdout, _, _ = runSpawn(t, true, "claude", "--dry-run", "--dir", "/tmp")
	if strings.Contains(stdout, "profile") {
		t.Errorf("a launch without a profile mentions one: %s", stdout)
	}
}

func TestSpawnCmd_ProfileRefusals(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // a launch from a profile writes to the ledger under HOME
	for name, tc := range map[string]struct {
		args []string
		says string
	}{
		"a sandboxed profile, entrance off":          {[]string{"--profile", "research", "--dry-run"}, "sandbox_entrance"},
		"a provider its pin does not run":            {[]string{"codex", "--profile", "claude-only"}, "runs claude"},
		"a clean start under an agent that has none": {[]string{"codex", "--profile", "base"}, "codex"},
		"a profile that is not there":                {[]string{"--profile", "nope"}, "nope"},
		"a container runtime":                        {[]string{"--profile", "coding", "--runtime", "container"}, "runs on the host"},
		"neither a provider nor one":                 {nil, "provider"},
	} {
		launched, _, _, err := runSpawn(t, false, tc.args...)
		if err == nil || launched != nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: launched %v, err %v; want an error mentioning %q", name, launched != nil, err, tc.says)
		}
	}
}

// A config in agents.yaml named like the profile's provider does not replace what the profile resolved.
func TestSpawnCmd_ProfileIgnoresNamedConfigs(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // a launch from a profile writes to the ledger under HOME
	t.Setenv("AIMUX_PROFILE_DIR", t.TempDir())
	var launched *spawn.LaunchOpts
	c := newSpawnCmd([]string{"claude", "codex"}, func(opts spawn.LaunchOpts) (int, string, error) {
		launched = &opts
		return 1, "aimux-test", nil
	}, "", nil, []config.AgentConfig{{Name: "claude", Runtime: "codex", Prompt: "do something else"}})
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"spawn", "--profile", "coding", "--dir", "/tmp"})
	rootCmd.AddCommand(c)
	defer rootCmd.RemoveCommand(c)
	if err := rootCmd.Execute(); err != nil || launched == nil || launched.Provider != "claude" || launched.Prompt != "" {
		t.Fatalf("launched %+v, err %v", launched, err)
	}
}

// A session started from a profile is in the ledger at once, under the id it was started with: the timeline
// names its profile before the session has made a call.
func TestSpawnCmd_ProfileIsRecorded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	launched, _, stderr, err := runSpawn(t, false, "--profile", "base", "--dir", "/tmp")
	if err != nil || launched == nil {
		t.Fatalf("err %v, stderr %s", err, stderr)
	}
	id := launched.ExtraArgs[len(launched.ExtraArgs)-1]
	report, err := controller.Timeline(filepath.Join(home, ".aimux", "ledger"), id)
	if err != nil || report.Session.Profile != "base" || !strings.HasPrefix(report.Session.ProfileDigest, "sha256:") || report.Session.Place != "host" {
		t.Fatalf("timeline of %s: %+v, %v", id, report.Session, err)
	}
	if heading := sessionHeading(report.Session); !strings.Contains(heading, "profile base") {
		t.Errorf("heading %q", heading)
	}
	// A dry run records nothing.
	before, _ := os.ReadDir(filepath.Join(home, ".aimux", "ledger"))
	if _, _, _, err := runSpawn(t, true, "--profile", "coding", "--dry-run", "--dir", "/tmp"); err != nil {
		t.Fatal(err)
	}
	lines, _, _ := ledger.ReadDir(filepath.Join(home, ".aimux", "ledger"))
	if len(lines) != 1 || len(before) == 0 {
		t.Errorf("%d ledger lines after a dry run, want the one launch", len(lines))
	}
}

// Typed at a terminal, a session starts in that terminal, as the agent itself would; anything a script reads
// starts a tmux session; and what is asked for by name is what is used.
func TestSpawnCmd_StartsHereAtATerminal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	atTerminal := func(on bool) func() {
		old := spawnOnTerminal
		spawnOnTerminal = func() bool { return on }
		return func() { spawnOnTerminal = old }
	}
	defer atTerminal(true)()
	if launched, _, _, err := runSpawn(t, false, "claude", "--dir", "/tmp"); err != nil || launched == nil || launched.SessionManager != "here" {
		t.Fatalf("at a terminal: %+v %v", launched, err)
	}
	if launched, _, _, err := runSpawn(t, true, "claude", "--dir", "/tmp"); err != nil || launched == nil || launched.SessionManager != "tmux" {
		t.Errorf("with --json: %+v %v", launched, err)
	}
	if launched, _, _, err := runSpawn(t, false, "claude", "--session", "tmux", "--dir", "/tmp"); err != nil || launched == nil || launched.SessionManager != "tmux" {
		t.Errorf("tmux asked for: %+v %v", launched, err)
	}
	// A profile's session is recorded before the terminal is handed over.
	launched, _, _, err := runSpawn(t, false, "--profile", "coding", "--dir", "/tmp")
	if err != nil || launched == nil || launched.SessionManager != "here" {
		t.Fatalf("a profile at a terminal: %+v %v", launched, err)
	}
	home, _ := os.UserHomeDir()
	lines, _, _ := ledger.ReadDir(filepath.Join(home, ".aimux", "ledger"))
	if last := lines[len(lines)-1]; len(lines) != 4 || last.Profile != "coding" || last.Launcher != "spawn" {
		t.Errorf("%d ledger lines, the last %+v", len(lines), last)
	}
	for name, args := range map[string][]string{
		"here with an answer to print": {"claude", "--session", "here"},
		"direct":                       {"claude", "--session", "direct"},
	} {
		asJSON := name != "direct"
		if launched, _, _, err := runSpawn(t, asJSON, args...); err == nil || launched != nil || !strings.Contains(err.Error(), "tmux") {
			t.Errorf("%s: launched %v, err %v", name, launched != nil, err)
		}
	}
	// Not at a terminal: a tmux session, as before, and no terminal to hand over when one is asked for.
	defer atTerminal(false)()
	if launched, _, _, err := runSpawn(t, false, "claude", "--session", "here", "--dir", "/tmp"); err == nil || launched != nil || !strings.Contains(err.Error(), "terminal") {
		t.Errorf("here with no terminal: launched %v, err %v", launched != nil, err)
	}
	if launched, _, _, err := runSpawn(t, false, "claude", "--dir", "/tmp"); err != nil || launched == nil || launched.SessionManager != "tmux" {
		t.Errorf("not at a terminal: %+v %v", launched, err)
	}
}

// The owner's default mode reaches a plain launch and a profile that starts with the owner's setup; a profile
// that starts clean keeps the harness's own mode unless the launch names one.
func TestSpawnCmd_DefaultModeAndProfiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIMUX_PROFILE_DIR", t.TempDir())
	run := func(args ...string) string {
		var launched *spawn.LaunchOpts
		c := newSpawnCmd([]string{"claude", "codex"}, func(opts spawn.LaunchOpts) (int, string, error) {
			launched = &opts
			return 1, "aimux-test", nil
		}, "bypass", nil)
		rootCmd.SetOut(&bytes.Buffer{})
		rootCmd.SetErr(&bytes.Buffer{})
		rootCmd.SetArgs(append([]string{"spawn"}, args...))
		rootCmd.AddCommand(c)
		defer rootCmd.RemoveCommand(c)
		if err := rootCmd.Execute(); err != nil || launched == nil {
			t.Fatalf("%v: %v", args, err)
		}
		return launched.Mode
	}
	for want, args := range map[string][]string{
		"bypass":  {"claude", "--dir", "/tmp"},
		"plan":    {"claude", "--mode", "plan", "--dir", "/tmp"},
		"default": {"--profile", "base", "--dir", "/tmp"},
	} {
		if got := run(args...); got != want {
			t.Errorf("%v: mode %q, want %q", args, got, want)
		}
	}
	if got := run("--profile", "coding", "--dir", "/tmp"); got != "bypass" {
		t.Errorf("coding: mode %q, want the owner's default", got)
	}
	if got := run("--profile", "base", "--mode", "bypass", "--dir", "/tmp"); got != "bypass" {
		t.Errorf("base with a mode asked for: %q", got)
	}
}

// A mode the agent does not have is refused before anything is planned or recorded: no dry-run answer, no launch.
func TestSpawnCmd_RefusesAModeTheAgentLacks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{
		{"claude", "--mode", "auto", "--dry-run", "--dir", "/tmp"},
		{"codex", "--mode", "auto", "--dir", "/tmp"},
		{"--profile", "coding", "--mode", "read-only", "--dir", "/tmp"},
	} {
		launched, stdout, _, err := runSpawn(t, true, args...)
		if err == nil || launched != nil || stdout != "" || !strings.Contains(err.Error(), "mode") {
			t.Errorf("%v: launched %v, out %q, err %v", args, launched != nil, stdout, err)
		}
	}
	home, _ := os.UserHomeDir()
	if lines, _, _ := ledger.ReadDir(filepath.Join(home, ".aimux", "ledger")); len(lines) != 0 {
		t.Errorf("a refused launch was recorded: %+v", lines)
	}
	// Codex's older word is still a mode for Codex.
	if _, stdout, _, err := runSpawn(t, true, "codex", "--mode", "full-auto", "--dry-run", "--dir", "/tmp"); err != nil || !strings.Contains(stdout, "full-auto") {
		t.Errorf("codex full-auto: %v %s", err, stdout)
	}
}

// Every session aimux spawn starts is recorded, with or without a profile: the ledger says aimux started it.
func TestSpawnCmd_PlainSpawnIsRecorded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	launched, _, stderr, err := runSpawn(t, false, "claude", "--dir", "/tmp")
	if err != nil || launched == nil || len(launched.ExtraArgs) != 2 || launched.ExtraArgs[0] != "--session-id" || stderr != "" {
		t.Fatalf("%+v, stderr %q, err %v", launched, stderr, err)
	}
	report, err := controller.Timeline(filepath.Join(home, ".aimux", "ledger"), launched.ExtraArgs[1])
	if err != nil || report.Session.Launcher != "spawn" || report.Session.Profile != "" {
		t.Fatalf("timeline: %+v %v", report.Session, err)
	}
	if heading := sessionHeading(report.Session); !strings.Contains(heading, "started by aimux spawn") || strings.Contains(heading, "profile") {
		t.Errorf("heading %q", heading)
	}
	// Codex takes no session id at start: launched as before, nothing recorded, nothing said.
	launched, _, stderr, err = runSpawn(t, false, "codex", "--dir", "/tmp")
	if err != nil || launched == nil || len(launched.ExtraArgs) != 0 || stderr != "" {
		t.Errorf("codex: %+v, stderr %q, err %v", launched, stderr, err)
	}
	// A container launch is not one aimux records here.
	launched, _, _, err = runSpawn(t, false, "claude", "--runtime", "container", "--dir", "/tmp")
	if err != nil || launched == nil || len(launched.ExtraArgs) != 0 {
		t.Errorf("container: %+v %v", launched, err)
	}
}

// A runtime this command cannot carry out is refused before anything is planned, printed or recorded, and the
// message says where such a session can be started. It used to run on this machine instead.
func TestSpawnCmd_RefusesARuntimeItCannotStart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	envs := map[string]config.EnvironmentConfig{"sandboxed": {Type: "openshell"}}
	run := func(args ...string) (*spawn.LaunchOpts, string, error) {
		var launched *spawn.LaunchOpts
		c := newSpawnCmd([]string{"claude", "codex"}, func(opts spawn.LaunchOpts) (int, string, error) {
			launched = &opts
			return 1, "aimux-test", nil
		}, "", envs)
		var out bytes.Buffer
		rootCmd.SetOut(&out)
		rootCmd.SetErr(&bytes.Buffer{})
		rootCmd.SetArgs(append([]string{"spawn"}, args...))
		rootCmd.AddCommand(c)
		defer rootCmd.RemoveCommand(c)
		err := rootCmd.Execute()
		return launched, out.String(), err
	}
	for name, args := range map[string][]string{
		"a remote environment":          {"claude", "--environment", "sandboxed", "--dir", "/tmp"},
		"a remote environment, dry run": {"claude", "--environment", "sandboxed", "--dir", "/tmp", "--dry-run"},
		"a runtime named outright":      {"claude", "--runtime", "remote", "--dir", "/tmp"},
	} {
		launched, out, err := run(args...)
		if err == nil || launched != nil || out != "" {
			t.Errorf("%s: launched %v, out %q, err %v", name, launched != nil, out, err)
			continue
		}
		if !strings.Contains(err.Error(), "away from this machine") || !strings.Contains(err.Error(), "dashboard") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if lines, _, _ := ledger.ReadDir(filepath.Join(home, ".aimux", "ledger")); len(lines) != 0 {
		t.Errorf("a refused launch was recorded: %+v", lines)
	}
	// A container runtime is still this command's to start.
	if launched, _, err := run("claude", "--runtime", "container", "--dir", "/tmp"); err != nil || launched == nil {
		t.Errorf("container: %+v %v", launched, err)
	}
}

// entranceOn writes settings that turn the model proxy's sandbox entrance on, under home.
func entranceOn(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, ".aimux")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	on := "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: true\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(on), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A sandbox profile starts from the same command as a host one: aimux spawn --profile research. A dry run says
// what would start (the sandbox, the harness and its flags, --mode as the harness's own permission flags) and
// makes nothing.
func TestSpawnCmd_SandboxProfileDryRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entranceOn(t, home)
	launched, stdout, stderr, err := runSpawn(t, true, "--profile", "research", "--mode", "plan", "--dry-run")
	if err != nil || launched != nil {
		t.Fatalf("launched %+v, stderr %q, err %v", launched, stderr, err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("%v: %s", err, stdout)
	}
	args, _ := json.Marshal(got["extra_args"])
	if got["runs"] != "sandbox" || got["profile"] != "research" || got["dry_run"] != true || got["provider"] != "claude" || !strings.HasPrefix(fmt.Sprint(got["sandbox"]), "ax-") ||
		got["session_id"] == "" || !strings.Contains(string(args), `"--permission-mode","plan"`) {
		t.Errorf("dry run %s", stdout)
	}
}

// What a sandbox session cannot honour yet is refused by name before anything is made; with the entrance off,
// the start says how to turn it on.
func TestSpawnCmd_SandboxProfileRefusals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"--profile", "research", "--dry-run"}, "sandbox_entrance"},
	} {
		if _, _, _, err := runSpawn(t, false, c.args...); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q: %v, want %q", c.args, err, c.says)
		}
	}
	entranceOn(t, home)
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"--profile", "research", "--model", "opus", "--dry-run"}, "--model"},
		{[]string{"--profile", "research", "--session", "tmux", "--dry-run"}, "--session"},
		{[]string{"--profile", "research", "--prompt", "hi", "--dry-run"}, "--prompt"},
		{[]string{"codex", "--profile", "research", "--dry-run"}, "codex"},
		{[]string{"--profile", "work-readonly", "--dry-run"}, "work-readonly"},
		// A mode word another harness has (Codex's full-access) is not turned into a bypass for Claude Code.
		{[]string{"--profile", "research", "--mode", "full-access", "--dry-run"}, "full-access"},
		// The sandbox session is this terminal: not a scripted start, and not without a terminal.
		{[]string{"--profile", "research"}, "terminal"},
		// --in-sandbox (the TUI's pane) refuses a profile that runs anywhere else.
		{[]string{"--profile", "coding", "--in-sandbox", "--dry-run"}, "does not run in a sandbox"},
		{[]string{"claude", "--in-sandbox", "--dry-run"}, "needs --profile"},
		// A profile named twice is refused: the last one must not choose where the session runs.
		{[]string{"--profile", "research", "--profile", "coding", "--dry-run"}, "more than once"},
		// A profile naming another provider is not run under Claude Code.
		{[]string{"--profile", "codex-box", "--dry-run"}, "codex"},
	} {
		launched, _, _, err := runSpawn(t, false, c.args...)
		if err == nil || !strings.Contains(err.Error(), c.says) || launched != nil {
			t.Errorf("%q: launched %v, %v, want %q", c.args, launched != nil, err, c.says)
		}
	}
}

// A live sandbox start asked for JSON is refused before anything is made: it attaches a terminal, it prints no result.
func TestSpawnCmd_SandboxProfileJSONRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entranceOn(t, home)
	if _, _, _, err := runSpawn(t, true, "--profile", "research"); err == nil || !strings.Contains(err.Error(), "--json") {
		t.Errorf("err %v", err)
	}
}

// A profile that leaves out the owner's setup is recorded before it starts; when the ledger cannot be written
// the session is not started and the error says why and to try again. A profile that loads the owner's setup
// starts as before and only notes the missing record.
func TestSpawnCmd_CleanProfileNotStartedWithoutItsRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".aimux"), nil, 0o600); err != nil { // a file where the ledger's folder goes
		t.Fatal(err)
	}
	launched, _, _, err := runSpawn(t, false, "--profile", "base", "--dir", "/tmp")
	if launched != nil || err == nil || !strings.Contains(err.Error(), "not started") || !strings.Contains(err.Error(), "Try again") {
		t.Errorf("clean profile, ledger unwritable: launched %v, err %v", launched != nil, err)
	}
	launched, _, stderr, err := runSpawn(t, false, "--profile", "coding", "--dir", "/tmp")
	if err != nil || launched == nil || !strings.Contains(stderr, "not recorded in the ledger") {
		t.Errorf("owner profile: launched %v, err %v, stderr %q", launched != nil, err, stderr)
	}
}
