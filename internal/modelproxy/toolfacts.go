package modelproxy

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// parentAgentHeader is the header Claude Code sends with a subagent's request when another subagent started it.
const parentAgentHeader = "X-Claude-Code-Parent-Agent-Id"

// ToolReturn is one tool call whose result a request brought back: the harness's id for it, the tool's name as
// the answer that asked for it gave it (empty when that answer is no longer in the request), and whether the
// harness marked the result as failed. It holds nothing of what the tool was given or gave back.
type ToolReturn struct {
	CallID, Name string
	Failed       bool
}

// toolBlock is the little of a content block that is read for the ledger. A block's input and result are not
// decoded into anything.
type toolBlock struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
	IsError   bool   `json:"is_error"`
}

// toolReturnsOf reads the tool calls that just finished from a Messages request: the results that come after the
// last answer in it, wherever they sit and in whatever order, each named by the ask in that answer. Claude Code
// sends the results of tools that ran together in one message or in several, and adds messages of its own after
// them, so position within what follows the answer says nothing. Results before the last answer are history: a
// resumed session's request holds them all, and none is new. The reading is requestFacts', shared with the turn's.
func toolReturnsOf(messages []conversationMessage) []ToolReturn {
	_, _, _, returns := requestFacts(messages)
	return returns
}

// toolBlocks is a message's content as blocks; none when it is plain text or anything else.
func toolBlocks(content json.RawMessage) []toolBlock {
	var blocks []toolBlock
	if json.Unmarshal(content, &blocks) != nil {
		return nil
	}
	return blocks
}

// harnessVersionOf is the version in a User-Agent such as "claude-cli/2.1.332 (external, cli)"; empty when it
// does not read as one.
func harnessVersionOf(userAgent string) string {
	_, rest, ok := strings.Cut(userAgent, "/")
	if !ok {
		return ""
	}
	version, _, _ := strings.Cut(rest, " ")
	return ledgerID(version)
}

// fromLoopback: the request came from this machine itself. A session in a sandbox reaches the proxy from another
// address, so this is the evidence for writing a session's place as the host.
func fromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// maxToolsKnown bounds how many returned tool calls are remembered per session. Past it the memory starts over:
// a call written again after that is held to one by the reader's counting rule.
const maxToolsKnown = 8192

// identity remembers, per session, what the proxy has already written about who and where it is and which tool
// calls it has recorded, so that each is written once: a compaction sends the last results again, and every
// request of a session would otherwise say the session's facts anew.
type identity struct {
	mu       sync.Mutex
	sessions map[string]*known
	clock    uint64
}

type known struct {
	session sessionFact
	said    bool
	agents  map[string]string // agent id -> parent, as last written
	tools   map[string]struct{}
	used    uint64
}

type sessionFact struct{ harness, version, place, sandbox, profile string }

func (t *identity) of(session string) *known {
	if t.sessions == nil {
		t.sessions = map[string]*known{}
	}
	k := t.sessions[session]
	if k == nil {
		k = &known{agents: map[string]string{}, tools: map[string]struct{}{}}
		t.sessions[session] = k
		if len(t.sessions) > maxTurnSessions {
			oldest, least := "", ^uint64(0)
			for id, other := range t.sessions {
				if id != session && other.used < least {
					oldest, least = id, other.used
				}
			}
			delete(t.sessions, oldest)
		}
	}
	t.clock++
	k.used = t.clock
	return k
}

// agentOf is the agent a call's lines carry: the subagent's id, the root agent for the main conversation, and
// none for the harness's side work, whose agent is not known.
func agentOf(facts CallFacts) string {
	switch RoleOf(facts) {
	case RoleSubagent:
		return facts.Agent
	case RoleMain:
		return ledger.AgentRoot
	}
	return ""
}

// lines is what a call adds to the ledger beside its own line: the session's facts and the subagent's, each when
// not yet written or changed, and one line per tool call the request brought back that was not written before.
// turn is the turn the call belongs to.
func (t *identity) lines(facts CallFacts, turn string, now time.Time) []ledger.Line {
	if facts.Session == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	k := t.of(facts.Session)
	var out []ledger.Line
	// The harness's side work runs under a session of its own and says nothing of the session it serves.
	// A lease's sandbox is said whatever the call's role: it comes from the launcher, not from the request.
	if fact := (sessionFact{facts.Harness, facts.HarnessVersion, facts.Place, facts.Sandbox, facts.Profile}); (RoleOf(facts) != RoleBackground || facts.Sandbox != "") && (!k.said || k.session != fact) {
		k.session, k.said = fact, true
		out = append(out, ledger.Line{
			At: now, Kind: ledger.KindSession, Session: facts.Session, Harness: facts.Harness, HarnessVersion: facts.HarnessVersion,
			Place: facts.Place, Sandbox: facts.Sandbox, Profile: facts.Profile, Learned: ledger.LearnedSeen,
		})
	}
	if facts.Agent != "" {
		if parent, written := k.agents[facts.Agent]; !written || parent != facts.AgentParent {
			k.agents[facts.Agent] = facts.AgentParent
			out = append(out, ledger.Line{
				At: now, Kind: ledger.KindAgent, Session: facts.Session, Agent: facts.Agent, AgentParent: facts.AgentParent,
				Harness: facts.Harness, Learned: ledger.LearnedSeen,
			})
		}
	}
	agent := agentOf(facts)
	for _, ret := range facts.ToolsReturned {
		id := ledgerID(ret.CallID)
		if id == "" {
			continue
		}
		if _, written := k.tools[id]; written {
			continue
		}
		if len(k.tools) >= maxToolsKnown {
			k.tools = map[string]struct{}{}
		}
		k.tools[id] = struct{}{}
		server, tool := ledger.SplitTool(ret.Name)
		outcome := ledger.OutcomeOK
		if ret.Failed {
			outcome = ledger.OutcomeError
		}
		out = append(out, ledger.Line{
			At: now, Kind: ledger.KindToolCall, Session: facts.Session, Agent: agent, Turn: turn, Call: id, EventID: id + ":returned",
			Harness: facts.Harness, ToolName: tool, ToolServer: server, Outcome: outcome, Learned: ledger.LearnedSeen,
		})
	}
	return out
}

// seed takes what the ledger already holds, so a proxy that restarted does not write a session's facts, an
// agent's, or a returned tool call a second time. It is given the tail of the proxy's own file: what lies
// further back is held to one by the reader's counting rule.
func (t *identity) seed(lines []ledger.Line) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, l := range lines {
		if l.Session == "" {
			continue
		}
		switch l.Kind {
		case ledger.KindSession:
			k := t.of(l.Session)
			k.session, k.said = sessionFact{l.Harness, l.HarnessVersion, l.Place, l.Sandbox, l.Profile}, true
		case ledger.KindAgent:
			if l.Agent != "" && l.Learned == ledger.LearnedSeen {
				t.of(l.Session).agents[l.Agent] = l.AgentParent
			}
		case ledger.KindToolCall:
			if l.Call != "" && !l.Secondary {
				t.of(l.Session).tools[l.Call] = struct{}{}
			}
		}
	}
}
