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
type SessionSpend struct {
	LedgerDir string
	TTL       time.Duration // how long one reading serves; 0: 15 s

	mu      sync.Mutex
	reading bool
	readAt  time.Time
	spent   map[string]Price // by session; Floor: part of it was priced at the cheap end of a guess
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
	spent := s.spent
	s.mu.Unlock()
	for i := range agents {
		a := &agents[i]
		if p, ok := spent[a.SessionID]; ok { // the reading holds no calls without a session
			a.EstCostUSD, a.CostFromLedger, a.CostFloor, a.CostUnknown = p.USD, true, p.Floor, false
		}
	}
}

// Refresh reads the ledger now. A reading that fails keeps the last good one.
func (s *SessionSpend) Refresh() {
	spent, err := s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readAt, s.reading = time.Now(), false
	if err != nil {
		if s.spent == nil {
			s.spent = map[string]Price{}
		}
		return
	}
	s.spent = spent
}

// load prices every session's model calls from the ledger's index. No ledger is no spend.
func (s *SessionSpend) load() (map[string]Price, error) {
	spent := map[string]Price{}
	ix, ok, err := openLedgerIndex(s.LedgerDir)
	if err != nil || !ok {
		return spent, err
	}
	defer func() { _ = ix.Close() }()
	rows, err := ix.DB().Query(`SELECT session, engine, request_model, response_model, input_tokens, cached_tokens,
		cache_write_tokens, cache_write_1h_tokens, output_tokens, partial, usage_unknown, outcome FROM model_calls WHERE session != ''`)
	if err != nil {
		return spent, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var l ledger.Line
		var oneHour sql.NullInt64
		if err := rows.Scan(&l.Session, &l.Engine, &l.RequestModel, &l.ResponseModel, &l.InputTokens, &l.CacheRead,
			&l.CacheWrite, &oneHour, &l.OutputTokens, &l.Partial, &l.UsageUnknown, &l.Outcome); err != nil {
			return spent, err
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
	return spent, rows.Err()
}

// TotalCost is what the headers show: the agents' costs summed, and whether the sum is a floor (any of them is).
// A session the ledger priced is counted once, though two processes may hold it.
func TotalCost(agents []agent.Agent) (usd float64, floor bool) {
	counted := map[string]bool{}
	for _, a := range agents {
		if a.CostFromLedger {
			if counted[a.SessionID] {
				continue
			}
			counted[a.SessionID] = true
		}
		usd += a.EstCostUSD
		floor = floor || a.CostFloor || a.CostUnknown
	}
	return usd, floor
}
