package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
	"github.com/zanetworker/aimux/internal/terminal"
)

// Whatever reaches the frame, from any view or the status bar, cannot act on the terminal.
func TestView_FrameCannotDriveTheTerminal(t *testing.T) {
	app := NewApp()
	app.width, app.height = 120, 30
	app.statusHint = "failed: \x1b]0;owned\x07 \x1b]52;c;aGk=\x07 \x1b[2J done"
	out := app.View()
	for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J"} {
		if strings.Contains(out, bad) {
			t.Errorf("frame carries %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "done") {
		t.Errorf("the status text itself was lost: %q", out)
	}
}

// The live session pane draws another program's terminal: it is passed through as rendered, so its
// hyperlinks stay clickable.
func TestView_SessionPaneKeepsItsHyperlinks(t *testing.T) {
	backend, err := terminal.NewSessionCommand("test", []string{"sleep", "30"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = backend.Close() }()
	sv := views.NewSessionView()
	hostileAgent := &agent.Agent{Name: "s\x1b]0;owned\x07", WorkingDir: "/p/proj\x1b]0;owned\x07", PID: 1}
	if _, err := sv.Open(hostileAgent, backend); err != nil {
		t.Fatal(err)
	}
	sv.SetSize(80, 24)
	sv.HandleOutput([]byte("\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\"))
	time.Sleep(50 * time.Millisecond)
	app := NewApp()
	app.width, app.height = 80, 24
	app.zoomed, app.sessionView = true, sv
	out := app.View()
	if !strings.Contains(out, "\x1b]8;;https://example.com") {
		t.Errorf("session pane lost its hyperlink: %q", out)
	}
	// The header and status bar around the terminal are aimux's, drawn from the agent: filtered.
	if strings.Contains(out, "\x1b]0;owned") {
		t.Errorf("the session pane's own header or status bar carries a title change: %q", out)
	}
}

// In split view the trace half, the session header aimux draws and the status bar are filtered; the
// session half passes through.
func TestView_SplitFiltersAimuxsPartsOnly(t *testing.T) {
	backend, err := terminal.NewSessionCommand("test", []string{"sleep", "30"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = backend.Close() }()
	sv := views.NewSessionView()
	if _, err := sv.Open(&agent.Agent{Name: "s", WorkingDir: "/p/proj\x1b]0;owned\x07", PID: 1}, backend); err != nil {
		t.Fatal(err)
	}
	sv.HandleOutput([]byte("\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\"))
	app := NewApp()
	app.width, app.height = 160, 30
	app.zoomed, app.splitMode, app.sessionView = true, true, sv
	app.statusHint = "failed \x1b[2J\x1b]52;c;aGk=\x07"
	out := app.View()
	if !strings.Contains(out, "\x1b]8;;https://example.com") {
		t.Errorf("session half lost its hyperlink")
	}
	for _, bad := range []string{"\x1b[2J", "\x1b]52", "\x1b]0;owned"} {
		if strings.Contains(out, bad) {
			t.Errorf("split frame carries %q from aimux's own parts", bad)
		}
	}
}
