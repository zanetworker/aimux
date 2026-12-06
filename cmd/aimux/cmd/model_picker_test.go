package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/ledger"
)

// The lineup is written as a Claude Code settings file: its picker rows and the window that fits every one of
// them. A lineup with no rows writes no file, so a launch adds no --settings at all.
func TestWriteLineup(t *testing.T) {
	home := t.TempDir()
	lineup := controller.Lineup{
		Options:     []controller.PickerEntry{{Model: "codex:gpt-6.2-sol", Label: "Codex gpt-6.2-sol", Description: "475k window"}},
		Window:      258400,
		WindowModel: "codex:gpt-6.2-astra",
	}
	path, err := writeLineup(home, lineup)
	if err != nil || path != filepath.Join(home, ".aimux", "model-picker.json") {
		t.Fatalf("path %q, err %v", path, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("stat %v %v", info, err)
	}
	var doc struct {
		ModelPicker struct {
			Options               []controller.PickerEntry `json:"options"`
			ReplaceBuiltInOptions *bool                    `json:"replaceBuiltInOptions"`
		} `json:"modelPicker"`
		Env map[string]string `json:"env"`
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the file this test just wrote in its own temp home
	if err != nil || json.Unmarshal(data, &doc) != nil {
		t.Fatalf("read back: %v", err)
	}
	if len(doc.ModelPicker.Options) != 1 || doc.ModelPicker.Options[0].Model != "codex:gpt-6.2-sol" {
		t.Errorf("options %+v", doc.ModelPicker.Options)
	}
	if doc.ModelPicker.ReplaceBuiltInOptions != nil {
		t.Errorf("the built-in Claude rows were dropped: %v", *doc.ModelPicker.ReplaceBuiltInOptions)
	}
	if doc.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "258400" {
		t.Errorf("env %v", doc.Env)
	}
	// Nothing to offer: no file, and the caller gets an empty path.
	empty := t.TempDir()
	if path, err := writeLineup(empty, controller.Lineup{}); err != nil || path != "" {
		t.Errorf("empty lineup: %q %v", path, err)
	}
	if _, err := os.Stat(filepath.Join(empty, ".aimux", "model-picker.json")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a file was written for an empty lineup")
	}
}

// aimux claude hands this terminal to claude with every argument the caller typed, untouched, and aimux's
// settings file before them. These runs carry on a session (-c), so aimux adds nothing else. A picker that cannot be built is said and never stops the session.
func TestClaudeCmd_HandsOverWithTheArgumentsTyped(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var ranBin string
	var ranArgv []string
	oldLook, oldExec := execLookPath, execReplace
	execLookPath = func(string) (string, error) { return "/usr/local/bin/claude", nil }
	execReplace = func(bin string, argv, _ []string) error { ranBin, ranArgv = bin, argv; return nil }
	defer func() { execLookPath, execReplace = oldLook, oldExec }()

	var errOut bytes.Buffer
	claude, _ := harnessconfig.HostFor("claude-code")
	c := newHarnessCmd(claude, "")
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&errOut)
	c.SetArgs([]string{"-c", "--settings", "mine.json"})
	if err := c.Execute(); err != nil {
		t.Fatalf("%v (stderr %q)", err, errOut.String())
	}
	if ranBin != "/usr/local/bin/claude" || ranArgv[0] != "/usr/local/bin/claude" {
		t.Fatalf("ran %q %q", ranBin, ranArgv)
	}
	tail := strings.Join(ranArgv[len(ranArgv)-3:], " ")
	if tail != "-c --settings mine.json" {
		t.Errorf("the caller's arguments were changed: %q", ranArgv)
	}
	// claude missing is the one thing that stops it, with a message naming what was not found.
	execLookPath = func(string) (string, error) { return "", errors.New("not in PATH") }
	c = newHarnessCmd(claude, "")
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	c.SetArgs(nil)
	if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "claude") {
		t.Errorf("with no claude: %v", err)
	}
}

