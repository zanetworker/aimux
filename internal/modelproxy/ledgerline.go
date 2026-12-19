package modelproxy

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// The headers Claude Code sends with every request, and with a subagent's.
const (
	sessionHeader = "X-Claude-Code-Session-Id"
	agentHeader   = "X-Claude-Code-Agent-Id"
	// callerHeader names the aimux feature that made a call for itself (internal/llm sets it).
	callerHeader = "X-Aimux-Caller"
)

// WithLedger makes the handler write one model_call line per request that reached the engine. earlier holds lines
// already in the writer's file, from which each session's turn number goes on. A nil writer writes nothing.
func WithLedger(w *ledger.Writer, earlier ...ledger.Line) HandlerOption {
	return func(c *handlerConfig) {
		c.ledger = w
		c.turns.seed(earlier)
		c.identity.seed(earlier)
	}
}

// WithLedgerOff records that the ledger could not be opened, so health says so instead of looking complete.
func WithLedgerOff() HandlerOption {
	return func(c *handlerConfig) { c.ledgerOff = true }
}

// LedgerName is the ledger writer's name for a proxy on port. Only one process may write a ledger file, so the
// stable proxy and a dev listener each have their own.
func LedgerName(port int) string {
	if port == StablePort {
		return "model-proxy"
	}
	return fmt.Sprintf("model-proxy-%d", port)
}

// startModelCall fills in what is known when a call arrives: who it belongs to, what was asked for and which
// engine will answer. The turn is taken now, so calls are numbered in the order they arrived, not the order they
// finished. responseModel is the model that will answer when the proxy already knows it. change is a switch line
// to write first, when the session's main conversation was last answered by another engine; otherwise nil.
//
// It takes the facts of the call and never the request they were read from, so any front can use it.
func startModelCall(table *turns, facts CallFacts, engine, responseModel string) (call, change *ledger.Line) {
	role := RoleOf(facts)
	side := role != RoleMain
	if facts.Caller != "" {
		// Only the line's label: the turn and the side were taken from the routing role above.
		role = RoleAimux
	}
	turn, from := table.nextOn(facts.Session, side, facts.StartsTurn, facts.Prompts, facts.LastFingerprint, engine)
	if from != "" {
		change = &ledger.Line{
			At: time.Now(), Kind: ledger.KindSwitch, Session: facts.Session, Turn: turn, Harness: facts.Harness,
			FromEngine: from, ToEngine: engine, Learned: ledger.LearnedSeen,
		}
	}
	return &ledger.Line{
		Kind: ledger.KindModelCall, Session: facts.Session, Role: role, Side: side, Agent: agentOf(facts), Caller: facts.Caller,
		Turn: turn, Call: "mc_" + rand.Text(), Harness: facts.Harness, Learned: ledger.LearnedSeen,
		RequestModel: facts.Model, ResponseModel: responseModel, Engine: engine, Effort: facts.Effort,
	}, change
}

// ledgerID lets an id from a request into the ledger only when it looks like one. A line holds ids, never text,
// and these come from whoever calls the proxy.
func ledgerID(id string) string {
	if len(id) == 0 || len(id) > 128 {
		return ""
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == ':':
		default:
			return ""
		}
	}
	return id
}

// ledgerModel lets a model name from a request into the ledger only when it looks like one: an id, with the
// slash a provider prefix has and the @ a Vertex version has.
func ledgerModel(name string) string {
	if len(name) > 128 {
		return ""
	}
	// @ only as a Vertex version (eight digits): an address or another qualifier is not a model name.
	if base, version, ok := strings.Cut(name, "@"); ok {
		if !isDateVersion(version) || ledgerID(strings.ReplaceAll(base, "/", "-")) == "" {
			return ""
		}
		return name
	}
	if ledgerID(strings.ReplaceAll(name, "/", "-")) == "" {
		return ""
	}
	return name
}

// finishModelCall adds how the call went. failure is the request history's word for what went wrong, or empty.
// status is what the session was given, and is kept only for a call that failed.
func finishModelCall(call *ledger.Line, started time.Time, firstByte time.Duration, usage Usage, failure string, status int) {
	call.At = started
	if failure != "" && status >= 400 {
		call.Status = status
	}
	// The ledger's input tokens are the whole prompt; the proxy's usage keeps the cached parts apart.
	call.InputTokens = int64(usage.InputTokens) + int64(usage.CacheReadInputTokens) + int64(usage.CacheCreationInputTokens)
	call.CacheRead = int64(usage.CacheReadInputTokens)
	call.CacheWrite = int64(usage.CacheCreationInputTokens)
	if usage.cacheWriteSplit {
		oneHour := int64(usage.cacheWrite1h)
		call.CacheWrite1h = &oneHour
	}
	call.Partial = usage.partial
	if a := usage.advisor; a.Calls > 0 {
		call.AdvisorModel, call.AdvisorCalls = ledgerModel(a.Model), int64(a.Calls)
		call.AdvisorInputTokens = int64(a.InputTokens) + int64(a.CacheReadInputTokens) + int64(a.CacheCreationInputTokens)
		call.AdvisorCacheRead, call.AdvisorCacheWrite = int64(a.CacheReadInputTokens), int64(a.CacheCreationInputTokens)
		call.AdvisorOutputTokens = int64(a.OutputTokens)
	}
	call.OutputTokens = int64(usage.OutputTokens)
	call.Estimated = usage.estimated
	call.TTFBMillis = firstByte.Milliseconds()
	call.DurationMs = time.Since(started).Milliseconds()
	call.Outcome = cmp.Or(failure, ledger.OutcomeOK)
}

// factLines is what a call adds to the ledger beside its own line: the session's and the subagent's facts, and
// the tool calls its request brought back, each stamped with when the request arrived. They are worked out when
// the call arrives, so that calls are told apart in the order they came, and written with the call's own line
// once the answer has gone: nothing is written to disk between a request and its answer.
func factLines(config *handlerConfig, facts CallFacts, call *ledger.Line, arrived time.Time) []ledger.Line {
	if config.ledger == nil || call == nil {
		return nil
	}
	return config.identity.lines(facts, call.Turn, arrived)
}

// writeCall writes a finished call: what it added of facts and tool calls, then its own line.
func writeCall(config *handlerConfig, added []ledger.Line, call *ledger.Line) {
	for _, line := range added {
		config.ledger.Write(line)
	}
	config.ledger.Write(*call)
}

// isDateVersion: a Vertex model version, eight digits (claude-opus-5-5@20261001).
func isDateVersion(v string) bool {
	return len(v) == 8 && strings.Trim(v, "0123456789") == ""
}
