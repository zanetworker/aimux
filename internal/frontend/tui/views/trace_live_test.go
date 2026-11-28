package views

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/trace"
)

// liveParser stands for a parser that fell back to OTEL: its turns grow
// with each call while the file stays the same.
func liveParser(calls *int32) TraceParser {
	return func(string) ([]trace.Turn, error) {
		n := int(atomic.AddInt32(calls, 1))
		turns := make([]trace.Turn, n)
		for i := range turns {
			turns[i] = trace.Turn{Number: i + 1, UserLines: []string{fmt.Sprintf("span %d", i)}}
		}
		return turns, ErrLiveTrace
	}
}

func TestLogsViewReload_LiveTurnsReloadDespiteUnchangedFile(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 1)
	v := NewLogsView(1, path, liveParser(&calls))
	if got := len(v.Turns()); got != 1 {
		t.Fatalf("live turns not shown: %d, want 1", got)
	}
	v.Reload()
	v.Reload()
	if n := atomic.LoadInt32(&calls); n != 3 {
		t.Errorf("parser calls = %d, want 3: live turns must not be cached against the file", n)
	}
	if got := len(v.Turns()); got != 3 {
		t.Errorf("turns = %d, want the latest 3", got)
	}
}

func TestPreview_LiveTurnsReloadDespiteUnchangedFile(t *testing.T) {
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 1)
	p := NewPreviewPane()
	p.SetParser(liveParser(&calls))
	if !p.ApplyLoaded(runLoad(t, p.SetAgent(&agent.Agent{PID: 1, SessionFile: path}))) {
		t.Fatal("live result dropped")
	}
	if got := len(p.logsView.Turns()); got != 1 {
		t.Fatalf("live turns not shown: %d", got)
	}
	cmd := p.Reload()
	if cmd == nil {
		t.Fatal("Reload skipped live turns because the file did not change")
	}
	p.ApplyLoaded(runLoad(t, cmd))
	if got := len(p.logsView.Turns()); got != 2 {
		t.Errorf("turns = %d, want the latest 2", got)
	}
}

// The trace view can be put on the turn a moment falls in, as when the owner comes from a call in the Timeline.
func TestLogsView_SelectTurnAt(t *testing.T) {
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	v := NewLogsView(0, "", nil)
	v.SetSize(120, 30)
	v.SetTurns([]trace.Turn{
		{Number: 1, Timestamp: base, UserLines: []string{"first question"}},
		{Number: 2, Timestamp: base.Add(10 * time.Minute), UserLines: []string{"second question"}},
		{Number: 3, Timestamp: base.Add(30 * time.Minute), UserLines: []string{"third question"}},
	})
	if !v.SelectTurnAt(base.Add(12*time.Minute)) || v.cursor != 1 {
		t.Fatalf("cursor %d, want the second turn", v.cursor)
	}
	if !v.SelectTurnAt(base.Add(2*time.Hour)) || v.cursor != 2 {
		t.Errorf("cursor %d, want the last turn", v.cursor)
	}
	empty := NewLogsView(0, "", nil)
	if empty.SelectTurnAt(base) {
		t.Error("a trace with no turns reported a turn selected")
	}
}
