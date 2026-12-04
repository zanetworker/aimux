package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/harnessconfig"
)

// --profile is aimux's, in either spelling; every other argument stays the harness's.
func TestTakeProfileArg(t *testing.T) {
	for _, tc := range []struct {
		args []string
		name string
		rest string
		err  bool
	}{
		{[]string{"--profile", "research"}, "research", "", false},
		{[]string{"--profile=research", "-c"}, "research", "-c", false},
		{[]string{"-c", "--settings", "x.json"}, "", "-c --settings x.json", false},
		{[]string{"--profile"}, "", "", true},
		{[]string{"--profile="}, "", "", true},
		{[]string{"--profile", "a", "--profile", "b"}, "", "", true},
		// After --, every argument is the harness's own, --profile included.
		{[]string{"mcp", "add", "x", "--", "server", "--profile", "prod"}, "", "mcp add x -- server --profile prod", false},
		{[]string{"--profile", "research", "--", "--profile", "x"}, "research", "-- --profile x", false},
	} {
		name, rest, err := takeProfileArg(tc.args)
		if (err != nil) != tc.err || name != tc.name || strings.Join(rest, " ") != tc.rest {
			t.Errorf("%q: %q %q %v", tc.args, name, rest, err)
		}
	}
}

// aimux claude --profile <a sandbox profile> refuses, before anything is made, what it cannot start: the entrance
// off, a profile that runs on the host (aimux spawn starts those today), arguments for Claude Code beside it.
func TestClaudeProfile_Refusals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AIMUX_PROFILE_DIR", t.TempDir())
	ranHarness := false
	oldLook, oldExec := execLookPath, execReplace
	execLookPath = func(string) (string, error) { return "/usr/local/bin/claude", nil }
	execReplace = func(string, []string, []string) error { ranHarness = true; return nil }
	defer func() { execLookPath, execReplace = oldLook, oldExec }()
	claude, _ := harnessconfig.HostFor("claude-code")
	for args, says := range map[string]string{
		"--profile research":         "sandbox_entrance",
		"--profile coding":           "aimux spawn --profile coding",
		"--profile research -c":      "takes no arguments for Claude Code",
		"--profile nope":             "nope",
		"--profile work-readonly -p": "takes no arguments for Claude Code",
	} {
		var errOut bytes.Buffer
		c := newHarnessCmd(claude, "")
		c.SetOut(&bytes.Buffer{})
		c.SetErr(&errOut)
		c.SetArgs(strings.Fields(args))
		err := c.Execute()
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want an error mentioning %q", args, err, says)
		}
	}
	if ranHarness {
		t.Error("Claude Code was started")
	}
}
