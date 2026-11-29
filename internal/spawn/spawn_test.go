package spawn

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTmuxSessionName(t *testing.T) {
	tests := []struct {
		provider string
		dir      string
		want     string
	}{
		{"claude", "/Users/me/projects/blog-concept", "aimux-claude-blog-concept"},
		{"codex", "/tmp/my project", "aimux-codex-my-project"},
		{"codex", "/home/user/app", "aimux-codex-app"},
	}
	for _, tt := range tests {
		got := TmuxSessionName(tt.provider, tt.dir)
		if got != tt.want {
			t.Errorf("TmuxSessionName(%q, %q) = %q, want %q", tt.provider, tt.dir, got, tt.want)
		}
	}
}

func TestShellQuote(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"hello", "'hello'"},
		{"it's", "'it'\\''s'"},
		{"/path/to/dir", "'/path/to/dir'"},
	}
	for _, tt := range tests {
		got := shellQuote(tt.input)
		if got != tt.want {
			t.Errorf("shellQuote(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestLaunch_NilCmd(t *testing.T) {
	err := Launch(nil, "claude", "/tmp", "tmux", "/bin/sh", "")
	if err == nil {
		t.Error("Launch(nil) should return error")
	}
}

func TestLaunch_UnsupportedRuntime(t *testing.T) {
	cmd := exec.Command("echo", "test")
	err := Launch(cmd, "claude", "/tmp", "unsupported", "/bin/sh", "")
	if err == nil {
		t.Error("Launch with unsupported runtime should return error")
	}
}

func TestContainerName(t *testing.T) {
	tests := []struct {
		provider string
		dir      string
		want     string
	}{
		{"claude", "/Users/me/projects/blog", "aimux-claude-blog"},
		{"codex", "/tmp/my project", "aimux-codex-my-project"},
	}
	for _, tt := range tests {
		got := ContainerName(tt.provider, tt.dir)
		if got != tt.want {
			t.Errorf("ContainerName(%q, %q) = %q, want %q", tt.provider, tt.dir, got, tt.want)
		}
	}
}

func TestLaunchInContainer_NilCmd(t *testing.T) {
	err := LaunchInContainer(nil, "claude", "/tmp", "/bin/sh", "", ContainerOpts{})
	if err == nil {
		t.Error("LaunchInContainer(nil) should return error")
	}
}

func TestLaunchInContainer_EngineMissing(t *testing.T) {
	cmd := exec.Command("echo", "test")
	err := LaunchInContainer(cmd, "claude", "/tmp", "/bin/sh", "", ContainerOpts{Engine: "nonexistent-engine-xyz"})
	if err == nil {
		t.Error("expected error when engine binary not found")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error should mention 'not found', got: %s", err.Error())
	}
}

// "direct" started the agent with no terminal: nothing could type to it or read what it said. It is gone, and
// asking for it says what to use.
func TestLaunch_DirectIsGone(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker.txt")
	err := Launch(exec.Command("touch", marker), "claude", dir, "direct", "/bin/sh", "") // #nosec G204
	if !errors.Is(err, ErrNoTerminal) || !strings.Contains(err.Error(), "tmux") || !strings.Contains(err.Error(), "iterm") {
		t.Fatalf("err %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("the command ran")
	}
	if err := Launch(exec.Command("true"), "claude", dir, "zellij", "/bin/sh", ""); err == nil || errors.Is(err, ErrNoTerminal) || !strings.Contains(err.Error(), "zellij") {
		t.Errorf("an unknown session manager: %v", err)
	}
}

func TestParseEnvPrefix(t *testing.T) {
	env := parseEnvPrefix("FOO=bar BAZ=qux")
	if env["FOO"] != "bar" {
		t.Errorf("expected FOO=bar, got %q", env["FOO"])
	}
	if env["BAZ"] != "qux" {
		t.Errorf("expected BAZ=qux, got %q", env["BAZ"])
	}
}

func TestParseEnvPrefix_Empty(t *testing.T) {
	env := parseEnvPrefix("")
	if len(env) != 0 {
		t.Errorf("expected empty map, got %d entries", len(env))
	}
}

func TestCleanupOrphanedSessions_SkipsLive(t *testing.T) {
	live := map[string]bool{
		"aimux-claude-blog": true,
		"aimux-codex-app":   true,
	}
	killed := CleanupOrphanedSessions(live)
	// Without actual tmux sessions, nothing to kill — just verify no panic
	if killed < 0 {
		t.Error("killed count should be >= 0")
	}
}

func TestListAimuxTmuxSessions_NoTmux(t *testing.T) {
	// If tmux isn't running or no sessions exist, should return nil
	sessions := ListAimuxTmuxSessions()
	// We can't guarantee tmux state, but the function must not panic
	_ = sessions
}

// What an iTerm2 pane runs is one program with one script: started as a program (no shell reads the line), it
// changes to the folder, sets what the launch asked for and keeps every argument whole.
func TestITermCommand_IsOneShellWithOneScript(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("/usr/bin/printf", "[%s]", "--setting-sources", "", "two words", "it's")
	line := iTermCommand(cmd, dir, "/bin/sh", "MARK=on ")
	// Split the line as iTerm2 does, into a program and its arguments, with no shell in between.
	out, err := exec.Command("/usr/bin/python3", "-c", // #nosec G204 -- the line under test
		"import shlex,subprocess,sys; a=shlex.split(sys.argv[1]); print(len(a)); sys.stdout.flush(); subprocess.run(a)", line).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != "3\n[--setting-sources][][two words][it's]" {
		t.Errorf("as a program: %q", got)
	}
	// The script runs in the folder and carries the launch's settings.
	probe := iTermCommand(exec.Command("/bin/sh", "-c", `printf '%s %s' "$MARK" "$(pwd -P)"`), dir, "/bin/sh", "MARK=on ")
	out, err = exec.Command("/bin/sh", "-c", probe).Output() // #nosec G204 -- the line under test
	real, _ := filepath.EvalSymlinks(dir)
	if err != nil || string(out) != "on "+real {
		t.Errorf("folder and settings: %q %v, want %q", out, err, "on "+real)
	}
}

// The command that runs the agent in this terminal: run for real, it keeps every argument whole and carries
// what the launch asked for.
func TestHereArgv(t *testing.T) {
	argv := HereArgv(exec.Command("/usr/bin/printf", "[%s]", "--setting-sources", "", "two words"), "/bin/sh", "MARK=on ")
	if len(argv) != 3 || argv[0] != "/bin/sh" || argv[1] != "-lc" {
		t.Fatalf("argv %q", argv)
	}
	out, err := exec.Command(argv[0], argv[1:]...).Output() // #nosec G204 -- the command under test
	if err != nil || string(out) != "[--setting-sources][][two words]" {
		t.Errorf("ran as %q, %v", out, err)
	}
	probe := HereArgv(exec.Command("/bin/sh", "-c", `printf %s "$MARK"`), "/bin/sh", "MARK=on ")
	if out, err := exec.Command(probe[0], probe[1:]...).Output(); err != nil || string(out) != "on" { // #nosec G204
		t.Errorf("settings: %q %v", out, err)
	}
}

// A launch in this terminal that cannot start says why and leaves the caller running.
func TestLaunch_HereThatCannotStart(t *testing.T) {
	if err := LaunchHere(exec.Command("true"), t.TempDir(), "/no/such/shell", ""); err == nil || !strings.Contains(err.Error(), "/no/such/shell") {
		t.Errorf("err %v", err)
	}
	if err := LaunchHere(exec.Command("true"), filepath.Join(t.TempDir(), "missing"), "/bin/sh", ""); err == nil {
		t.Error("no error for a folder that is not there")
	}
}

// Launch, which the dashboard and the TUI reach over their own requests, never hands its process away: "here"
// is not one of its session managers, so a server asked for it refuses and keeps running.
func TestLaunch_NeverHandsItsProcessAway(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	err := Launch(exec.Command("touch", marker), "claude", dir, "here", "/bin/sh", "") // #nosec G204
	if err == nil || !strings.Contains(err.Error(), "unsupported session manager") {
		t.Fatalf("err %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("the command ran")
	}
}
