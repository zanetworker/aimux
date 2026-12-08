package views

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/trace"
)

// countingParser returns one turn per non-empty line of the file and counts
// its calls, so tests can tell whether parsing ran and when.
func countingParser(calls *int32) TraceParser {
	return func(path string) ([]trace.Turn, error) {
		atomic.AddInt32(calls, 1)
		data, err := os.ReadFile(path) // #nosec G304 -- test file
		if err != nil {
			return nil, err
		}
		var turns []trace.Turn
		for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			turns = append(turns, trace.Turn{Number: i + 1, UserLines: []string{line}})
		}
		return turns, nil
	}
}

func writeTranscript(t *testing.T, dir, name string, lines int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	var b strings.Builder
	for i := 0; i < lines; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendLine(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- test file
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("more\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

// runLoad runs a load command and returns its message, failing when the
// command is missing or returns something else.
func runLoad(t *testing.T, cmd tea.Cmd) PreviewLoadedMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("no load command")
	}
	msg, ok := cmd().(PreviewLoadedMsg)
	if !ok {
		t.Fatalf("load command returned %T, want PreviewLoadedMsg", msg)
	}
	return msg
}

func TestPreviewSetAgent_ParsesOffTheCaller(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 3)
	p := NewPreviewPane()
	p.SetSize(120, 40)
	p.SetParser(countingParser(&calls))

	cmd := p.SetAgent(&agent.Agent{PID: 1, SessionFile: path})
	if n := atomic.LoadInt32(&calls); n != 0 {
		t.Fatalf("SetAgent parsed %d times itself; the parse belongs in the returned command", n)
	}
	if !strings.Contains(p.View(), "Loading") {
		t.Errorf("preview should say it is loading before the result arrives:\n%s", p.View())
	}
	msg := runLoad(t, cmd)
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("load command parsed %d times, want 1", n)
	}
	if !p.ApplyLoaded(msg) {
		t.Fatal("result for the selected agent was dropped")
	}
	if got := len(p.logsView.Turns()); got != 3 {
		t.Errorf("turns after load = %d, want 3", got)
	}
}

func TestPreviewApplyLoaded_DropsResultForAgentNoLongerSelected(t *testing.T) {
	var calls int32
	dir := t.TempDir()
	first := writeTranscript(t, dir, "a.jsonl", 2)
	second := writeTranscript(t, dir, "b.jsonl", 5)
	p := NewPreviewPane()
	p.SetParser(countingParser(&calls))

	cmd1 := p.SetAgent(&agent.Agent{PID: 1, SessionFile: first})
	cmd2 := p.SetAgent(&agent.Agent{PID: 2, SessionFile: second})
	stale := runLoad(t, cmd1)
	if p.ApplyLoaded(stale) {
		t.Fatal("a result for agent 1 was applied while agent 2 is selected")
	}
	if p.logsView != nil && len(p.logsView.Turns()) != 0 {
		t.Fatalf("stale result leaked %d turns into the preview", len(p.logsView.Turns()))
	}
	if !p.ApplyLoaded(runLoad(t, cmd2)) {
		t.Fatal("result for the selected agent was dropped")
	}
	if got := len(p.logsView.Turns()); got != 5 {
		t.Errorf("turns = %d, want 5", got)
	}

	// Coming back to agent 1 starts a new load; the old result still does not apply.
	cmd3 := p.SetAgent(&agent.Agent{PID: 1, SessionFile: first})
	if p.ApplyLoaded(stale) {
		t.Error("an older load's result was applied after reselecting its agent")
	}
	if !p.ApplyLoaded(runLoad(t, cmd3)) {
		t.Error("the new load's result was dropped")
	}
}

func TestPreviewReload_OnlyWhenFileChanged(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 2)
	p := NewPreviewPane()
	p.SetParser(countingParser(&calls))
	a := &agent.Agent{PID: 1, SessionFile: path}

	cmd := p.SetAgent(a)
	if p.Reload() != nil {
		t.Error("Reload started a second load while one is in flight")
	}
	p.ApplyLoaded(runLoad(t, cmd))

	if p.Reload() != nil {
		t.Error("Reload started a load although the file did not change")
	}
	appendLine(t, path)
	cmd = p.Reload()
	if cmd == nil {
		t.Fatal("Reload did not load an appended file")
	}
	p.ApplyLoaded(runLoad(t, cmd))
	if got := len(p.logsView.Turns()); got != 3 {
		t.Errorf("turns after reload = %d, want 3", got)
	}
	if p.Reload() != nil {
		t.Error("Reload loaded again with no further change")
	}
}

