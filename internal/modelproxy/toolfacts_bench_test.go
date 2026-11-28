package modelproxy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// What reading the returned tool calls costs, by the size of the result that came back. It is read in the same
// pass as the turn (requestFacts), so the figure to compare is the pass with it against the pass as it was before:
// the kinds of each user message's blocks alone.
func BenchmarkToolReturnsOf(b *testing.B) {
	for _, size := range []int{50 << 10, 1 << 20, 5 << 20} {
		result, _ := json.Marshal(strings.Repeat("line of tool output\n", size/20))
		messages := []conversationMessage{
			conversation("user", `"prompt"`),
			conversation("assistant", `[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]`),
			conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_1","content":`+string(result)+`}]`),
		}
		b.Run(fmt.Sprintf("%dKB", size>>10), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, _, got := requestFacts(messages); len(got) != 1 {
					b.Fatal(got)
				}
			}
		})
		b.Run(fmt.Sprintf("%dKB/as-before", size>>10), func(b *testing.B) {
			for b.Loop() {
				for _, m := range messages {
					if m.Role != "user" {
						continue
					}
					var kinds []struct {
						Type string `json:"type"`
					}
					_ = json.Unmarshal(m.Content, &kinds)
					sha256.Sum256(m.Content)
				}
			}
		})
	}
}
