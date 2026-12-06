package controller

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A session is answered by the model it names. This is the check of that, from the ledger: the main-conversation
// calls whose answer came from another model. It should find none; the proxy refuses such a request. It exists
// because for two days it did not, and nothing an owner looks at said so.

// SameModel reports whether the model that answered is the one that was asked for. A provider's dated name for a
// model (claude-sonnet-5-5-20261001), a window marker on the name asked ([1m]) and a named upstream's prefix
// (enmaas:<model>, vertex:<model>) and a Vertex version on the name asked (claude-opus-5-5@20261001, answered
// as the model's own name or its dated name) are the same model. A call nothing answered, or that named no
// model, substitutes nothing.
func SameModel(asked, served string) bool {
	if asked == "" || served == "" {
		return true
	}
	if i := strings.IndexByte(asked, '['); i > 0 {
		asked = asked[:i]
	}
	if asked == served {
		return true
	}
	if sameVersioned(asked, served) {
		return true
	}
	// A named upstream may answer with the model's own name, without the prefix that chose the upstream.
	_, bare, ok := strings.Cut(asked, ":")
	return ok && sameVersioned(bare, served)
}

// sameVersioned: the same model, at the same version when both name one.
func sameVersioned(asked, served string) bool {
	askedBase, askedVersion := modelVersion(asked)
	servedBase, servedVersion := modelVersion(served)
	return askedBase == servedBase && (askedVersion == "" || servedVersion == "" || askedVersion == servedVersion)
}

// modelVersion splits a model name into the model and a dated version: claude-opus-5-5@20261001 (Vertex) and
// claude-opus-5-5-20261001 (a provider's dated name) are both claude-opus-5-5 at 20261001. Anything else after
// an @ or a dash is part of the name.
func modelVersion(name string) (base, version string) {
	if b, v, ok := strings.Cut(name, "@"); ok && isDate(v) {
		return b, v
	}
	if i := strings.LastIndexByte(name, '-'); i > 0 && isDate(name[i+1:]) {
		return name[:i], name[i+1:]
	}
	return name, ""
}

// isDate: eight digits.
func isDate(v string) bool { return len(v) == 8 && strings.Trim(v, "0123456789") == "" }

// ServedMismatch is one session's main conversation answered by another model than it named.
type ServedMismatch struct {
	Session string    `json:"session"`
	Asked   string    `json:"asked"`
	Served  string    `json:"served"`
	Calls   int       `json:"calls"`
	LastAt  time.Time `json:"last_at"`
}

// ServedReport is the check over a stretch of time.
type ServedReport struct {
	MainCalls      int              `json:"main_calls"`      // main-conversation calls that were answered
	MainMismatched int              `json:"main_mismatched"` // those answered by another model than named
	Main           []ServedMismatch `json:"main"`            // per session and pair of names, latest first
	// SideMismatched counts the harness's side calls and subagents answered by another model. That is allowed:
	// they may name a model their shell cannot reach, and the answer says which model wrote it.
	SideMismatched int `json:"side_mismatched"`
}

// ServedMismatches reads the ledger's index for model calls since a time (all of them for the zero time). A
// missing ledger is an empty report.
func ServedMismatches(dir string, since time.Time) (ServedReport, error) {
	report := ServedReport{Main: []ServedMismatch{}}
	ix, ok, err := openLedgerIndex(dir)
	if err != nil || !ok {
		return report, err
	}
	defer func() { _ = ix.Close() }()
	from := int64(0)
	if !since.IsZero() {
		from = since.UnixMilli()
	}
	type key struct{ session, asked, served string }
	found := map[key]*ServedMismatch{}
	// Grouped by the database; which pairs are the same model is this package's rule, applied to each group.
	err = each(ix.DB(), `SELECT session, agent, role, side, request_model, response_model, count(*), max(at) FROM model_calls
		WHERE at >= ? AND session != '' AND response_model != '' GROUP BY 1, 2, 3, 4, 5, 6`, []any{from}, func(scan func(...any) error) error {
		var session, agent, role, asked, served string
		var side bool
		var calls int
		var last int64
		if err := scan(&session, &agent, &role, &side, &asked, &served, &calls, &last); err != nil {
			return err
		}
		main := rowAgent(agent, role, side) == "root"
		if main {
			report.MainCalls += calls
		}
		if SameModel(asked, served) {
			return nil
		}
		if !main {
			report.SideMismatched += calls
			return nil
		}
		report.MainMismatched += calls
		k := key{session, asked, served}
		m := found[k]
		if m == nil {
			m = &ServedMismatch{Session: session, Asked: asked, Served: served}
			found[k] = m
		}
		m.Calls += calls
		if at := time.UnixMilli(last).UTC(); at.After(m.LastAt) {
			m.LastAt = at
		}
		return nil
	})
	for _, m := range found {
		report.Main = append(report.Main, *m)
	}
	slices.SortFunc(report.Main, func(a, b ServedMismatch) int {
		return cmp.Or(b.LastAt.Compare(a.LastAt), cmp.Compare(a.Session, b.Session), cmp.Compare(a.Asked, b.Asked))
	})
	return report, err
}