func TestPreviewReload_MissingFileStillReloads(t *testing.T) {
	// No file yet (a new session, OTEL fills in): nothing to compare, so
	// every refresh asks the parser.
	var calls int32
	p := NewPreviewPane()
	p.SetParser(func(string) ([]trace.Turn, error) {
		atomic.AddInt32(&calls, 1)
		return nil, nil
	})
	cmd := p.SetAgent(&agent.Agent{PID: 1, SessionFile: filepath.Join(t.TempDir(), "none.jsonl")})
	p.ApplyLoaded(runLoad(t, cmd))
	if p.Reload() == nil {
		t.Error("Reload skipped a session whose file does not exist yet")
	}
}

func TestPreviewSetAgent_SameAgentLoadsOnceParserArrives(t *testing.T) {
	// The first selected agent used to stay empty: a SetAgent before the
	// parser was set recorded the PID, and later calls returned early.
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 2)
	p := NewPreviewPane()
	a := &agent.Agent{PID: 7, SessionFile: path}
	if cmd := p.SetAgent(a); cmd != nil {
		t.Fatal("SetAgent without a parser returned a load")
	}
	var calls int32
	p.SetParser(countingParser(&calls))
	cmd := p.SetAgent(a)
	if cmd == nil {
		t.Fatal("same agent with a parser now: no load started")
	}
	p.ApplyLoaded(runLoad(t, cmd))
	if got := len(p.logsView.Turns()); got != 2 {
		t.Errorf("turns = %d, want 2", got)
	}
	if p.SetAgent(a) != nil {
		t.Error("an unchanged agent started another load")
	}
}

func TestPreviewSetAgent_SameAgentKeepsFreshHeader(t *testing.T) {
	p := NewPreviewPane()
	p.SetSize(120, 30)
	p.SetAgent(&agent.Agent{PID: 1, Name: "x", Status: agent.StatusIdle, Activity: "idle"})
	p.SetAgent(&agent.Agent{PID: 1, Name: "x", Status: agent.StatusActive, Activity: "working"})
	if out := p.renderHeader(); !strings.Contains(out, "working") {
		t.Errorf("header kept the old agent data after a refresh:\n%s", out)
	}
}

func TestPreviewSetAgent_NilClears(t *testing.T) {
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 1)
	var calls int32
	p := NewPreviewPane()
	p.SetParser(countingParser(&calls))
	cmd := p.SetAgent(&agent.Agent{PID: 1, SessionFile: path})
	if p.SetAgent(nil) != nil {
		t.Error("clearing the agent returned a load")
	}
	if p.ApplyLoaded(runLoad(t, cmd)) {
		t.Error("a result applied after the selection was cleared")
	}
}

func TestPreviewTailParser_StatsSayLastTurns(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 4)
	p := NewPreviewPane()
	p.SetSize(120, 40)
	p.SetTailParser(countingParser(&calls))
	p.ApplyLoaded(runLoad(t, p.SetAgent(&agent.Agent{PID: 1, SessionFile: path})))
	if out := p.View(); !strings.Contains(out, "last 4 turns") {
		t.Errorf("a tail-read preview should label its turn count as the last turns:\n%s", out)
	}
	p.SetParser(countingParser(&calls))
	p.ApplyLoaded(runLoad(t, p.SetAgent(&agent.Agent{PID: 2, SessionFile: path})))
	if out := p.View(); strings.Contains(out, "last 4 turns") || !strings.Contains(out, "4 turns") {
		t.Errorf("a whole-file preview should show the plain turn count:\n%s", out)
	}
}

func TestLogsViewReload_SkipsUnchangedFile(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 2)
	v := NewLogsView(1, path, countingParser(&calls))
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("constructor parsed %d times, want 1", n)
	}
	v.Reload()
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Errorf("Reload parsed an unchanged file again (calls=%d)", n)
	}
	// Same size, newer mtime: still a change.
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	v.Reload()
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Errorf("Reload ignored a new mtime (calls=%d)", n)
	}
	appendLine(t, path)
	v.Reload()
	if n := atomic.LoadInt32(&calls); n != 3 {
		t.Errorf("Reload ignored an appended line (calls=%d)", n)
	}
	if got := len(v.Turns()); got != 3 {
		t.Errorf("turns = %d, want 3", got)
	}
	// A new path always parses.
	other := writeTranscript(t, filepath.Dir(path), "b.jsonl", 2)
	v.SetFilePath(other)
	v.Reload()
	if n := atomic.LoadInt32(&calls); n != 4 {
		t.Errorf("Reload after SetFilePath did not parse (calls=%d)", n)
	}
}

func TestLogsViewReload_NoTurnsKeepsAsking(t *testing.T) {
	// An empty result may come from a parser that falls back to OTEL, whose
	// data grows without the file changing: keep asking.
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 1)
	v := NewLogsView(1, path, func(string) ([]trace.Turn, error) {
		atomic.AddInt32(&calls, 1)
		return nil, nil
	})
	v.Reload()
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Errorf("calls = %d, want 2", n)
	}
}

