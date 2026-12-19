package decide

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// Label records the person's verdict on a decision's answer: one line with
// the id, the label and the extra fields, never state text. An unknown id,
// or a label other than up or down, writes nothing.
func TestLog_Label(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decisions.jsonl")
	l := &Log{Path: path}
	d := &Decider{Name: "t", Backends: []Backend{&fakeBackend{a: ans("page", 0.9, map[string]float64{"page": 1})}}, Threshold: 0.25, Timeout: time.Second, Usage: noUsage, Log: l}
	a := d.Ask(context.Background(), Request{State: "s", Question: testQuestion})
	if err := l.Label(a.ID, "down", map[string]any{"client": "wingman", "label": "ignored"}); err != nil {
		t.Fatal(err)
	}
	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("lines %d", len(lines))
	}
	if got := lines[1]; got["id"] != a.ID || got["label"] != "down" || got["client"] != "wingman" || got["time"] == nil || got["feedback"] != nil {
		t.Fatalf("label line %v", got)
	}
	if err := l.Label("dec_unknown", "up", nil); !errors.Is(err, ErrUnknownDecision) {
		t.Fatalf("unknown id: %v", err)
	}
	if err := l.Label(a.ID, "meh", nil); !errors.Is(err, ErrBadLabel) {
		t.Fatalf("bad label: %v", err)
	}
	if n := len(readLines(t, path)); n != 2 {
		t.Fatalf("a refused label wrote a line: %d", n)
	}
}
