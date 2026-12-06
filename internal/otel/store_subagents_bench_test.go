package otel

import (
	"strconv"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/subagent"
)

// BenchmarkSubagentsBySession_LongSession is the per-refresh cost the TUI pays
// for each session (it runs every 2 s): one long session of 20,000 spans
// spread over 40 subagents.
func BenchmarkSubagentsBySession_LongSession(b *testing.B) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ss := NewSpanStore()
	ss.Add(&Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	for i := 0; i < 20000; i++ {
		id := "sub-" + strconv.Itoa(i%40)
		ss.Add(&Span{TraceID: "t", SpanID: "s" + strconv.Itoa(i), Start: base.Add(time.Duration(i) * time.Millisecond),
			Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
			Subagent: subagent.Info{ID: id, Type: "type-" + id}})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := ss.SubagentsBySession("s1"); len(got) != 40 {
			b.Fatalf("got %d subagents, want 40", len(got))
		}
	}
}