// A sandbox's session has no file on this machine and no process here: its trace is still loaded, by a parser
// that reads it from the sandbox, and two sandboxes are two rows though neither has a process id.
func TestPreview_ASandboxRowLoadsItsTraceWithoutALocalFile(t *testing.T) {
	asked := map[string]int{}
	var current string
	p := NewPreviewPane()
	p.SetSize(80, 30)
	setParser := func(sandbox string) {
		current = sandbox
		p.SetParser(func(string) ([]trace.Turn, error) {
			asked[sandbox]++
			return []trace.Turn{{Number: 1, UserLines: []string{"from " + sandbox}}}, nil
		})
	}
	load := func(a *agent.Agent) bool {
		setParser(a.SandboxName)
		cmd := p.SetAgent(a)
		if cmd == nil {
			return false
		}
		return p.ApplyLoaded(cmd().(PreviewLoadedMsg))
	}
	ops := &agent.Agent{Name: "ops-agent", SandboxName: "ops-agent", Location: "remote", WorkingDir: "/sandbox"}
	research := &agent.Agent{Name: "aimux-research", SandboxName: "aimux-research", Location: "remote", WorkingDir: "/sandbox"}
	if !load(ops) || asked["ops-agent"] != 1 || !strings.Contains(p.View(), "from ops-agent") || !strings.Contains(strings.SplitN(p.View(), "\n", 2)[0], "ops-agent") {
		t.Fatalf("the first sandbox: asked %v\n%s", asked, p.View())
	}
	// Moving to another sandbox is a change of row.
	if !load(research) || asked["aimux-research"] != 1 || !strings.Contains(p.View(), "from aimux-research") || strings.Contains(p.View(), "from ops-agent") {
		t.Fatalf("the second sandbox (parser for %s): asked %v\n%s", current, asked, p.View())
	}
	// The same row again is not parsed again by SetAgent; Reload is what refreshes it.
	if cmd := p.SetAgent(research); cmd != nil {
		t.Error("the same sandbox row was loaded again by SetAgent")
	}
	if cmd := p.Reload(); cmd == nil {
		t.Error("a sandbox's trace is not refreshed: its transcript grows where no local file shows it")
	}
	// A local session with no file still shows the placeholder.
	if cmd := p.SetAgent(&agent.Agent{Name: "new", PID: 7}); cmd != nil || !strings.Contains(p.View(), "No conversation data") {
		t.Errorf("a local row with no file: %v\n%s", cmd != nil, p.View())
	}
}

// TestPreviewView_TraceSizedBelowAWrappedHeader: the trace is sized to the
// rows the header left, so the pane is exactly its height and the newest turn,
// which the preview follows, is its last turn line.
func TestPreviewView_TraceSizedBelowAWrappedHeader(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 30)
	p := NewPreviewPane()
	p.SetDiffStatReader(func(string) (string, error) { return "", nil })
	p.SetSize(40, 30)
	p.SetParser(countingParser(&calls))
	a := &agent.Agent{PID: 1, Name: "api", SessionFile: path, PermissionMode: "default", TokensIn: 120000, TokensOut: 3000,
		ProviderName: "claude", Model: "claude-sonnet-4-6",
		SessionID:  "00000000-0000-4000-8000-000000000001",
		WorkingDir: "/src/a-deeply/nested/project/folder/whose/path/wraps/over/rows/too",
		GitBranch:  "feature/a-very-long-branch-name-that-wraps-over-several-rows-of-the-preview-pane-end"}
	if !p.ApplyLoaded(runLoad(t, p.SetAgent(a))) {
		t.Fatal("the load was not applied")
	}
	if rows := strings.Count(p.renderHeader(), "\n") + 1; rows <= headerRowsEstimate {
		t.Fatalf("the header takes %d rows; the test needs more than the %d-row estimate", rows, headerRowsEstimate)
	}
	lines := strings.Split(strings.TrimSuffix(ansi.Strip(p.View()), "\n"), "\n")
	if len(lines) > 30 {
		t.Errorf("the pane is %d rows, want at most its height 30", len(lines))
	}
	if !strings.Contains(strings.Join(lines, "\n"), "Turn 30") {
		t.Errorf("the newest turn (Turn 30) is not in the pane:\n%s", strings.Join(lines, "\n"))
	}
}

