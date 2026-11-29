package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/controller"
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
// settings file before them. A picker that cannot be built is said and never stops the session.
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
	c := newClaudeCmd()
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
	c = newClaudeCmd()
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