// ServedLast is the last answer of a session's main conversation.
type ServedLast struct {
	Asked    string    `json:"asked"`
	Answered string    `json:"answered"`
	Engine   string    `json:"engine"`
	At       time.Time `json:"at"`
	Same     bool      `json:"same"` // the model that answered is the one asked for
}

// LastAnswer reads the last answered call of a session's main conversation from the ledger's index. session is
// its id or the start of it. ok is false when there is no ledger, no such session, or no answered call of it yet.
func LastAnswer(dir, session string) (last ServedLast, ok bool, err error) {
	if session == "" {
		return last, false, nil
	}
	ix, open, err := openLedgerIndex(dir)
	if err != nil || !open {
		return last, false, err
	}
	defer func() { _ = ix.Close() }()
	// The newest answered calls, newest first; the first that is the main conversation's is the one.
	err = each(ix.DB(), `SELECT agent, role, side, request_model, response_model, engine, at FROM model_calls
		WHERE substr(session, 1, length(?1)) = ?1 AND response_model != '' ORDER BY at DESC LIMIT 50`, []any{session},
		func(scan func(...any) error) error {
			var agent, role, asked, answered, engine string
			var side bool
			var at int64
			if err := scan(&agent, &role, &side, &asked, &answered, &engine, &at); err != nil {
				return err
			}
			if !ok && rowAgent(agent, role, side) == "root" {
				last, ok = ServedLast{Asked: asked, Answered: answered, Engine: engine, At: time.UnixMilli(at).UTC(), Same: SameModel(asked, answered)}, true
			}
			return nil
		})
	return last, ok, err
}

// servedFinding is the diagnosis's line about the check; none when it was not run.
func servedFinding(f ProxyFacts) []ProxyFinding {
	switch {
	case f.ServedError != "":
		return []ProxyFinding{{ID: "served", Level: FindingWarn, Detail: "whether sessions were answered by the model they named could not be checked: " + f.ServedError}}
	case f.Served == nil:
		return nil
	}
	r := f.Served
	if r.MainMismatched == 0 {
		detail := fmt.Sprintf("all %d main-conversation calls of the last 7 days were answered by the model they named", r.MainCalls)
		if r.MainCalls == 0 {
			detail = "no main-conversation calls in the last 7 days to check"
		}
		return []ProxyFinding{{ID: "served", Level: FindingOK, Detail: detail}}
	}
	sessions := map[string]bool{}
	for _, m := range r.Main {
		sessions[m.Session] = true
	}
	first := r.Main[0]
	short := first.Session
	if len(short) > 8 {
		short = short[:8]
	}
	word := "sessions"
	if len(sessions) == 1 {
		word = "session"
	}
	detail := fmt.Sprintf("%d of %d main-conversation calls of the last 7 days, in %d %s, were answered by another model than they named; latest: %s asked %s, answered by %s (%d calls)",
		r.MainMismatched, r.MainCalls, len(sessions), word, short, first.Asked, first.Served, first.Calls)
	look := "aimux timeline " + short + " (what answered each call)"
	// What happened before the running proxy started is history: it cannot be undone, and the proxy that did it
	// is gone. It is said, and it is not a thing to fix. One since the start means the running proxy did it.
	if !f.StartedAt.IsZero() && first.LastAt.Before(f.StartedAt) {
		return []ProxyFinding{{ID: "served", Level: FindingOK, Detail: detail + "; none since the running proxy started", Fix: look}}
	}
	return []ProxyFinding{{ID: "served", Level: FindingFail, Detail: detail,
		Fix: look + "; a proxy from build 394 on refuses such a request: aimux upgrade model-proxy"}}
}

// EnginesLastAnswered is, per engine, when the newest call it answered was made: an ok outcome with a model
// that answered, written by one proxy (writer, its ledger name) since since, when it started. An engine's name
// says nothing of its target across restarts or proxies, so only calls from the running process show access to
// the target it has now. An engine with none is left out, and a machine with no ledger has none.
func EnginesLastAnswered(dir, writer string, since time.Time) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	ix, open, err := openLedgerIndex(dir)
	if err != nil || !open {
		return out, err
	}
	defer func() { _ = ix.Close() }()
	err = each(ix.DB(), `SELECT engine, MAX(at) FROM model_calls WHERE outcome = 'ok' AND response_model != '' AND engine != ''
		AND writer = ?1 AND at >= ?2 GROUP BY engine`, []any{writer, since.UnixMilli()}, func(scan func(...any) error) error {
		var engine string
		var at int64
		if err := scan(&engine, &at); err != nil {
			return err
		}
		out[engine] = time.UnixMilli(at).UTC()
		return nil
	})
	return out, err
}
