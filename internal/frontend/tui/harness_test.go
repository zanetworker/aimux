package tui

// The TUI test harness: the app NewApp builds, without its side effects, driven
// by messages and keys, its screen compared with golden files. Tests do not
// open a terminal and do not touch the owner's machine: HOME is a temp folder,
// tmux and the startup cache are left out (App.tmuxCleanup, App.cachePath),
// and nothing listens on a port (NewApp starts the telemetry receiver; newApp
// does not).
//
//	h := newHarness(t, 120, 30)
//	h.refresh(agent.Agent{...})       // one discovery refresh
//	h.press("j")                      // a key
//	h.golden("agents-two-sessions")   // compare with testdata/screens/<name>.golden
//
// go test ./internal/frontend/tui/ -run <Test> -update rewrites the golden files
// a test compares with; review the diff before committing it.

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/config"
	aimuxotel "github.com/zanetworker/aimux/internal/otel"
	"github.com/zanetworker/aimux/internal/subagent"
)

var updateGolden = flag.Bool("update", false, "rewrite the TUI golden screens instead of comparing with them")

type harness struct {
	t             *testing.T
	app           App
	home          string
	width, height int
	sent          []tea.Msg    // every message delivered, in order
	diffReads     atomic.Int32 // preview diff reads the harness's stub served
}

// newHarness builds the app as NewApp does, from the default config and an
// empty temp HOME, at the given terminal size.
func newHarness(t *testing.T, width, height int) *harness {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AIMUX_PROFILE_DIR", "") // the owner's profiles would show on the profiles screen
	// An empty PATH: no tool on the machine is found or run (the health checks
	// probe claude, codex and openshell by name), so screens show the same
	// "not installed" everywhere. A test that needs a tool puts it on PATH.
	t.Setenv("PATH", t.TempDir())
	cfg := config.Default()
	cfg.Notifications.Enabled = false // a status change would show a desktop alert
	cfg.Notifications.Bell = false    // and ring the terminal bell
	h := &harness{t: t, app: newApp(cfg, home, home, nil), home: home, width: width, height: height}
	// The preview reads git diff --stat of the selected folder; a screen must
	// not depend on whether a fixture path is a dirty checkout.
	h.app.previewPane.SetDiffStatReader(func(string) (string, error) { h.diffReads.Add(1); return "", nil })
	h.send(tea.WindowSizeMsg{Width: width, Height: height})
	return h
}

// send delivers one message and returns the command Update gave back. The
// harness never runs commands on its own: ticks would block, and a test that
// needs a command's result runs it and sends that (see h.run).
func (h *harness) send(msg tea.Msg) tea.Cmd {
	h.t.Helper()
	h.sent = append(h.sent, msg)
	m, cmd := h.app.Update(msg)
	h.app = m.(App)
	return cmd
}

// refresh delivers one discovery refresh with the given agents.
func (h *harness) refresh(agents ...agent.Agent) tea.Cmd {
	h.t.Helper()
	return h.send(instancesMsg(append([]agent.Agent(nil), agents...)))
}

// press delivers key presses (single characters, or names such as "enter",
// "esc", "tab", "down") and returns the commands they gave back, for settle.
func (h *harness) press(keys ...string) tea.Cmd {
	h.t.Helper()
	var cmds []tea.Cmd
	for _, k := range keys {
		cmds = append(cmds, h.send(keyOf(k)))
	}
	return tea.Batch(cmds...)
}

// settleDeadline bounds one settle: every command a key leads to must have
// returned by then, or the test fails rather than compare a half-loaded screen.
const settleDeadline = 10 * time.Second

// isTimer reports the messages of the app's timers. settle drops them: a
// refresh tick would run real process discovery, and nothing in a screen test
// waits for time to pass.
func isTimer(msg tea.Msg) bool {
	switch msg.(type) {
	case tickMsg, sessionFilePollMsg:
		return true
	}
	return false
}

// settle runs cmd and every command its results lead to, each in its own
// goroutine, sending each result back to the app, until all of them have
// returned. Timer messages are dropped, so a timer only delays settle by its
// interval. Commands can act on the machine (a key that kills a session
// returns the command that does it), so a test settles only after keys whose
// commands it knows: loads and reads.
func (h *harness) settle(cmd tea.Cmd) {
	h.t.Helper()
	results := make(chan tea.Msg)
	done := make(chan struct{})
	defer close(done)
	running := 0
	start := func(c tea.Cmd) {
		if c == nil {
			return
		}
		running++
		go func() {
			msg := c()
			select {
			case results <- msg:
			case <-done:
			}
		}()
	}
	start(cmd)
	deadline := time.After(settleDeadline)
	for running > 0 {
		select {
		case msg := <-results:
			running--
			switch m := msg.(type) {
			case nil:
			case tea.BatchMsg:
				for _, c := range m {
					start(c)
				}
			default:
				if !isTimer(m) {
					start(h.send(m))
				}
			}
		case <-deadline:
			h.t.Fatalf("settle: %d commands still running after %s", running, settleDeadline)
		}
	}
}

