package index

import (
	"database/sql"
	"fmt"

	"github.com/zanetworker/aimux/internal/ledger"
)

// fileCounts is what one file's lines added that no table holds.
type fileCounts struct{ torn, skipped, unmatched int }

// folder folds lines into the tables inside one transaction. What would cost a statement per line and is only a
// running figure (a writer's numbering, a session's first and last line) is kept in memory and written at the end.
type folder struct {
	tx                                  *sql.Tx
	model, tool, ask, agent, sess, fact *sql.Stmt
	writers                             map[string]*writerSeqs
	sessions                            map[string]*sessionSpan
}

type writerSeqs struct{ lo, hi, n uint64 }

// sessionSpan is a session's first and last line in what was folded, and the harness its call lines named: lines
// from before session lines were written say it there.
type sessionSpan struct {
	first, last int64
	harness     string
	harnessAt   int64
}

func newFolder(tx *sql.Tx) (*folder, error) {
	f := &folder{tx: tx, writers: map[string]*writerSeqs{}, sessions: map[string]*sessionSpan{}}
	for _, p := range []struct {
		to  **sql.Stmt
		sql string
	}{
		{&f.model, `INSERT OR IGNORE INTO model_calls (writer, seq, session, agent, call, at, turn, request, role, side, engine, request_model,
			response_model, effort, reasoned, input_tokens, cached_tokens, cache_write_tokens, output_tokens, estimated, usage_unknown, ttfb_ms,
			duration_ms, outcome, learned, status, limit_kind, cache_write_1h_tokens, partial,
			advisor_model, advisor_calls, advisor_input_tokens, advisor_cached_tokens, advisor_cache_write_tokens, advisor_output_tokens,
			request_bytes, sent_bytes, images, upload_ms, compression)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`},
		// The earliest line of its class is the row, by time, then writer, then number: a total order, so the
		// row is the same whatever order the lines came in.
		{&f.tool, `INSERT INTO tool_rows (session, k, secondary, call, writer, seq, agent, at, turn, tool, server, outcome, error_type,
			duration_ms, prompt, learned) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(session, k, secondary) DO UPDATE SET call = excluded.call, writer = excluded.writer, seq = excluded.seq,
				agent = excluded.agent, at = excluded.at, turn = excluded.turn, tool = excluded.tool, server = excluded.server,
				outcome = excluded.outcome, error_type = excluded.error_type, duration_ms = excluded.duration_ms, prompt = excluded.prompt,
				learned = excluded.learned
			WHERE (excluded.at, excluded.writer, excluded.seq) < (tool_rows.at, tool_rows.writer, tool_rows.seq)`},
		{&f.ask, `INSERT INTO asks (session, call, model_call, at) VALUES (?,?,?,?)
			ON CONFLICT(session, call) DO UPDATE SET model_call = excluded.model_call, at = excluded.at
			WHERE (excluded.at, excluded.model_call) < (asks.at, asks.model_call)`},
		{&f.fact, `INSERT OR IGNORE INTO facts (writer, seq, kind, session, agent, at, harness, harness_version, place, sandbox, started_by,
			parent, type, learned) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`},
		{&f.agent, factUpsert("agents", []string{"session", "agent"}, agentFacts, "")},
		{&f.sess, factUpsert("sessions", []string{"id"}, sessionFacts,
			"first_at = min(first_at, excluded.first_at), last_at = max(last_at, excluded.last_at)")},
	} {
		stmt, err := tx.Prepare(p.sql)
		if err != nil {
			return nil, fmt.Errorf("ledger index: %w", err)
		}
		*p.to = stmt
	}
	return f, nil
}

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

// facts is the arguments of a fact statement: each value with the line's time, or no time for a value not given.
func facts(at int64, values ...string) []any {
	out := make([]any, 0, 2*len(values))
	for _, v := range values {
		if v == "" {
			out = append(out, "", int64(0))
		} else {
			out = append(out, v, at)
		}
	}
	return out
}

