package otel

import (
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/subagent"
)

// addSubagentSpans puts a root span for session s1 and one child span per
// subagent, started at the given offsets from base.
func addSubagentSpans(ss *SpanStore, base time.Time, subs map[string]time.Duration) {
	ss.Add(&Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	for id, off := range subs {
		ss.Add(&Span{TraceID: "t", SpanID: "span-" + id, Start: base.Add(off),
			Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
			Subagent: subagent.Info{ID: id, Type: "type-" + id}})
	}
}

func TestSubagentsBySession_OrderedByFirstSeen(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ss := NewSpanStore()
	// IDs in the opposite order of their start times, so neither map order
	// nor ID order can pass by accident.
	addSubagentSpans(ss, base, map[string]time.Duration{
		"d": 1 * time.Second, "c": 2 * time.Second, "b": 3 * time.Second, "a": 4 * time.Second,
	})
	// A later span of "d" must not move it: order is by first span.
	ss.Add(&Span{TraceID: "t", SpanID: "span-d2", Start: base.Add(10 * time.Second),
		Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
		Subagent: subagent.Info{ID: "d", Type: "type-d"}})

	want := []string{"d", "c", "b", "a"}
	for run := 0; run < 50; run++ {
		got := ss.SubagentsBySession("s1")
		if len(got) != len(want) {
			t.Fatalf("run %d: got %d subagents, want %d", run, len(got), len(want))
		}
		for i := range want {
			if got[i].ID != want[i] {
				t.Fatalf("run %d: order %v, want %v", run, ids(got), want)
			}
		}
	}
}

func TestSubagentsBySession_SameStartOrderedByID(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ss := NewSpanStore()
	addSubagentSpans(ss, base, map[string]time.Duration{"y": time.Second, "x": time.Second, "z": time.Second})
	for run := 0; run < 50; run++ {
		if got := ids(ss.SubagentsBySession("s1")); got[0] != "x" || got[1] != "y" || got[2] != "z" {
			t.Fatalf("run %d: order %v, want [x y z]", run, got)
		}
	}
}

func TestSubagentsBySession_UnknownSessionIsNil(t *testing.T) {
	if got := NewSpanStore().SubagentsBySession("nope"); got != nil {
		t.Errorf("got %v, want nil", got)
	}
}

func ids(infos []subagent.Info) []string {
	out := make([]string, len(infos))
	for i, in := range infos {
		out[i] = in.ID
	}
	return out
}

func TestSubagentsBySession_LaterSpanFillsMissingType(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ss := NewSpanStore()
	ss.Add(&Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	ss.Add(&Span{TraceID: "t", SpanID: "early", Start: base.Add(time.Second),
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}, Subagent: subagent.Info{ID: "a"}})
	ss.Add(&Span{TraceID: "t", SpanID: "late", Start: base.Add(5 * time.Second),
		Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
		Subagent: subagent.Info{ID: "a", Type: "Explore", ParentID: "main"}})
	ss.Add(&Span{TraceID: "t", SpanID: "b", Start: base.Add(3 * time.Second),
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}, Subagent: subagent.Info{ID: "b", Type: "Plan"}})

	got := ss.SubagentsBySession("s1")
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("order %v, want [a b] (a first seen earlier)", ids(got))
	}
	if got[0].Type != "Explore" || got[0].ParentID != "main" {
		t.Errorf("a = %+v, want Type Explore and ParentID main from the later span", got[0])
	}
}

func TestSubagentsBySession_EarlierSpanArrivingLateWins(t *testing.T) {
	// Telemetry batches can arrive out of order: a's later span is stored
	// first. a still sorts by its earliest span, and that span's type wins.
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ss := NewSpanStore()
	ss.Add(&Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	ss.Add(&Span{TraceID: "t", SpanID: "a-late", Start: base.Add(9 * time.Second),
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}, Subagent: subagent.Info{ID: "a", Type: "Explore"}})
	ss.Add(&Span{TraceID: "t", SpanID: "b", Start: base.Add(5 * time.Second),
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}, Subagent: subagent.Info{ID: "b", Type: "Plan"}})
	ss.Add(&Span{TraceID: "t", SpanID: "a-early", Start: base.Add(1 * time.Second),
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}, Subagent: subagent.Info{ID: "a", Type: "Review"}})

	got := ss.SubagentsBySession("s1")
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("order %v, want [a b]: a's earliest span is at +1s", ids(got))
	}
	if got[0].Type != "Review" {
		t.Errorf("a.Type = %q, want Review (from its earliest span)", got[0].Type)
	}
}

func TestSubagentsBySession_EachFieldFromItsEarliestSpan(t *testing.T) {
	// Spans at +1s (no type), +3s (Plan) and +2s (Explore) arrive in that
	// order. The type from the earliest span that has one is Explore,
	// whatever order the batches came in.
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ss := NewSpanStore()
	ss.Add(&Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	add := func(span string, at time.Duration, info subagent.Info) {
		ss.Add(&Span{TraceID: "t", SpanID: span, Start: base.Add(at),
			Attrs: map[string]any{"gen_ai.conversation.id": "s1"}, Subagent: info})
	}
	add("t1", 1*time.Second, subagent.Info{ID: "a"})
	add("t3", 3*time.Second, subagent.Info{ID: "a", Type: "Plan", ParentID: "p3"})
	add("t2", 2*time.Second, subagent.Info{ID: "a", Type: "Explore", ParentID: "p2"})

	got := ss.SubagentsBySession("s1")
	if len(got) != 1 || got[0].Type != "Explore" || got[0].ParentID != "p2" {
		t.Errorf("got %+v, want Type Explore and ParentID p2 (the +2s span)", got)
	}
}

func TestSubagentsBySession_SameStartTieBrokenBySpanID(t *testing.T) {
	// Two spans of one subagent start together with different types. The
	// answer must not depend on which batch arrived first.
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	for _, order := range [][]string{{"span-1", "span-2"}, {"span-2", "span-1"}} {
		ss := NewSpanStore()
		ss.Add(&Span{TraceID: "t", SpanID: "root", Start: base,
			Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
		types := map[string]string{"span-1": "Explore", "span-2": "Plan"}
		parents := map[string]string{"span-1": "p1", "span-2": "p2"}
		for _, id := range order {
			ss.Add(&Span{TraceID: "t", SpanID: id, Start: base.Add(time.Second),
				Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
				Subagent: subagent.Info{ID: "a", Type: types[id], ParentID: parents[id]}})
		}
		got := ss.SubagentsBySession("s1")
		if len(got) != 1 || got[0].Type != "Explore" || got[0].ParentID != "p1" {
			t.Errorf("arrival %v: got %+v, want Explore/p1 (lower span ID wins a tie)", order, got)
		}
	}
}
