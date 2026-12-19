package modelproxy

import (
	"cmp"
	"net/http"
	"strings"

	"github.com/zanetworker/aimux/internal/ledger"
)

// CallFacts is what the proxy needs to know about one model call to record it and to decide anything about it:
// whose it is, what it asked for, and where it stands in its conversation. A front fills it from the request it
// was sent, and nothing after that reads the request again. So a front that speaks another API than Messages
// supplies its own reading here and reuses the rest: the role, the turn, the switch, the ledger line.
//
// It holds ids and counts, never text.
type CallFacts struct {
	// Session is the session the call belongs to; empty when the request named none.
	Session string
	// SessionFromBody: the session id came in the request's own metadata, which the main conversation and a
	// subagent carry. A call that names its session only in a header is one the harness makes on the side.
	SessionFromBody bool
	// SideWork: the proxy took this call for the harness's own side work whatever it carries: one that names a
	// model its shell cannot reach, offers no tools, and is answered by another model on that ground.
	SideWork bool
	// Agent is the subagent's id, as the harness names it; empty for any other call. AgentParent is the subagent
	// that started it, when one did.
	Agent       string
	AgentParent string
	// Model is the model the client named, and Effort the effort it asked for.
	Model  string
	Effort string
	// Harness is the client: "claude-code", or empty when it is not known. HarnessVersion is its version, and
	// Place where the session runs, written only on evidence: ledger.PlaceHost for a request from this machine.
	Harness        string
	HarnessVersion string
	Place          string
	// Sandbox is the sandbox the session runs in and Profile the profile it was started from, when it came
	// through the sandbox entrance.
	Sandbox, Profile string
	// ToolsReturned is the tool calls whose results this request brought back.
	ToolsReturned []ToolReturn
	// StartsTurn: the call opens a new turn (its last user message is a prompt, not a tool's result). Prompts is
	// how many prompts the conversation holds, and LastFingerprint a one-way mark of the last user message, by
	// which the same request sent again is recognised.
	StartsTurn      bool
	Prompts         int
	LastFingerprint uint64
	// Caller is the aimux feature that made the call for itself (naming, detection), from the X-Aimux-Caller
	// header; empty for every other call.
	Caller string
}

// The role of a call: which kind of work it is.
const (
	RoleMain       = "main"       // the session's main conversation
	RoleSubagent   = "subagent"   // a subagent's own conversation
	RoleBackground = "background" // a call the harness makes on the side, outside any conversation
	// RoleAimux labels the ledger line of a call aimux makes for itself (naming, detection), so its cost is counted
	// apart. It is never what RoleOf returns: routing reads RoleOf, and a caller's name must not change where a
	// call goes.
	RoleAimux = "aimux"
)

// RoleOf is the role of a call, from its facts alone. A request does not say which kind of subagent sent it, so
// that is not part of the role. The model named plays no part: a session its owner moved to a small model is
// still its main conversation.
func RoleOf(f CallFacts) string {
	switch {
	case f.Agent != "":
		return RoleSubagent
	case !f.SessionFromBody, f.SideWork:
		return RoleBackground
	}
	return RoleMain
}

// callFactsOfMessages reads the facts of a Messages request from Claude Code. It is the only place that reads
// such a request for them. effort is the effort the engine will be asked for, which each engine settles itself.
func callFactsOfMessages(r *http.Request, request messageRequest, effort string) CallFacts {
	// Read from the metadata whatever model was named: the proxy keeps a Codex thread only for requests that name
	// a codex: model, but every request belongs to its session.
	fromBody := ledgerID(metadataSessionID(request.Metadata))
	facts := CallFacts{
		Session:         cmp.Or(fromBody, ledgerID(r.Header.Get(sessionHeader))),
		SessionFromBody: fromBody != "",
		Agent:           ledgerID(r.Header.Get(agentHeader)),
		Caller:          ledgerID(r.Header.Get(callerHeader)),
		AgentParent:     ledgerID(r.Header.Get(parentAgentHeader)),
		Model:           ledgerModel(request.Model),
		Effort:          ledgerID(effort),
	}
	if agent := r.Header.Get("User-Agent"); strings.HasPrefix(agent, "claude-cli") {
		facts.Harness, facts.HarnessVersion = "claude-code", harnessVersionOf(agent)
	}
	if fromLoopback(r) {
		facts.Place = ledger.PlaceHost
	}
	// Through the sandbox entrance who the caller is comes from its lease, whatever the request says.
	if lease, ok := leaseOf(r); ok {
		facts.Session, facts.Place, facts.Sandbox, facts.Profile = lease.Session, ledger.PlaceSandbox, lease.Sandbox, lease.Profile
		// A sandbox cannot say it is aimux: its calls are counted as the session the lease names.
		facts.Caller = ""
	}

	facts.StartsTurn, facts.Prompts, facts.LastFingerprint, facts.ToolsReturned = requestFacts(request.Messages)
	return facts
}