// The lineup is for a shell whose sessions go through the proxy. Any other shell gets none, and says so, so
// Claude Code keeps its own picker and the rows the owner put there.
func TestReadLineup_OnlyForAProxiedShell(t *testing.T) {
	home := t.TempDir()
	for name, env := range map[string]map[string]string{
		"a shell pointing nowhere":             {},
		"a shell on another gateway":           {"ANTHROPIC_BASE_URL": "https://gateway.example.com"},
		"a shell told to use another provider": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:7385", "CLAUDE_CODE_USE_VERTEX": "1"},
	} {
		lineup, why, err := readLineup(t.Context(), home, func(k string) string { return env[k] }, true)
		if err != nil || len(lineup.Options) != 0 {
			t.Errorf("%s: %+v %v", name, lineup, err)
		}
		if !strings.Contains(why, "do not go through the model proxy") {
			t.Errorf("%s: why %q", name, why)
		}
	}
}

// A new session through the wrapper is given the owner's default mode and a session id, and is recorded as
// started by aimux; one that carries on a session is given neither and recorded not at all.
func TestHarnessCmd_RecordsANewSessionOnly(t *testing.T) {
	claude, _ := harnessconfig.HostFor("claude-code")
	run := func(mode string, args ...string) ([]string, int) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		var argv []string
		oldLook, oldExec := execLookPath, execReplace
		execLookPath = func(string) (string, error) { return "/usr/local/bin/claude", nil }
		execReplace = func(_ string, a, _ []string) error { argv = a; return nil }
		defer func() { execLookPath, execReplace = oldLook, oldExec }()
		c := newHarnessCmd(claude, mode)
		c.SetOut(&bytes.Buffer{})
		c.SetErr(&bytes.Buffer{})
		c.SetArgs(append([]string{}, args...)) // never nil: cobra would read the test binary's own arguments
		if err := c.Execute(); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		lines, _, _ := ledger.ReadDir(filepath.Join(home, ".aimux", "ledger"))
		return argv, len(lines)
	}
	argv, recorded := run("bypass")
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--dangerously-skip-permissions") || !strings.Contains(joined, "--session-id") || recorded != 1 {
		t.Errorf("a new session: %q, %d recorded", argv, recorded)
	}
	argv, recorded = run("bypass", "-c")
	joined = strings.Join(argv, " ")
	if strings.Contains(joined, "--session-id") || strings.Contains(joined, "dangerously") || recorded != 0 {
		t.Errorf("carrying on a session: %q, %d recorded", argv, recorded)
	}
	if argv[len(argv)-1] != "-c" {
		t.Errorf("the caller's argument was lost: %q", argv)
	}
}