// line folds one ledger line. The rules are ledger.Count's, applied one line at a time.
func (f *folder) line(l ledger.Line, counts *fileCounts) error {
	at := l.At.UnixMilli()
	w := f.writers[l.Writer]
	if w == nil {
		w = &writerSeqs{lo: l.Seq, hi: l.Seq}
		f.writers[l.Writer] = w
	}
	w.lo, w.hi, w.n = min(w.lo, l.Seq), max(w.hi, l.Seq), w.n+1

	if l.Session != "" {
		s := f.sessions[l.Session]
		if s == nil {
			s = &sessionSpan{first: at, last: at}
			f.sessions[l.Session] = s
		}
		s.first, s.last = min(s.first, at), max(s.last, at)
		if l.Kind != ledger.KindSession && l.Harness != "" && (at > s.harnessAt || (at == s.harnessAt && l.Harness > s.harness)) {
			s.harness, s.harnessAt = l.Harness, at
		}
	}

	if (l.Kind == ledger.KindSession || l.Kind == ledger.KindAgent) && l.Session != "" {
		if _, err := f.fact.Exec(l.Writer, l.Seq, string(l.Kind), l.Session, l.Agent, at, l.Harness, l.HarnessVersion, l.Place, l.Sandbox,
			l.StartedBy, l.AgentParent, l.AgentType, l.Learned); err != nil {
			return err
		}
	}
	switch l.Kind {
	case ledger.KindSession:
		if l.Session == "" {
			counts.unmatched++
			return nil
		}
		args := append([]any{l.Session}, facts(at, l.Harness, l.HarnessVersion, l.Place, l.Sandbox, l.StartedBy, l.Profile, l.ProfileDigest, launcherOf(l))...)
		_, err := f.sess.Exec(append(args, at, at)...)
		return err
	case ledger.KindAgent:
		if l.Session == "" || l.Agent == "" {
			counts.unmatched++
			return nil
		}
		_, err := f.agent.Exec(append([]any{l.Session, l.Agent}, facts(at, l.AgentParent, l.AgentType)...)...)
		return err
	case ledger.KindModelCall:
		var reasoned any
		if l.Reasoned != nil {
			reasoned = flag(*l.Reasoned)
		}
		if _, err := f.model.Exec(l.Writer, l.Seq, l.Session, l.Agent, l.Call, at, l.Turn, l.Request, l.Role, flag(l.Side), l.Engine,
			l.RequestModel, l.ResponseModel, l.Effort, reasoned, l.InputTokens, l.CacheRead, l.CacheWrite, l.OutputTokens,
			flag(l.Estimated), flag(l.UsageUnknown), l.TTFBMillis, l.DurationMs, l.Outcome, l.Learned, l.Status, l.Limit, l.CacheWrite1h, flag(l.Partial),
			l.AdvisorModel, l.AdvisorCalls, l.AdvisorInputTokens, l.AdvisorCacheRead, l.AdvisorCacheWrite, l.AdvisorOutputTokens,
			l.RequestBytes, l.RequestSentBytes, l.Images, l.UploadMillis, l.Compression); err != nil {
			return err
		}
		if l.Session == "" || l.Call == "" {
			return nil
		}
		for _, id := range l.Asks {
			if _, err := f.ask.Exec(l.Session, id, l.Call, at); err != nil {
				return err
			}
		}
		return nil
	case ledger.KindToolCall:
		k := l.Call
		if k == "" {
			if l.Secondary {
				counts.unmatched++ // Count's rule 3: a cross-check that names no call can be matched to nothing
				return nil
			}
			k = fmt.Sprintf("%s#%d", l.Writer, l.Seq)
		}
		_, err := f.tool.Exec(l.Session, k, flag(l.Secondary), l.Call, l.Writer, l.Seq, l.Agent, at, l.Turn, l.ToolName, l.ToolServer,
			l.Outcome, l.ErrorType, l.DurationMs, l.PromptID, l.Learned)
		return err
	}
	return nil // a switch or a verdict: no table reads them yet
}

// flush writes the running figures and ends the folder's statements.
func (f *folder) flush() error {
	for id, s := range f.sessions {
		// The harness a session's calls name, and no other fact: one empty value per remaining session fact.
		args := append([]any{id}, facts(s.harnessAt, append([]string{s.harness}, make([]string, len(sessionFacts)-1)...)...)...)
		if _, err := f.sess.Exec(append(args, s.first, s.last)...); err != nil {
			return err
		}
	}
	for name, w := range f.writers {
		if _, err := f.tx.Exec(`INSERT INTO writers (writer, min_seq, max_seq, n) VALUES (?,?,?,?) ON CONFLICT(writer) DO UPDATE SET
			min_seq = min(min_seq, excluded.min_seq), max_seq = max(max_seq, excluded.max_seq), n = n + excluded.n`, name, w.lo, w.hi, w.n); err != nil {
			return err
		}
	}
	for _, stmt := range []*sql.Stmt{f.model, f.tool, f.ask, f.agent, f.sess, f.fact} {
		_ = stmt.Close()
	}
	return nil
}

// launcherOf is what of aimux started the session a session line is about. A line written by the launcher
// before it said so (a launch from a profile, recorded before aimux.launcher existed) was still a spawn.
func launcherOf(l ledger.Line) string {
	if l.Launcher == "" && l.Writer == "launcher" {
		return "spawn"
	}
	return l.Launcher
}
