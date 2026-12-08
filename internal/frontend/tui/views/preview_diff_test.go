package views

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
)

func (p *PreviewPane) diffStatNow() string {
	p.diffMu.Lock()
	defer p.diffMu.Unlock()
	return p.diffStat
}

// diffReadsHandled counts the diff reads whose result the pane has handled
// (kept or dropped), so a test waits for the handling, not for time.
func diffReadsHandled(t *testing.T) <-chan struct{} {
	t.Helper()
	handled := make(chan struct{}, 16)
	afterDiffRead = func() { handled <- struct{}{} }
	t.Cleanup(func() { afterDiffRead = nil })
	return handled
}

func waitHandled(t *testing.T, handled <-chan struct{}, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case <-handled:
		case <-time.After(5 * time.Second):
			t.Fatalf("diff read %d of %d never handled", i+1, n)
		}
	}
}

// TestSetAgent_StaleDiffDoesNotLand: moving from A to B while A's git diff is
// still running must not show A's diff for B when it finally returns.
func TestSetAgent_StaleDiffDoesNotLand(t *testing.T) {
	handled := diffReadsHandled(t)
	p := NewPreviewPane()
	releaseA := make(chan struct{})
	p.SetDiffStatReader(func(dir string) (string, error) {
		if dir == "/x/a" {
			<-releaseA
			return "a.go | 3 +++", nil
		}
		return "b.go | 1 +", nil
	})

	p.SetAgent(&agent.Agent{PID: 1, Name: "a", WorkingDir: "/x/a"})
	p.SetAgent(&agent.Agent{PID: 2, Name: "b", WorkingDir: "/x/b"})
	waitHandled(t, handled, 1) // b's
	close(releaseA)
	waitHandled(t, handled, 1) // a's, late

	if got := p.diffStatNow(); got != "b.go | 1 +" {
		t.Errorf("diff for b = %q, want b's own; a's late result landed", got)
	}
}

// TestSetAgent_NoSelectionDropsAPendingDiff: when the last agent goes while its
// diff read is running, the read's result must not show under no selection.
func TestSetAgent_NoSelectionDropsAPendingDiff(t *testing.T) {
	handled := diffReadsHandled(t)
	p := NewPreviewPane()
	release := make(chan struct{})
	p.SetDiffStatReader(func(string) (string, error) { <-release; return "a.go | 3 +++", nil })

	p.SetAgent(&agent.Agent{PID: 1, Name: "a", WorkingDir: "/x/a"})
	p.SetAgent(nil)
	close(release)
	waitHandled(t, handled, 1)

	if got := p.diffStatNow(); got != "" {
		t.Errorf("diff with no selection = %q, want none", got)
	}
}

// TestSetAgent_DefaultReaderReadsTheCheckout: with no reader set, the pane runs
// git diff --stat in the agent's folder (a real dirty checkout here).
func TestSetAgent_DefaultReaderReadsTheCheckout(t *testing.T) {
	handled := diffReadsHandled(t)
	repo := dirtyRepo(t)
	p := NewPreviewPane()

	p.SetAgent(&agent.Agent{PID: 1, Name: "a", WorkingDir: repo})
	waitHandled(t, handled, 1)

	if got := p.diffStatNow(); !strings.Contains(got, "changed.txt") {
		t.Errorf("diff stat = %q, want it to name changed.txt", got)
	}
}

func TestSetAgent_NoDiffReadForKubernetes(t *testing.T) {
	p := NewPreviewPane()
	asked := make(chan string, 1)
	p.SetDiffStatReader(func(dir string) (string, error) { asked <- dir; return "", nil })

	p.SetAgent(&agent.Agent{PID: 2, Name: "pod", WorkingDir: "k8s://ns/pod"})
	p.SetAgent(&agent.Agent{PID: 1, Name: "a", WorkingDir: "/x/a"})
	if dir := <-asked; dir != "/x/a" {
		t.Errorf("first diff read was for %q, want /x/a: the Kubernetes agent has no local folder", dir)
	}
}

// dirtyRepo is a git repository with a committed file changed since. The
// caller's GIT_* variables are unset for the test (they would point git, the
// fixture's and the pane's, at another repository or index), and the
// fixture's commit runs no git hooks.
func dirtyRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, value) // restores it after the test
			_ = os.Unsetenv(name)
		}
	}
	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git argv in a temp repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "changed.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "changed.txt")
	git("commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "changed.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestCloseDiff_ClosesWhateverIsOpenAndOpensNothing: CloseDiff shuts the file
// picker or a file's diff, and with nothing open it opens nothing.
func TestCloseDiff_ClosesWhateverIsOpenAndOpensNothing(t *testing.T) {
	p := NewPreviewPane()
	p.diffPickerMode = true
	p.CloseDiff()
	if p.IsDiffPickerMode() {
		t.Error("the picker is still open")
	}
	p.diffExpanded, p.diffPickerMode = true, true
	p.CloseDiff()
	if p.IsDiffExpanded() || p.IsDiffPickerMode() {
		t.Error("the file diff is still open")
	}
	p.SetDiffStatReader(func(string) (string, error) { return "", nil })
	p.SetAgent(&agent.Agent{PID: 1, Name: "a", WorkingDir: dirtyRepo(t)})
	p.CloseDiff()
	if p.IsDiffPickerMode() || p.IsDiffExpanded() {
		t.Error("CloseDiff with nothing open opened the diff of a dirty checkout")
	}
}

// TestPreviewHeader_TokenCountsFitThePane: the input and output token counts
// share a line when it fits the header's width (the pane less 3), even exactly,
// and go on a line each when it does not.
func TestPreviewHeader_TokenCountsFitThePane(t *testing.T) {
	a := &agent.Agent{PID: 1, Name: "api", TokensIn: 120000, TokensOut: 3000}
	oneLine := lipgloss.Width(renderTokenBar("IN ", a.TokensIn, 200000, 10) + "    " + renderTokenBar("OUT", a.TokensOut, 200000, 10))
	for _, tc := range []struct {
		width    int
		sameLine bool
	}{{oneLine + 3, true}, {oneLine + 2, false}} {
		p := NewPreviewPane()
		p.SetDiffStatReader(func(string) (string, error) { return "", nil })
		p.SetSize(tc.width, 30)
		p.SetAgent(a)
		var inLine string
		for _, l := range strings.Split(ansi.Strip(p.renderHeader()), "\n") {
			if strings.Contains(l, "120.0K") {
				inLine = l
			}
		}
		if inLine == "" {
			t.Fatalf("width %d: no input count in the header", tc.width)
		}
		if got := strings.Contains(inLine, "3.0K"); got != tc.sameLine {
			t.Errorf("width %d: counts on one line = %v, want %v (%q)", tc.width, got, tc.sameLine, inLine)
		}
	}
}
