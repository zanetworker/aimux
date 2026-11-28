package modelproxy

import (
	"crypto/sha256"
	"encoding/binary"
	"strconv"
	"sync"

	"github.com/zanetworker/aimux/internal/ledger"
)

// A turn is one user request and everything done for it. The rule here, and the requests it was read from, are in
// docs/superpowers/specs/2026-11-25-turn-identity.md.

// maxTurnSessions bounds the turn table. A session dropped from it loses nothing while its conversation is still
// in its requests: the number is never below the prompts a request holds.
const maxTurnSessions = 4096

// sideRequest reports whether a request is off its session's main conversation: a subagent's, which carries the
// X-Claude-Code-Agent-Id header, or a background call, which has no session id in its metadata.
func sideRequest(metadataSession, agentHeader bool) bool {
	return agentHeader || !metadataSession
}

// requestShape reads a message list without keeping what it says: whether its last user message is a prompt (it
// holds no tool_result; a tool result can arrive with a text block beside it), how many such prompts the list
// holds, and a one-way fingerprint of the last user message, by which the same request sent again is recognised.
func requestShape(messages []conversationMessage) (startsTurn bool, prompts int, last uint64) {
	startsTurn, prompts, last, _ = requestFacts(messages)
	return startsTurn, prompts, last
}

// requestFacts reads a conversation once for both things the proxy records of it: where it stands (requestShape's
// answers) and the tool calls whose results it just brought back (toolReturnsOf's). Each user message is decoded
// one time, for the kinds of its blocks and, after the last answer, their ids and failed flags; the last answer
// is decoded for the names it gave its asks. A block's input and result are never decoded into anything.
func requestFacts(messages []conversationMessage) (startsTurn bool, prompts int, last uint64, returns []ToolReturn) {
	lastAnswer := -1
	for i, message := range messages {
		if message.Role == "assistant" {
			lastAnswer = i
		}
	}
	var asked map[string]string
	if lastAnswer >= 0 {
		asked = map[string]string{}
		for _, block := range toolBlocks(messages[lastAnswer].Content) {
			if block.Type == "tool_use" && block.ID != "" {
				asked[block.ID] = block.Name
			}
		}
	}
	var seen map[string]bool
	for i, message := range messages {
		if message.Role != "user" {
			continue
		}
		holds := false
		for _, block := range toolBlocks(message.Content) {
			if block.Type != "tool_result" {
				continue
			}
			holds = true
			// Results before the last answer are history: a resumed session's request holds them all.
			if lastAnswer < 0 || i < lastAnswer || block.ToolUseID == "" || seen[block.ToolUseID] {
				continue
			}
			if seen == nil {
				seen = map[string]bool{}
			}
			seen[block.ToolUseID] = true
			returns = append(returns, ToolReturn{CallID: block.ToolUseID, Name: asked[block.ToolUseID], Failed: block.IsError})
		}
		startsTurn = !holds
		if startsTurn {
			prompts++
		}
		sum := sha256.Sum256(message.Content)
		last = binary.BigEndian.Uint64(sum[:8])
	}
	return startsTurn, prompts, last, returns
}

// turns numbers each session's turns.
type turns struct {
	mu       sync.Mutex
	sessions map[string]*turnState
	clock    uint64
}

type turnState struct {
	turn int
	// prompts and last describe the request that last started a turn: the same request sent again holds the same
	// number of prompts and the same last user message, and is the same turn. prompts is -1 when they are not
	// known (the number came from the ledger).
	prompts int
	last    uint64
	used    uint64
	// engine answered the session's last main-conversation request; empty when that is not known.
	engine string
}

// next reports the turn a request belongs to, as a decimal number, or "" when there is no session or nothing is
// known of it yet. side: the request is off the main conversation and takes the session's current turn.
// startsTurn, prompts and last are requestShape's answers.
func (t *turns) next(session string, side, startsTurn bool, prompts int, last uint64) string {
	turn, _ := t.nextOn(session, side, startsTurn, prompts, last, "")
	return turn
}

// nextOn is next for a request that engine will answer. switchedFrom is the engine that answered the session's
// last main-conversation request when it was a different one, and empty otherwise: a side request, a session's
// first request, and the same engine again are not switches.
func (t *turns) nextOn(session string, side, startsTurn bool, prompts int, last uint64, engine string) (turn, switchedFrom string) {
	if session == "" {
		return "", ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.sessions[session]
	if side {
		if state == nil || state.turn == 0 {
			return "", ""
		}
		t.clock++
		state.used = t.clock
		return strconv.Itoa(state.turn), ""
	}
	t.clock++
	if state == nil {
		state = &turnState{prompts: -1, used: t.clock}
		if t.sessions == nil {
			t.sessions = map[string]*turnState{}
		}
		t.sessions[session] = state
		t.forgetOldest()
	}
	state.used = t.clock
	switch {
	case startsTurn && (prompts != state.prompts || last != state.last):
		// A new prompt. After a compaction the list holds fewer prompts than the session has had turns, so the
		// number goes on from where it was.
		state.turn = max(state.turn+1, prompts)
		state.prompts, state.last = prompts, last
	default:
		// A tool result going back, or the same request sent again.
		state.turn = max(state.turn, prompts)
	}
	if engine != "" {
		if state.engine != "" && state.engine != engine {
			switchedFrom = state.engine
		}
		state.engine = engine
	}
	return strconv.Itoa(state.turn), switchedFrom
}

// forgetOldest drops the session used longest ago when the table is over its bound.
func (t *turns) forgetOldest() {
	if len(t.sessions) <= maxTurnSessions {
		return
	}
	oldest, least := "", ^uint64(0)
	for id, state := range t.sessions {
		if state.used < least {
			oldest, least = id, state.used
		}
	}
	delete(t.sessions, oldest)
}

// seed sets each session's number from model calls already in the ledger, so a proxy that restarted goes on from
// the last number it wrote. Only the most recent sessions are kept, up to the table's bound.
func (t *turns) seed(lines []ledger.Line) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sessions == nil {
		t.sessions = map[string]*turnState{}
	}
	for _, line := range lines {
		number, err := strconv.Atoi(line.Turn)
		if line.Kind != ledger.KindModelCall || line.Session == "" || err != nil || number <= 0 {
			continue
		}
		state := t.sessions[line.Session]
		if state == nil {
			state = &turnState{prompts: -1}
			t.sessions[line.Session] = state
		}
		t.clock++
		state.turn, state.used = max(state.turn, number), t.clock
		if !line.Side && line.Engine != "" {
			state.engine = line.Engine // lines are in the order written, so the last one stands
		}
		t.forgetOldest()
	}
}

func (t *turns) len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.sessions)
}
