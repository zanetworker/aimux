package index

import (
	"database/sql"
	"fmt"
	"strings"
)

// schemaVersion names the shape of the tables below. An index of another version is dropped and built again
// from the files: nothing in it is the truth.
const schemaVersion = "12"

// sessionFacts and agentFacts are the columns that hold a fact, each with the time of the line that said it, so
// that the latest word wins whatever order the lines arrive in.
var (
	sessionFacts = []string{"harness", "harness_version", "place", "sandbox", "started_by", "profile", "profile_digest", "launcher"}
	agentFacts   = []string{"parent", "type"}
)

func factColumns(facts []string) string {
	var b strings.Builder
	for _, f := range facts {
		fmt.Fprintf(&b, "%s TEXT NOT NULL DEFAULT '', %s_at INTEGER NOT NULL DEFAULT 0, ", f, f)
	}
	return b.String()
}

// countablePrimary is the test Count applies before a primary line may be the record of a call.
const countablePrimary = "secondary = 0 AND (session != '' OR writer = 'tool-gateway')"

func schemaSQL() []string {
	return []string{
		`CREATE TABLE files (name TEXT PRIMARY KEY, offset INTEGER NOT NULL, head_len INTEGER NOT NULL, head_hash TEXT NOT NULL,
			torn INTEGER NOT NULL DEFAULT 0, skipped INTEGER NOT NULL DEFAULT 0, unmatched INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE writers (writer TEXT PRIMARY KEY, min_seq INTEGER NOT NULL, max_seq INTEGER NOT NULL, n INTEGER NOT NULL)`,
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, ` + factColumns(sessionFacts) + `first_at INTEGER NOT NULL, last_at INTEGER NOT NULL)`,
		`CREATE TABLE agents (session TEXT NOT NULL, agent TEXT NOT NULL, ` + factColumns(agentFacts) + `PRIMARY KEY (session, agent))`,
		// Every session and agent line as it was said. sessions and agents hold the latest word; a reader that
		// asks what was true when a call was made (the harness's version then) reads the last fact before it.
		`CREATE TABLE facts (writer TEXT NOT NULL, seq INTEGER NOT NULL, kind TEXT NOT NULL, session TEXT NOT NULL, agent TEXT NOT NULL,
			at INTEGER NOT NULL, harness TEXT NOT NULL, harness_version TEXT NOT NULL, place TEXT NOT NULL, sandbox TEXT NOT NULL,
			started_by TEXT NOT NULL, parent TEXT NOT NULL, type TEXT NOT NULL, learned TEXT NOT NULL, PRIMARY KEY (writer, seq))`,
		`CREATE INDEX facts_session ON facts (session, agent, at)`,
		`CREATE TABLE model_calls (writer TEXT NOT NULL, seq INTEGER NOT NULL, session TEXT NOT NULL, agent TEXT NOT NULL, call TEXT NOT NULL,
			at INTEGER NOT NULL, turn TEXT NOT NULL, request TEXT NOT NULL, role TEXT NOT NULL, side INTEGER NOT NULL, engine TEXT NOT NULL,
			request_model TEXT NOT NULL, response_model TEXT NOT NULL, effort TEXT NOT NULL, reasoned INTEGER,
			input_tokens INTEGER NOT NULL, cached_tokens INTEGER NOT NULL, cache_write_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL,
			estimated INTEGER NOT NULL, usage_unknown INTEGER NOT NULL, ttfb_ms INTEGER NOT NULL, duration_ms INTEGER NOT NULL,
			outcome TEXT NOT NULL, learned TEXT NOT NULL, status INTEGER NOT NULL, limit_kind TEXT NOT NULL,
			cache_write_1h_tokens INTEGER, partial INTEGER NOT NULL,
			advisor_model TEXT NOT NULL, advisor_calls INTEGER NOT NULL, advisor_input_tokens INTEGER NOT NULL,
			advisor_cached_tokens INTEGER NOT NULL, advisor_cache_write_tokens INTEGER NOT NULL, advisor_output_tokens INTEGER NOT NULL,
			request_bytes INTEGER NOT NULL, sent_bytes INTEGER NOT NULL, images INTEGER NOT NULL, upload_ms INTEGER, compression TEXT NOT NULL,
			PRIMARY KEY (writer, seq))`,
		`CREATE INDEX model_calls_at ON model_calls (at)`,
		`CREATE INDEX model_calls_session ON model_calls (session, at)`,
		`CREATE INDEX model_calls_call ON model_calls (session, call)`,
		// One row per call and class of line: the record (secondary 0) and what another writer said of it
		// (secondary 1), each the earliest of its class. k is the call id, or the line's own name when it has none.
		`CREATE TABLE tool_rows (session TEXT NOT NULL, k TEXT NOT NULL, secondary INTEGER NOT NULL, call TEXT NOT NULL, writer TEXT NOT NULL,
			seq INTEGER NOT NULL, agent TEXT NOT NULL, at INTEGER NOT NULL, turn TEXT NOT NULL, tool TEXT NOT NULL, server TEXT NOT NULL,
			outcome TEXT NOT NULL, error_type TEXT NOT NULL, duration_ms INTEGER NOT NULL, prompt TEXT NOT NULL, learned TEXT NOT NULL,
			PRIMARY KEY (session, k, secondary))`,
		`CREATE INDEX tool_rows_at ON tool_rows (at)`,
		`CREATE INDEX tool_rows_call ON tool_rows (call)`,
		`CREATE TABLE asks (session TEXT NOT NULL, call TEXT NOT NULL, model_call TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (session, call))`,
		// reported_at is when the harness said the call finished (the report's own time), 0 when it said nothing:
		// the record's at is when the model proxy saw the result, which for calls run together is when the
		// slowest of them finished.
		// tool_calls is the tool calls that count, by ledger.Count's rules: the record of each, with what a line
		// of the same session knew that the record lacks, and the model call that asked for it; and a witness
		// that is the only line of its call.
		`CREATE VIEW tool_calls AS
			SELECT p.session, p.k, p.call, p.secondary, p.writer, p.agent, p.at, p.turn, p.tool, p.server, p.outcome,
				CASE WHEN p.error_type != '' THEN p.error_type ELSE COALESCE(s.error_type, '') END AS error_type,
				CASE WHEN p.duration_ms != 0 THEN p.duration_ms ELSE COALESCE(s.duration_ms, 0) END AS duration_ms,
				CASE WHEN p.prompt != '' THEN p.prompt ELSE COALESCE(s.prompt, '') END AS prompt,
				p.learned, COALESCE(a.model_call, '') AS asked_by,
				COALESCE(s.at, 0) AS reported_at
			FROM tool_rows p
			LEFT JOIN tool_rows s ON p.secondary = 0 AND p.session != '' AND s.secondary = 1 AND s.session = p.session AND s.k = p.k
			LEFT JOIN asks a ON p.session != '' AND a.session = p.session AND a.call = p.call
			WHERE (p.secondary = 0 AND (p.session != '' OR p.writer = 'tool-gateway'))
				OR (p.secondary = 1 AND NOT (p.session != '' AND p.learned = 'reported')
					AND NOT EXISTS (SELECT 1 FROM tool_rows q WHERE q.call = p.call AND q.` + strings.ReplaceAll(countablePrimary, " OR ", " OR q.") + `))`,
		// tool_reports is what a harness reported about a call nothing recorded: evidence, never counted.
		`CREATE VIEW tool_reports AS
			SELECT * FROM tool_rows p WHERE p.secondary = 1 AND p.session != '' AND p.learned = 'reported'
				AND NOT EXISTS (SELECT 1 FROM tool_rows q WHERE q.session = p.session AND q.k = p.k AND q.secondary = 0)`,
	}
}

var schemaObjects = []string{"VIEW tool_reports", "VIEW tool_calls", "TABLE asks", "TABLE tool_rows", "TABLE model_calls", "TABLE facts", "TABLE agents", "TABLE sessions", "TABLE writers", "TABLE files"}

// ensureSchema leaves the database with this build's tables, dropping whatever another version left.
func ensureSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	var have string
	if err := tx.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&have); err != nil && err != sql.ErrNoRows {
		return err
	}
	if have == schemaVersion {
		return tx.Commit()
	}
	for _, object := range schemaObjects {
		if _, err := tx.Exec("DROP " + object[:strings.Index(object, " ")] + " IF EXISTS " + object[strings.Index(object, " ")+1:]); err != nil {
			return err
		}
	}
	for _, statement := range schemaSQL() {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("ledger index schema: %w", err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('schema', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, schemaVersion); err != nil {
		return err
	}
	return tx.Commit()
}

// factUpsert is the statement that folds one line's facts into a row: a value that is given replaces one that is
// not; of two that are given the later line's wins, and of two said at the same instant the greater, so that the
// row does not depend on which arrived first.
func factUpsert(table string, keys, facts []string, extra string) string {
	cols := append([]string{}, keys...)
	var sets []string
	for _, f := range facts {
		cols = append(cols, f, f+"_at")
		sets = append(sets,
			fmt.Sprintf(`%[1]s = CASE WHEN excluded.%[1]s = '' THEN %[1]s WHEN %[1]s = '' OR excluded.%[1]s_at > %[1]s_at THEN excluded.%[1]s
				WHEN excluded.%[1]s_at = %[1]s_at THEN max(%[1]s, excluded.%[1]s) ELSE %[1]s END`, f),
			fmt.Sprintf(`%[1]s_at = CASE WHEN excluded.%[1]s = '' THEN %[1]s_at WHEN %[1]s = '' THEN excluded.%[1]s_at ELSE max(%[1]s_at, excluded.%[1]s_at) END`, f))
	}
	if extra != "" {
		cols = append(cols, "first_at", "last_at")
		sets = append(sets, extra)
	}
	return fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) ON CONFLICT(%s) DO UPDATE SET %s`,
		table, strings.Join(cols, ", "), strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", "), strings.Join(keys, ", "), strings.Join(sets, ", "))
}