// TestLogsView_CompactUsesEveryRow: a compact trace (the preview's) has no
// footer, so all its rows hold the trace and the selected turn is among
// them: one row shows that turn, not the whole trace.
func TestLogsView_CompactUsesEveryRow(t *testing.T) {
	turns := make([]trace.Turn, 10)
	for i := range turns {
		turns[i] = trace.Turn{Number: i + 1, UserLines: []string{"q"}}
	}
	for _, height := range []int{1, 2, 5} {
		v := NewLogsView(0, "", nil)
		v.compact = true
		v.SetSize(40, height)
		v.SetTurns(turns)
		v.cursor = len(turns) - 1
		lines := strings.Split(strings.TrimSuffix(ansi.Strip(v.View()), "\n"), "\n")
		if len(lines) != height {
			t.Errorf("height %d: %d lines, want %d", height, len(lines), height)
		}
		if !strings.Contains(lines[len(lines)-1], "Turn 10") {
			t.Errorf("height %d: last line %q, want the selected turn (Turn 10)", height, lines[len(lines)-1])
		}
	}
}

// TestLogsView_FullScreenKeepsARowForTheStatusBar: outside compact mode the
// trace's rows and its status bar together are exactly its height.
func TestLogsView_FullScreenKeepsARowForTheStatusBar(t *testing.T) {
	turns := make([]trace.Turn, 10)
	for i := range turns {
		turns[i] = trace.Turn{Number: i + 1, UserLines: []string{"q"}}
	}
	for _, height := range []int{2, 5} {
		v := NewLogsView(0, "", nil)
		v.SetSize(40, height)
		v.SetTurns(turns)
		v.cursor = len(turns) - 1
		lines := strings.Split(ansi.Strip(v.View()), "\n")
		if len(lines) != height || !strings.Contains(lines[height-1], "Turn 10/10") {
			t.Errorf("height %d: %d lines ending %q, want %d with the status bar last", height, len(lines), lines[len(lines)-1], height)
		}
	}
}

// TestPreviewView_ShortPaneKeepsATraceRow: in a pane too short for the whole
// header, the header is cut so a trace row with the newest turn still shows.
func TestPreviewView_ShortPaneKeepsATraceRow(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 30)
	p := NewPreviewPane()
	p.SetDiffStatReader(func(string) (string, error) { return "", nil })
	p.SetSize(40, 8)
	p.SetParser(countingParser(&calls))
	a := &agent.Agent{PID: 1, Name: "api", SessionFile: path, ProviderName: "claude", Model: "claude-sonnet-4-6",
		PermissionMode: "default", TokensIn: 120000, TokensOut: 3000, SessionID: "00000000-0000-4000-8000-000000000001",
		WorkingDir: "/src/api",
		GitBranch:  "feature/a-very-long-branch-name-that-wraps-over-several-rows-of-the-preview-pane-end"}
	if !p.ApplyLoaded(runLoad(t, p.SetAgent(a))) {
		t.Fatal("the load was not applied")
	}
	if rows := strings.Count(p.renderHeader(), "\n") + 1; rows < 8 {
		t.Fatalf("the header takes %d rows; the test needs one that fills the 8-row pane", rows)
	}
	lines := strings.Split(strings.TrimSuffix(ansi.Strip(p.View()), "\n"), "\n")
	if len(lines) > 8 || !strings.Contains(lines[len(lines)-1], "Turn 30") {
		t.Errorf("%d rows ending %q; want at most 8, the newest turn last", len(lines), lines[len(lines)-1])
	}
}

// TestPreviewView_HeaderCapBoundary: a pane one row taller than the header
// keeps the whole header above one trace row; a pane exactly the header's
// height gives up the header's last row for the trace.
func TestPreviewView_HeaderCapBoundary(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 30)
	a := &agent.Agent{PID: 1, Name: "api", SessionFile: path, ProviderName: "claude", Model: "claude-sonnet-4-6",
		PermissionMode: "default", WorkingDir: "/src/api"}
	pane := func(height int) (header, view []string) {
		p := NewPreviewPane()
		p.SetDiffStatReader(func(string) (string, error) { return "", nil })
		p.SetSize(40, height)
		p.SetParser(countingParser(&calls))
		if !p.ApplyLoaded(runLoad(t, p.SetAgent(a))) {
			t.Fatal("the load was not applied")
		}
		return strings.Split(ansi.Strip(p.renderHeader()), "\n"), strings.Split(strings.TrimSuffix(ansi.Strip(p.View()), "\n"), "\n")
	}
	header, _ := pane(40)
	h := len(header)
	_, roomy := pane(h + 1)
	if len(roomy) != h+1 || !strings.HasSuffix(roomy[h-1], header[h-1]) || !strings.Contains(roomy[h], "Turn 30") {
		t.Errorf("height %d: %d rows, row %d %q; want the whole header and the newest turn below it", h+1, len(roomy), h, roomy[h-1])
	}
	_, tight := pane(h)
	if len(tight) != h || strings.HasSuffix(tight[h-2], header[h-1]) && header[h-1] != header[h-2] || !strings.Contains(tight[h-1], "Turn 30") {
		t.Errorf("height %d: %d rows ending %q; want the header's last row given up for the newest turn", h, len(tight), tight[len(tight)-1])
	}
}
