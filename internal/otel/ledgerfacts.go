package otel

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// What the collector adds to the ledger is what only the harness knows: how long a tool call took, the class of
// its failure, the harness's own id for the turn, and what kind a subagent is. The model proxy is the record of
// the calls themselves; these lines are reports about them (ledger.LearnedReported). Only the attributes named
// here are read. An event's prompt, tool input, tool parameters, error text, email and account ids are never
// looked at, so they cannot reach a line.

// factID is s when it is an id (ledger.Name's alphabet and length), else empty.
func factID(v any) string {
	s, _ := v.(string)
	if s == "" || ledger.Name(s) != s {
		return ""
	}
	return s
}

// maxToolMs is the longest a tool call is believed to have taken: a week. A longer figure is a fault in the
// event, and one such value would swamp every sum it entered.
const maxToolMs = 7 * 24 * 60 * 60 * 1000

// factInt reads a whole number an event gives as a number or as text; negative or unreadable is 0.
func factInt(v any) int64 {
	var n int64
	switch x := v.(type) {
	case int64:
		n = x
	case int:
		n = int64(x)
	case float64:
		n = int64(x)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0
		}
		n = int64(f)
	}
	return max(n, 0)
}

// factFalse reports whether an event says "false" for a flag, as a boolean or as text.
func factFalse(v any) bool {
	switch x := v.(type) {
	case bool:
		return !x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "false")
	}
	return false
}

// ToolFactsLine is what a tool_result event says of a tool call, as a secondary line: its duration, whether it
// failed and the class of the failure, the harness's turn id and the subagent that made it. ok is false when the
// event does not name its session and its call.
func ToolFactsLine(attrs map[string]any) (line ledger.Line, ok bool) {
	session, call := factID(attrs["session.id"]), factID(attrs["tool_use_id"])
	if session == "" || call == "" {
		return ledger.Line{}, false
	}
	line = ledger.Line{
		Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported,
		Session: session, Call: call, EventID: call + ":tool_result",
		Agent: factID(attrs["agent_id"]), PromptID: factID(attrs["prompt.id"]),
		DurationMs: factInt(attrs["duration_ms"]),
	}
	if line.DurationMs > maxToolMs {
		line.DurationMs = 0 // not known, rather than a figure nobody could mean
	}
	// The harness calls every MCP tool "mcp_tool"; the proxy's record has its real name, so that one is left out.
	if name := factID(attrs["tool_name"]); name != "mcp_tool" {
		line.ToolName = name
	}
	if _, said := attrs["success"]; said {
		line.Outcome = ledger.OutcomeOK
		if factFalse(attrs["success"]) {
			line.Outcome = ledger.OutcomeError
			if class, _ := attrs["error_type"].(string); class != "" {
				line.ErrorType = ledger.Name(class)
			}
		}
	}
	return line, true
}

// AgentKindLine is what an event says of a subagent, as an agent line: its kind, and the agent that started it
// when the event names one. An api_request names the kind as agent.name, a subagent_completed as agent_type. ok
// is false when the event names no session, no subagent or no kind.
func AgentKindLine(attrs map[string]any) (line ledger.Line, ok bool) {
	session, agent := factID(attrs["session.id"]), factID(attrs["agent_id"])
	kind, _ := attrs["agent_type"].(string)
	if kind == "" {
		kind, _ = attrs["agent.name"].(string)
	}
	if session == "" || agent == "" || kind == "" {
		return ledger.Line{}, false
	}
	return ledger.Line{
		Kind: ledger.KindAgent, Learned: ledger.LearnedReported, Session: session, Agent: agent,
		AgentType: ledger.Name(kind), AgentParent: factID(attrs["parent_agent_id"]),
	}, true
}

// maxFactsKnown bounds what the collector remembers of what it wrote. Past it the memory starts again: a line
// written twice is held to one by the reader's counting rule.
const maxFactsKnown = 16384

// ledgerFacts writes the collector's lines, each fact once.
type ledgerFacts struct {
	mu      sync.Mutex
	writer  *ledger.Writer
	wanted  bool // a ledger was asked for; with no writer it is off
	written map[string]bool
	refused uint64
}

// note takes one event. Only tool_result, api_request and subagent_completed say anything the ledger keeps.
// at is when the harness says the event happened.
func (f *ledgerFacts) note(event string, attrs map[string]any, at time.Time) {
	if f == nil || f.writer == nil {
		return
	}
	var line ledger.Line
	var ok bool
	var key string
	switch event {
	case "tool_result":
		if line, ok = ToolFactsLine(attrs); ok {
			key = "t\x00" + line.Session + "\x00" + line.Call
		}
	case "api_request", "subagent_completed":
		if _, subagent := attrs["agent_id"]; !subagent {
			return // the main conversation's call: nothing to say of a subagent
		}
		if line, ok = AgentKindLine(attrs); ok {
			key = "a\x00" + line.Session + "\x00" + line.Agent + "\x00" + line.AgentType + "\x00" + line.AgentParent
		}
	default:
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !ok {
		f.refused++ // an event of a kind the ledger keeps, without the ids to place it
		return
	}
	if f.written[key] {
		return
	}
	if f.written == nil || len(f.written) >= maxFactsKnown {
		f.written = map[string]bool{}
	}
	f.written[key] = true
	line.At = at
	f.writer.Write(line)
}

func (f *ledgerFacts) health(h *ReceiverHealth) {
	if f == nil || !f.wanted {
		return
	}
	if f.writer == nil {
		h.LedgerOff = true
		return
	}
	stats := f.writer.Stats()
	f.mu.Lock()
	h.LedgerSeq, h.LedgerFailed, h.LedgerRefused = stats.Seq, stats.Failed, f.refused
	f.mu.Unlock()
}
