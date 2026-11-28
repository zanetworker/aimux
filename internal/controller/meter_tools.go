package controller

import (
	"errors"
	"fmt"
	"os"

	"github.com/zanetworker/aimux/internal/ledger/index"
)

// MeterByTool groups by tool: the tool calls of the ledger, where every other grouping is of its model calls.
const MeterByTool MeterBy = "tool"

// ToolRow is the calls of one tool. An MCP tool is told apart by its server.
type ToolRow struct {
	Server string `json:"server,omitempty"` // the MCP server; empty for a tool of the harness
	Tool   string `json:"tool"`             // empty when no line named it
	Calls  int    `json:"calls"`
	Failed int    `json:"failed"`
	// Timed is how many of the calls have a known duration, and DurationMs the sum over those: a duration is what
	// the harness reported, and not every call has one.
	Timed      int   `json:"timed"`
	DurationMs int64 `json:"duration_ms"`
}

// ToolReport is the ledger's tool calls, summed, with what could not be counted said beside them.
type ToolReport struct {
	Rows  []ToolRow `json:"rows"` // most calls first
	Total ToolRow   `json:"total"`
	// NotReturned is tool calls a model asked for that never came back, though their session went on.
	NotReturned int `json:"not_returned"`
	// Reported is tool calls a harness reported that nothing recorded: in no row.
	Reported   int  `json:"reported"`
	Unmatched  int  `json:"unmatched"` // lines that could be tied to no call
	Skipped    int  `json:"skipped"`
	Torn       int  `json:"torn"`
	Missing    int  `json:"missing"` // lines absent from a writer's numbering
	Incomplete bool `json:"incomplete"`
	Files      int  `json:"files"`
}

// ToolMeter sums the ledger's tool calls per tool, through the index beside the ledger's files (which it brings
// up to date first). opts.Since and opts.Session narrow it as they narrow Meter. A missing folder is an empty
// report, and none is made by asking.
func ToolMeter(dir string, opts MeterOptions) (ToolReport, error) {
	report := ToolReport{Rows: []ToolRow{}}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return report, nil
	}
	ix, err := index.Open(dir)
	if err != nil {
		return report, err
	}
	defer func() { _ = ix.Close() }()
	if err := ix.Refresh(); err != nil {
		return report, err
	}
	stats := ix.Stats()
	report.Files, report.Torn, report.Skipped, report.Unmatched, report.Missing = stats.Files, stats.Torn, stats.Skipped, stats.Unmatched, int(min(stats.Missing, 1<<31)) // #nosec G115 -- bounded
	report.Incomplete = stats.Torn > 0 || stats.Skipped > 0 || stats.Missing > 0
	db := ix.DB()

	// A shortened id must name one session, by the meter's rule.
	session, exact := opts.Session, false
	if session != "" {
		var matches, same int
		if err := db.QueryRow(`SELECT count(*), COALESCE(sum(session = ?1), 0) FROM (
			SELECT session FROM tool_calls WHERE substr(session, 1, length(?1)) = ?1 GROUP BY session)`, session).Scan(&matches, &same); err != nil {
			return report, err
		}
		if matches > 1 && same == 0 {
			return report, fmt.Errorf("%w: %q matches %d sessions; give more of the id", ErrAmbiguousSession, session, matches)
		}
		exact = same > 0
	}
	// Each query takes the same three arguments: since (0 for everything), the session filter, and whether it
	// is a whole id.
	since := int64(0)
	if !opts.Since.IsZero() {
		since = opts.Since.UnixMilli()
	}
	args := []any{since, session, exact}
	const narrowed = ` at >= ?1 AND (?2 = '' OR (?3 AND session = ?2) OR (NOT ?3 AND substr(session, 1, length(?2)) = ?2)) `

	rows, err := db.Query(`SELECT server, tool, count(*), COALESCE(sum(outcome NOT IN ('ok', '')), 0), COALESCE(sum(duration_ms != 0), 0), COALESCE(sum(duration_ms), 0)
		FROM tool_calls WHERE`+narrowed+`GROUP BY server, tool ORDER BY count(*) DESC, server, tool`, args...)
	if err != nil {
		return report, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r ToolRow
		if err := rows.Scan(&r.Server, &r.Tool, &r.Calls, &r.Failed, &r.Timed, &r.DurationMs); err != nil {
			return report, err
		}
		report.Rows = append(report.Rows, r)
		report.Total.Calls, report.Total.Failed = report.Total.Calls+r.Calls, report.Total.Failed+r.Failed
		report.Total.Timed, report.Total.DurationMs = report.Total.Timed+r.Timed, report.Total.DurationMs+r.DurationMs
	}
	if err := rows.Err(); err != nil {
		return report, err
	}
	// Asked for, never returned, and the agent that asked has made a model call since: it moved on without it.
	// An ask of an agent's latest call may still be running.
	if err := db.QueryRow(`SELECT count(*) FROM (SELECT a.session, a.at, m.agent, m.at AS asked_at, a.call FROM asks a
			JOIN model_calls m ON m.session = a.session AND m.call = a.model_call) AS a
		WHERE`+narrowed+`AND NOT EXISTS (SELECT 1 FROM tool_rows t WHERE t.session = a.session AND t.k = a.call AND t.secondary = 0)
			AND EXISTS (SELECT 1 FROM model_calls n WHERE n.session = a.session AND n.agent = a.agent AND n.at > a.asked_at)`, args...).Scan(&report.NotReturned); err != nil {
		return report, err
	}
	if err := db.QueryRow(`SELECT count(*) FROM tool_reports WHERE`+narrowed, args...).Scan(&report.Reported); err != nil {
		return report, err
	}
	return report, nil
}
