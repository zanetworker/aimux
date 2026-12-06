package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestMain points every test at a tmux socket folder of its own, so no test
// can reach the owner's tmux server (a test that forgot privateTmux used to
// start a session there).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("/tmp", "tckm")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.Setenv("TMUX_TMPDIR", dir)
	_ = os.Unsetenv("TMUX")
	code := m.Run()
	_ = exec.Command("tmux", "kill-server").Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestUnmet_ListsWhatTheScreenLacks(t *testing.T) {
	screen := "Agents 4\n  payments-api\n  Agents > Logs"
	s := step{name: "s", want: []string{"Agents 4", "docs"}, gone: []string{"Agents > Logs", "SESSION:"}}

	got := unmet(screen, s)
	want := []string{`missing "docs"`, `still shown "Agents > Logs"`}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("unmet = %q, want %q", got, want)
	}
	if got := unmet("Agents 4 docs", s); len(got) != 0 {
		t.Errorf("a screen meeting the step: unmet = %q, want none", got)
	}
	if got := unmet("", step{}); len(got) != 0 {
		t.Errorf("a step with no conditions: unmet = %q, want none", got)
	}
}

// privateTmux points tmux at a server of the test's own and stops it after.
func privateTmux(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	dir, err := os.MkdirTemp("/tmp", "tck")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-server").Run(); _ = os.RemoveAll(dir) })
	return dir
}

// keyProgram reads single keys like a TUI: it echoes the first, then exits
// with status 0 on q and 4 on anything else.
const keyProgram = `bash -c 'read -rsn1 a; echo "key:$a"; read -rsn1 b; [ "$b" = q ] && exit 0; exit 4'`

func TestWalk_StepsThenQuit(t *testing.T) {
	dir := privateTmux(t)
	err := walk(dir, keyProgram, []step{{name: "first key", keys: []string{"x"}, want: []string{"key:x"}}}, 5*time.Second)
	if err != nil {
		t.Fatalf("walk = %v, want nil", err)
	}
}

func TestWalk_UnmetStepFails(t *testing.T) {
	dir := privateTmux(t)
	err := walk(dir, keyProgram, []step{{name: "wrong", keys: []string{"x"}, want: []string{"key:y"}}}, 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), `step "wrong"`) || !strings.Contains(err.Error(), `missing "key:y"`) {
		t.Errorf("walk = %v, want the unmet step named", err)
	}
}

func TestWalk_NonZeroExitAfterQFails(t *testing.T) {
	dir := privateTmux(t)
	quitsBadly := `bash -c 'read -rsn1 b; exit 4'`
	err := walk(dir, quitsBadly, nil, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "exited with status 4") {
		t.Errorf("walk = %v, want the exit status reported", err)
	}
}

func TestWalk_ProgramThatNeverExitsFails(t *testing.T) {
	dir := privateTmux(t)
	err := walk(dir, `bash -c 'sleep 30'`, nil, 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "still running") {
		t.Errorf("walk = %v, want 'still running'", err)
	}
}

func TestWalk_TmuxThatCannotStartFails(t *testing.T) {
	// No tmux on PATH, so none starts. (A bad TMUX_TMPDIR is no way to make it
	// fail: tmux then falls back to the default socket, the owner's server.)
	t.Setenv("PATH", t.TempDir())
	err := walk("/tmp", "true", nil, time.Second)
	if err == nil || !strings.Contains(err.Error(), "start") {
		t.Errorf("walk with tmux unable to start = %v, want the start error", err)
	}
}

func TestExitCode(t *testing.T) {
	var out bytes.Buffer
	if code := exitCode(nil, &out); code != 0 || out.Len() != 0 {
		t.Errorf("exitCode(nil) = %d, wrote %q; want 0 and nothing", code, out.String())
	}
	if code := exitCode(errors.New("step x"), &out); code != 1 || !strings.Contains(out.String(), "FAIL: step x") {
		t.Errorf("exitCode(err) = %d, wrote %q; want 1 and the failure", code, out.String())
	}
}

func TestPane_ReadsScreenAndSendsKeys(t *testing.T) {
	dir := privateTmux(t)
	p, err := startPane(80, 10, dir, keyProgram)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.run(step{name: "echo", keys: []string{"z"}, want: []string{"key:z"}}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := p.run(step{name: "never", want: []string{"not on screen"}}, 300*time.Millisecond); err == nil ||
		!strings.Contains(err.Error(), "key:z") {
		t.Errorf("an unmet step: err = %v, want the screen in the error", err)
	}
}

// TestPane_CaptureFailureIsReported: when the pane is gone, a step fails on
// the capture error instead of waiting out the deadline on an empty screen,
// and a step with only gone conditions does not pass unread.
func TestPane_CaptureFailureIsReported(t *testing.T) {
	dir := privateTmux(t)
	p, err := startPane(80, 10, dir, keyProgram)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmux("kill-session", "-t", p.target); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = p.run(step{name: "gone only", gone: []string{"anything"}}, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "capture") {
		t.Errorf("run on a killed pane = %v, want a capture error", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("run took %s on a killed pane; it should fail at the first capture", time.Since(start))
	}
}
