package controller

import (
	"database/sql"
	"path/filepath"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/ledger"
)

// SessionSpend sets each live agent's cost from the ledger: what its session's model calls cost at list prices,
// each priced on its own (CallPrice). The TUI's header and cost view, the dashboard's header and /api/costs all
// sum Agent.EstCostUSD, so they all read the priced ledger through it. A session the ledger does not hold (it
// talked to its provider directly) keeps the estimate its transcript gave.
//
// A sandbox row (an OpenShell sandbox listed with no session of its own) shows what the ledger recorded for that
// sandbox over its life: every call of each session that started in it at or after the row's StartTime (the
// sandbox's creation, which AGE shows; a name reused after a delete does not inherit the earlier sandbox's spend;
// with no creation time, every session recorded under the name). A session listed as a row of its own is counted
// there, not again in its sandbox's row. A sandbox the ledger holds nothing for keeps CostUnknown: its calls do not
// pass the model proxy.
type SessionSpend struct {
	LedgerDir string
	TTL       time.Duration // how long one reading serves; 0: 15 s

	mu      sync.Mutex
	reading bool
	readAt  time.Time
	spent   map[string]Price // by session; Floor: part of it was priced at the cheap end of a guess
	inBox   map[string][]boxSession
}

// boxSession is one session the ledger records in a sandbox: when it started and what its calls cost.
type boxSession struct {
	id      string
	started time.Time
	price   Price
}

// spendReading is one reading of the ledger: the price of each session, and the sessions of each sandbox.
type spendReading struct {
	spent map[string]Price
	inBox map[string][]boxSession
}

// NewSessionSpend reads the ledger under home.
func NewSessionSpend(home string) *SessionSpend {
	return &SessionSpend{LedgerDir: filepath.Join(home, ".aimux", "ledger")}
}

// Apply sets the cost of each agent whose session the last reading holds, and starts a new reading on the side
// when the last is older than the TTL. Before the first reading, and for a nil SessionSpend, nothing changes.
func (s *SessionSpend) Apply(agents []agent.Agent) {
	if s == nil {
		return
	}
	s.mu.Lock()
	ttl := s.TTL
	if ttl == 0 {
		ttl = 15 * time.Second
	}
	if !s.reading && (s.spent == nil || time.Since(s.readAt) >= ttl) {
		s.reading = true
		go s.Refresh()
	}
	spent, inBox := s.spent, s.inBox
	s.mu.Unlock()
	own := map[string]bool{} // sessions that are rows of their own
	for i := range agents {
		a := &agents[i]
		if p, ok := spent[a.SessionID]; ok { // the reading holds no calls without a session
			a.EstCostUSD, a.CostFromLedger, a.CostFloor, a.CostUnknown = p.USD, true, p.Floor, false
			a.CostKey = ledgerKey(*a)
			own[a.SessionID] = true
		}
	}
	for i := range agents {
		a := &agents[i]
		if !a.SandboxRow() {
			continue
		}
		if p, ok := sandboxPrice(inBox[a.SandboxName], a.StartTime, own); ok {
			a.EstCostUSD, a.CostFromLedger, a.CostFloor, a.CostUnknown = p.USD, true, p.Floor, false
			a.CostKey = ledgerKey(*a)
		}
	}
}

// sandboxPrice sums the sessions of a sandbox that started at or after created (all of them when it is zero),
// leaving out those counted on rows of their own. No such session: no price.
func sandboxPrice(sessions []boxSession, created time.Time, own map[string]bool) (Price, bool) {
	var sum Price
	found := false
	for _, ss := range sessions {
		if own[ss.id] || (!created.IsZero() && ss.started.Before(created)) {
			continue
		}
		found = true
		sum.USD += ss.price.USD
		sum.Floor = sum.Floor || ss.price.Floor
		sum.Priced = sum.Priced || ss.price.Priced
	}
	return sum, found
}

// Refresh reads the ledger now. A reading that fails keeps the last good one.
func (s *SessionSpend) Refresh() {
	r, err := s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readAt, s.reading = time.Now(), false
	if err != nil {
		if s.spent == nil {
			s.spent = map[string]Price{}
		}
		return
	}
	s.spent, s.inBox = r.spent, r.inBox
}

