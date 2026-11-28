package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/config"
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

// runSpawn runs `aimux spawn` with args against the builtin profiles only, and returns what was launched.
func runSpawn(t *testing.T, asJSON bool, args ...string) (launched *spawn.LaunchOpts, stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("AIMUX_PROFILE_DIR", t.TempDir())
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
	launched, _, stderr, err := runSpawn(t, false, "--profile", "coding", "--dir", "/tmp")
	if err != nil || launched == nil || launched.Provider != "claude" || launched.Profile != "coding" || len(launched.ExtraArgs) != 0 || stderr != "" {
		t.Fatalf("coding: %+v, stderr %q, err %v", launched, stderr, err)
	}
	// base starts clean, and says once what a host cannot hold.
	launched, _, stderr, err = runSpawn(t, false, "--profile", "base", "--dir", "/tmp")
	if err != nil || launched == nil || strings.Join(launched.ExtraArgs, "|") != "--setting-sources||--strict-mcp-config" {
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
	if plan["provider"] != "claude" || plan["profile"] != "base" || plan["profile_digest"] == "" || len(plan["extra_args"].([]any)) != 3 || len(plan["not_enforced"].([]any)) != 1 {
		t.Errorf("dry run: %v", plan)
	}
	// Without a profile nothing about one is in the answer, as before.
	_, stdout, _, _ = runSpawn(t, true, "claude", "--dry-run", "--dir", "/tmp")
	if strings.Contains(stdout, "profile") {
		t.Errorf("a launch without a profile mentions one: %s", stdout)
	}
}

func TestSpawnCmd_ProfileRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		says string
	}{
		"a sandboxed profile":         {[]string{"--profile", "research"}, "aimux remote serve"},
		"a provider it does not run":  {[]string{"codex", "--profile", "coding"}, "runs claude"},
		"a profile that is not there": {[]string{"--profile", "nope"}, "nope"},
		"a container runtime":         {[]string{"--profile", "coding", "--runtime", "container"}, "runs on the host"},
		"neither a provider nor one":  {nil, "provider"},
	} {
		launched, _, _, err := runSpawn(t, false, tc.args...)
		if err == nil || launched != nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: launched %v, err %v; want an error mentioning %q", name, launched != nil, err, tc.says)
		}
	}
}

// A config in agents.yaml named like the profile's provider does not replace what the profile resolved.
func TestSpawnCmd_ProfileIgnoresNamedConfigs(t *testing.T) {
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
