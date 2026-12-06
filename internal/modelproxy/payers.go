package modelproxy

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// payers is, per session, the Vertex engine and model its main conversation was last sent to, noted when that
// call is sent and held in memory only. It is not read from the ledger: a restart cannot tell that an engine's
// name still means the same project, so a session's payer is known again from its next main call. Only a
// validated Vertex model id is kept; a main call sent anywhere else forgets the session.
type payers struct {
	mu       sync.Mutex
	sessions map[string]payer
	clock    uint64
}

type payer struct {
	engine, model string
	used          uint64
}

// maxPayers bounds the table; the session used longest ago goes first.
const maxPayers = maxTurnSessions

func (p *payers) note(session, engine, model string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sessions == nil {
		p.sessions = map[string]payer{}
	}
	p.clock++
	p.sessions[session] = payer{engine: engine, model: model, used: p.clock}
	if len(p.sessions) > maxPayers {
		oldest, least := "", p.clock
		for id, s := range p.sessions {
			if s.used < least {
				oldest, least = id, s.used
			}
		}
		delete(p.sessions, oldest)
	}
}

func (p *payers) forget(session string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sessions, session)
}

// of is the session's payer, and counts as a use of it, so a session whose subagents are still working is not
// the one dropped.
func (p *payers) of(session string) (payer, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[session]
	if ok {
		p.clock++
		s.used = p.clock
		p.sessions[session] = s
	}
	return s, ok
}

// payerCall is a model call as one payer per session reads it: whose it is and whether it is the session's own
// conversation. Only the request's metadata, its headers and whether it offers tools are read.
type payerCall struct {
	session      string
	main, inside bool // inside: through the sandbox entrance
}

func payerCallOf(r *http.Request, metadata json.RawMessage, offersTools bool) payerCall {
	facts := callFactsOfMessages(r, messageRequest{Metadata: metadata}, "")
	_, inside := leaseOf(r)
	// A title or summary names the session in its body as the conversation does, but offers no tools.
	return payerCall{session: facts.Session, main: RoleOf(facts) == RoleMain && offersTools, inside: inside}
}

// plainClaude is a model id as Claude Code names a Claude model on its own: no engine, no gateway path.
var plainClaude = regexp.MustCompile(`^claude-[a-z0-9.-]{1,100}$`)

// datedClaude is a dated Claude id in Anthropic's spelling, which Vertex writes as <model>@<date>.
var datedClaude = regexp.MustCompile(`^(.+)-([0-9]{8})$`)

// sessionsVertex is where a side call or subagent of a session goes to keep one payer: the session's Vertex
// engine and the model to ask it for. A Haiku takes the session's own model (the owner's choice: no Haiku
// there); another plain Claude model keeps its release, in Vertex's spelling. Empty when the call stays where
// its name sends it: the session's main conversation, a call from a sandbox, a name with an engine or a path, or
// a session not on Vertex.
func sessionsVertex(call payerCall, asked string, config *handlerConfig) (engine, model string) {
	if call.session == "" || call.main || call.inside || !plainClaude.MatchString(asked) {
		return "", ""
	}
	p, ok := config.payers.of(call.session)
	if !ok {
		return "", ""
	}
	if upstream := config.upstreams[p.engine]; upstream == nil || upstream.vertex == nil {
		return "", ""
	}
	if strings.Contains(asked, "haiku") {
		return p.engine, p.model
	}
	if m := datedClaude.FindStringSubmatch(asked); m != nil {
		return p.engine, m[1] + "@" + m[2]
	}
	return p.engine, asked
}