// A command line a restart reuses carries the picker files of the launches before it. The wrapper drops every
// one of them, in either spelling, so the file it writes now is the only one; a settings file of the caller's
// own stays, after it.
func TestHarnessCmd_DropsEarlierPickerFiles(t *testing.T) {
	claude, _ := harnessconfig.HostFor("claude-code")
	home := t.TempDir()
	t.Setenv("HOME", home)
	var argv []string
	oldLook, oldExec := execLookPath, execReplace
	execLookPath = func(string) (string, error) { return "/usr/local/bin/claude", nil }
	execReplace = func(_ string, a, _ []string) error { argv = a; return nil }
	defer func() { execLookPath, execReplace = oldLook, oldExec }()
	stale := filepath.Join(home, ".aimux", "pickers", "b999ccd7db8f5e82.json")
	mine := filepath.Join(home, "my-settings.json")
	c := newHarnessCmd(claude, "")
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	c.SetArgs([]string{"--settings", stale, "--settings=" + stale, "--settings", mine, "--resume", "abc"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	if strings.Contains(joined, "b999ccd7db8f5e82") {
		t.Errorf("an earlier launch's picker file is still on the command line: %q", argv)
	}
	if !strings.Contains(joined, "--settings "+mine) || !strings.HasSuffix(joined, "--resume abc") {
		t.Errorf("the caller's own arguments were changed: %q", argv)
	}
}

// The owner's default mode is decided on the command line the harness will get: an earlier launch's picker file,
// which is taken off, does not count as a settings file of the caller's that would keep the mode out.
func TestHarnessCmd_AnOldPickerFileDoesNotKeepTheDefaultModeOut(t *testing.T) {
	claude, _ := harnessconfig.HostFor("claude-code")
	home := t.TempDir()
	t.Setenv("HOME", home)
	var argv []string
	oldLook, oldExec := execLookPath, execReplace
	execLookPath = func(string) (string, error) { return "/usr/local/bin/claude", nil }
	execReplace = func(_ string, a, _ []string) error { argv = a; return nil }
	defer func() { execLookPath, execReplace = oldLook, oldExec }()
	c := newHarnessCmd(claude, "plan")
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	c.SetArgs([]string{"--settings", filepath.Join(home, ".aimux", "pickers", "b999ccd7db8f5e82.json")})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(argv, " "); !strings.Contains(joined, "--permission-mode plan") {
		t.Errorf("the default mode was kept out by an old picker file: %q", argv)
	}
}

// The /model lineup is one harness's file: Claude Code reads a settings document, Codex's CLI rejects the
// flag that carries it, and a session off this machine cannot read a path written here.
func TestPickerArgs_OnlyForAHarnessThatReadsTheFile(t *testing.T) {
	home := t.TempDir()
	claude, _ := harnessconfig.HostFor("claude-code")
	codex, _ := harnessconfig.HostFor("codex")
	var warn bytes.Buffer

	if got := pickerArgs(context.Background(), codex, home, true, &warn); got != nil {
		t.Errorf("codex was given %q", got)
	}
	if warn.Len() != 0 {
		t.Errorf("a harness without a picker was complained about: %q", warn.String())
	}
	if got := pickerArgs(context.Background(), claude, home, false, &warn); got != nil {
		t.Errorf("a session away from this machine was given a local path: %q", got)
	}
}

// A wrapper exists for a harness aimux can prepare, and for no other: a command that only passed its
// arguments on would be the harness's own command under another name. Codex gets one once it reads its
// arguments, with no change here.
func TestHarnessCmds_OnlyForAHarnessAimuxPrepares(t *testing.T) {
	var names []string
	for _, c := range newHarnessCmds("") {
		names = append(names, strings.Fields(c.Use)[0])
	}
	if len(names) != 1 || names[0] != "claude" {
		t.Errorf("wrappers = %q, want claude alone", names)
	}
	for _, host := range harnessconfig.Hosts() {
		_, reads := host.(harnessconfig.ArgsReader)
		if reads != slices.Contains(names, host.Provider()) {
			t.Errorf("%s reads its arguments = %v, has a wrapper = %v", host.Name(), reads, slices.Contains(names, host.Provider()))
		}
	}
}

// Each launch hands its harness a file no later launch can replace: the file is named after its contents, so
// two launches that reach different listeners keep different files, and the same lineup shares one. Files a
// week old are cleared on the next write; the one just written never is.
func TestWriteLaunchLineup_EachLaunchKeepsItsOwnFile(t *testing.T) {
	home := t.TempDir()
	lineup := func(model string) controller.Lineup {
		return controller.Lineup{
			Options: []controller.PickerEntry{{Model: model, Label: model}},
			Window:  900000, WindowModel: model,
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path) // #nosec G304 G703 -- a file the test wrote
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	first, err := writeLaunchLineup(home, lineup("codex:gpt-6.2-sol"), time.Now())
	if err != nil || first == "" {
		t.Fatalf("first launch: %q %v", first, err)
	}
	second, err := writeLaunchLineup(home, lineup("codex:gpt-6.2-astra"), time.Now())
	if err != nil || second == "" || second == first {
		t.Fatalf("a different lineup shares the first launch's file: %q %q %v", first, second, err)
	}
	if !strings.Contains(read(first), "gpt-6.2-sol") || strings.Contains(read(first), "gpt-6.2-astra") {
		t.Errorf("the first launch's file was replaced: %s", read(first))
	}
	again, _ := writeLaunchLineup(home, lineup("codex:gpt-6.2-sol"), time.Now())
	if again != first {
		t.Errorf("the same lineup got a new file: %q, want %q", again, first)
	}
	if info, err := os.Stat(second); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v %v", info, err)
	}
	// A week later, the next launch clears the old files but keeps its own.
	later := time.Now().Add(8 * 24 * time.Hour)
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(second, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(first, old, old); err != nil {
		t.Fatal(err)
	}
	kept, _ := writeLaunchLineup(home, lineup("codex:gpt-6.2-sol"), later)
	if _, err := os.Stat(second); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a week-old file was kept: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the file just handed to a launch was removed: %v", err)
	}
	if path, err := writeLaunchLineup(home, controller.Lineup{}, time.Now()); err != nil || path != "" {
		t.Errorf("an empty lineup: %q %v", path, err)
	}
}