// command runs a :command, typed one character at a time, and returns the
// commands it gave back, for settle.
func (h *harness) command(name string) tea.Cmd {
	h.t.Helper()
	keys := []string{":"}
	for _, r := range name {
		keys = append(keys, string(r))
	}
	return h.press(append(keys, "enter")...)
}

func keyOf(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// addSubagents records telemetry for a session that ran the given subagent
// types, one second apart from start.
func (h *harness) addSubagents(sessionID string, start time.Time, types ...string) {
	h.app.otelStore.Add(&aimuxotel.Span{TraceID: "t-" + sessionID, SpanID: "root-" + sessionID, Start: start,
		Attrs: map[string]any{"gen_ai.conversation.id": sessionID}})
	for i, typ := range types {
		h.app.otelStore.Add(&aimuxotel.Span{TraceID: "t-" + sessionID, SpanID: sessionID + "-" + typ,
			Start:    start.Add(time.Duration(i+1) * time.Second),
			Attrs:    map[string]any{"gen_ai.conversation.id": sessionID},
			Subagent: subagent.Info{ID: sessionID + "-" + typ, Type: typ}})
	}
}

// screen is what the terminal shows. Bubble Tea's renderer draws only the
// last height lines of View and cuts each line to the width
// (standard_renderer.go), so the harness does the same; then colours and
// trailing spaces go, so a golden file is plain, diffable text.
func (h *harness) screen() string {
	return clip(h.app.View(), h.width, h.height)
}

// clip applies the renderer's rules to a view: the last height lines, each
// cut to width, then without colours and trailing spaces.
func clip(view string, width, height int) string {
	lines := strings.Split(view, "\n")
	if height > 0 && len(lines) > height { // the renderer guards on a known size
		lines = lines[len(lines)-height:]
	}
	for i, l := range lines {
		if width > 0 {
			l = ansi.Truncate(l, width, "")
		}
		lines[i] = strings.TrimRight(ansi.Strip(l), " ")
	}
	return strings.Join(lines, "\n")
}

// overflow reports how View's raw output exceeds the terminal: lines beyond
// the height (the renderer drops them from the top) and the widest line. A
// screen test asserts there is none, since the owner would never see them.
func (h *harness) overflow() (extraLines, widest int) {
	lines := strings.Split(h.app.View(), "\n")
	for _, l := range lines {
		widest = max(widest, ansi.StringWidth(l))
	}
	return max(0, len(lines)-h.height), widest
}

// golden compares the screen with testdata/screens/<name>.golden, or writes it
// with -update. A missing golden file fails: a new screen is accepted only by
// running -update and committing the file.
func (h *harness) golden(name string) {
	h.t.Helper()
	// x/ansi reads RUNEWIDTH_EASTASIAN once at start; in that mode box
	// borders measure two cells and every screen lays out differently.
	if ea, err := strconv.ParseBool(os.Getenv("RUNEWIDTH_EASTASIAN")); err == nil && ea {
		h.t.Skip("golden screens are recorded with RUNEWIDTH_EASTASIAN unset")
	}
	path := filepath.Join("testdata", "screens", name+".golden")
	got := goldenText(h.screen())
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			h.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			h.t.Fatal(err)
		}
		return
	}
	if problem := compareGolden(path, got); problem != "" {
		h.t.Error(problem)
	}
}

// goldenText is a screen as a golden file holds it: ending in exactly one
// newline, trailing blank lines dropped (pre-commit's end-of-file fixer
// rewrites a file that ends otherwise, and blank lines at the bottom show
// nothing).
func goldenText(screen string) string {
	return strings.TrimRight(screen, "\n") + "\n"
}

// compareGolden returns "" when the file at path holds exactly got, and
// otherwise what is wrong: no such file, or the lines that differ.
func compareGolden(path, got string) string {
	want, err := os.ReadFile(path) // #nosec G304 -- a golden file under testdata, named by the test
	if err != nil {
		return "no golden screen " + path + " (run the test with -update to create it): " + err.Error()
	}
	if got != string(want) {
		return "screen differs from " + path + " (run with -update if the change is intended)\n" + lineDiff(string(want), got)
	}
	return ""
}

// lineDiff lists the lines that differ, numbered, want above got.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	var b strings.Builder
	for i := 0; i < max(len(w), len(g)); i++ {
		wl, gl := "(no line)", "(no line)"
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			b.WriteString("line " + strconv.Itoa(i+1) + "\n  want: " + wl + "\n  got:  " + gl + "\n")
		}
	}
	return b.String()
}

