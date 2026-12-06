package modelproxy

import (
	"fmt"
	"testing"
)

// The table holds at most maxPayers sessions and drops the one used longest ago; a lookup is a use, so a session
// whose subagents are still working is kept over one that has gone quiet.
func TestPayers_DropsTheSessionUsedLongestAgo(t *testing.T) {
	var p payers
	p.note("busy", "corp", "claude-opus-5-5")
	p.note("quiet", "corp", "claude-opus-5-5")
	for i := 0; i < maxPayers-2; i++ {
		p.note(fmt.Sprintf("s%d", i), "corp", "claude-opus-5-5")
	}
	if _, ok := p.of("busy"); !ok { // a use: busy is now the newest
		t.Fatal("busy dropped before the table was full")
	}
	p.note("one-more", "corp", "claude-opus-5-5")
	if len(p.sessions) != maxPayers {
		t.Fatalf("%d sessions held, want %d", len(p.sessions), maxPayers)
	}
	if _, ok := p.of("quiet"); ok {
		t.Error("the session used longest ago was kept")
	}
	if got, ok := p.of("busy"); !ok || got.engine != "corp" || got.model != "claude-opus-5-5" {
		t.Errorf("a session in use was dropped: %+v %v", got, ok)
	}
	p.forget("busy")
	if _, ok := p.of("busy"); ok {
		t.Error("a forgotten session is still held")
	}
}