// load prices every session's model calls from the ledger's index, in one query that also says each session's
// sandbox and start. No ledger is no spend.
func (s *SessionSpend) load() (spendReading, error) {
	spent := map[string]Price{}
	r := spendReading{spent: spent, inBox: map[string][]boxSession{}}
	ix, ok, err := openLedgerIndex(s.LedgerDir)
	if err != nil || !ok {
		return r, err
	}
	defer func() { _ = ix.Close() }()
	rows, err := ix.DB().Query(`SELECT m.session, coalesce(s.sandbox, ''), coalesce(s.first_at, 0), m.engine, m.request_model,
		m.response_model, m.input_tokens, m.cached_tokens, m.cache_write_tokens, m.cache_write_1h_tokens, m.output_tokens,
		m.partial, m.usage_unknown, m.outcome, m.advisor_model, m.advisor_calls, m.advisor_input_tokens, m.advisor_cached_tokens,
		m.advisor_cache_write_tokens, m.advisor_output_tokens FROM model_calls m LEFT JOIN sessions s ON s.id = m.session WHERE m.session != ''`)
	if err != nil {
		return r, err
	}
	defer func() { _ = rows.Close() }()
	type box struct {
		name    string
		started int64
	}
	boxOf := map[string]box{}
	for rows.Next() {
		var l ledger.Line
		var oneHour sql.NullInt64
		var b box
		if err := rows.Scan(&l.Session, &b.name, &b.started, &l.Engine, &l.RequestModel, &l.ResponseModel, &l.InputTokens,
			&l.CacheRead, &l.CacheWrite, &oneHour, &l.OutputTokens, &l.Partial, &l.UsageUnknown, &l.Outcome, &l.AdvisorModel,
			&l.AdvisorCalls, &l.AdvisorInputTokens, &l.AdvisorCacheRead, &l.AdvisorCacheWrite, &l.AdvisorOutputTokens); err != nil {
			return r, err
		}
		if b.name != "" {
			boxOf[l.Session] = b
		}
		if oneHour.Valid {
			l.CacheWrite1h = &oneHour.Int64
		}
		p := CallPrice(l)
		sum := spent[l.Session]
		sum.USD += p.USD
		// What may be missing makes the sum a floor: an unpriced call, a call whose final usage never came, an
		// answered call with no usage at all (a refused one with none cost nothing).
		missing := !p.Priced || l.Partial || (l.UsageUnknown && l.Outcome == ledger.OutcomeOK)
		sum.Floor = sum.Floor || p.Floor || missing
		sum.Priced = sum.Priced || p.Priced
		spent[l.Session] = sum
	}
	if err := rows.Err(); err != nil {
		return r, err
	}
	for id, b := range boxOf {
		r.inBox[b.name] = append(r.inBox[b.name], boxSession{id: id, started: time.UnixMilli(b.started), price: spent[id]})
	}
	return r, nil
}

// ledgerKey is what a ledger-priced cost is counted once by in a total: the session, or for a sandbox row (no
// session of its own) the sandbox. Two processes can hold one session, and a sandbox can be listed twice. Apply
// puts it on each ledger-priced agent as CostKey, so the dashboard, which sums the costs it is sent, counts by it too.
func ledgerKey(a agent.Agent) string {
	if a.SandboxRow() {
		return "sandbox:" + a.SandboxName
	}
	return a.SessionID
}

// TotalCost is what the headers show: the agents' costs summed, and whether the sum is a floor (any of them is).
// A session (or sandbox) the ledger priced is counted once, though two processes may hold it.
func TotalCost(agents []agent.Agent) (usd float64, floor bool) {
	counted := map[string]bool{}
	for _, a := range agents {
		if a.CostFromLedger {
			if counted[ledgerKey(a)] {
				continue
			}
			counted[ledgerKey(a)] = true
		}
		usd += a.EstCostUSD
		floor = floor || a.CostFloor || a.CostUnknown
	}
	return usd, floor
}