func TestCompareGolden(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.golden")
	if p := compareGolden(path, "a"); !strings.Contains(p, "no golden screen") {
		t.Errorf("missing file: got %q, want a 'no golden screen' failure", p)
	}
	if err := os.WriteFile(path, []byte("one\ntwo\nthree"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p := compareGolden(path, "one\ntwo\nthree"); p != "" {
		t.Errorf("same screen: got %q, want no problem", p)
	}
	p := compareGolden(path, "one\nTWO\nthree\nfour")
	for _, want := range []string{"line 2", "want: two", "got:  TWO", "line 4", "got:  four"} {
		if !strings.Contains(p, want) {
			t.Errorf("changed screen: %q lacks %q", p, want)
		}
	}
	if strings.Contains(p, "line 1") || strings.Contains(p, "line 3") {
		t.Errorf("changed screen lists unchanged lines: %q", p)
	}
}

func TestClip_AppliesTheRenderersRules(t *testing.T) {
	red := "\x1b[31m"
	reset := "\x1b[0m"
	view := strings.Join([]string{
		"header dropped",
		red + "0123456789ABC" + reset, // 13 wide, coloured
		"short   ",                    // trailing spaces
		"last",
	}, "\n")

	got := clip(view, 10, 3)
	want := "0123456789\nshort\nlast"
	if got != want {
		t.Errorf("clip = %q, want %q", got, want)
	}
	if got := clip("a\nb", 10, 3); got != "a\nb" {
		t.Errorf("a view shorter than the height: clip = %q, want it unchanged", got)
	}
	if got := clip("exactly10!", 10, 1); got != "exactly10!" {
		t.Errorf("a line exactly the width: clip = %q, want it whole", got)
	}
}

func TestSettle_DeliversChainsAndDropsTimers(t *testing.T) {
	h := newHarness(t, 120, 30)
	agentsArrive := func() tea.Msg {
		return instancesMsg{{PID: 7, Name: "late", WorkingDir: "/x/late", Status: agent.StatusIdle}}
	}
	timer := tea.Tick(50*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
	poll := tea.Tick(10*time.Millisecond, func(time.Time) tea.Msg { return sessionFilePollMsg{} })
	nested := func() tea.Msg { return tea.BatchMsg{agentsArrive, timer} }

	h.settle(tea.Batch(nested, poll))

	if !strings.Contains(h.screen(), "late") {
		t.Errorf("the agent from a nested command is not on screen:\n%s", h.screen())
	}
	for _, m := range h.sent {
		if isTimer(m) {
			t.Errorf("settle delivered the timer message %T", m)
		}
	}
	if !isTimer(tickMsg(time.Now())) || !isTimer(sessionFilePollMsg{}) || isTimer(instancesMsg(nil)) {
		t.Error("isTimer does not tell the app's timers from other messages")
	}
}

func TestClip_UnknownSizeKeepsTheFrame(t *testing.T) {
	// Before the first WindowSizeMsg the renderer clips nothing (it guards on
	// positive sizes), so the startup frame is shown whole.
	if got := clip("Loading...", 0, 0); got != "Loading..." {
		t.Errorf("clip at 0x0 = %q, want the frame unchanged", got)
	}
}

func TestLineDiff_ShowsAMissingLine(t *testing.T) {
	d := lineDiff("a\nb\n", "a\nb")
	if !strings.Contains(d, "line 3") || !strings.Contains(d, "(no line)") {
		t.Errorf("lineDiff of a dropped final line = %q, want line 3 marked as missing", d)
	}
}

func TestHarness_NoNotificationsOrGitReads(t *testing.T) {
	h := newHarness(t, 120, 30)
	if h.app.cfg.Notifications.Enabled || h.app.cfg.Notifications.Bell {
		t.Errorf("notifications %+v: a status change in a test would ring the bell or show a desktop alert", h.app.cfg.Notifications)
	}
	h.refresh(agent.Agent{PID: 1, Name: "here", WorkingDir: "/x/here", Status: agent.StatusIdle})
	if _, err := exec.LookPath("sh"); err == nil {
		t.Error("the harness's PATH finds sh; a screen could depend on the machine's tools")
	}
	// The preview's diff read goes to the harness's stub, not to git.
	waitFor(t, "the preview's diff read served by the harness stub", func() bool { return h.diffReads.Load() > 0 })
}

func TestGoldenText_EndsWithOneNewline(t *testing.T) {
	for in, want := range map[string]string{
		"a\nb":       "a\nb\n",
		"a\nb\n":     "a\nb\n",
		"a\nb\n\n\n": "a\nb\n",
		"":           "\n",
	} {
		if got := goldenText(in); got != want {
			t.Errorf("goldenText(%q) = %q, want %q", in, got, want)
		}
	}
}
