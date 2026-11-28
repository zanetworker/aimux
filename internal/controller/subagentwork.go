package controller

import (
	"cmp"
	"slices"

	"github.com/zanetworker/aimux/internal/ledger"
)

// MeterBySubagent groups subagent runs by their kind and by what their tools show they did.
const MeterBySubagent MeterBy = "subagent"

// What a subagent run did, read from the tools it used. It says what tools a run used, not what it achieved.
const (
	DidChangesFiles = "asked to change files" // an Edit, Write, MultiEdit or NotebookEdit that did not fail
	DidGathers      = "gathers"               // WebSearch, WebFetch or an MCP tool
	DidRunsCommands = "runs commands"         // Bash, and none of the above
	DidReads        = "reads"                 // only tools that read
	DidNotRecorded  = "no tools recorded"     // the ledger has none of its tool calls
)

// SubagentRun is one subagent of one session.
type SubagentRun struct {
	Session     string `json:"session"`
	Agent       string `json:"agent"`
	AgentParent string `json:"agent_parent,omitempty"`
	Type        string `json:"type"` // its kind as the harness named it; "unknown" when nothing did
	ModelCalls  int    `json:"model_calls"`
	ToolCalls   int    `json:"tool_calls"`
	Tokens      int64  `json:"tokens"` // input, cached included, and output
	Did         string `json:"did"`
}

// SubagentWorkRow is the runs of one kind that did one thing.
type SubagentWorkRow struct {
	Type       string `json:"type"`
	Did        string `json:"did"`
	Runs       int    `json:"runs"`
	ModelCalls int    `json:"model_calls"`
	ToolCalls  int    `json:"tool_calls"`
	Tokens     int64  `json:"tokens"`
}

// SubagentReport is the ledger's subagent runs, each labelled, and summed per kind and label.
type SubagentReport struct {
	Rows       []SubagentWorkRow `json:"rows"` // most runs first
	Total      SubagentWorkRow   `json:"total"`
	Runs       []SubagentRun     `json:"runs"` // by session, then agent
	Incomplete bool              `json:"incomplete"`
	Files      int               `json:"files"`
}

var writeTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

// SubagentWork lists the subagent runs with a model call in the window (opts.Since, opts.Session) and labels
// each by the tools it used, through the index beside the ledger. A missing folder is an empty report.
func SubagentWork(dir string, opts MeterOptions) (SubagentReport, error) {
	report := SubagentReport{Rows: []SubagentWorkRow{}, Runs: []SubagentRun{}}
	ix, ok, err := openLedgerIndex(dir)
	if err != nil || !ok {
		return report, err
	}
	defer func() { _ = ix.Close() }()
	stats := ix.Stats()
	report.Files, report.Incomplete = stats.Files, stats.Torn > 0 || stats.Skipped > 0 || stats.Missing > 0
	db := ix.DB()
	session := ""
	if opts.Session != "" {
		if session, err = resolveSession(db, opts.Session); err != nil {
			return report, err
		}
	}
	since := int64(0)
	if !opts.Since.IsZero() {
		since = opts.Since.UnixMilli()
	}
	type key struct{ session, agent string }
	runs := map[key]*SubagentRun{}
	if err := each(db, `SELECT m.session, m.agent, COALESCE(a.parent, ''), COALESCE(a.type, ''), count(*), sum(m.input_tokens + m.output_tokens)
		FROM model_calls m LEFT JOIN agents a ON a.session = m.session AND a.agent = m.agent
		WHERE m.session != '' AND m.agent NOT IN ('', ?1) AND m.at >= ?2 AND (?3 = '' OR m.session = ?3)
		GROUP BY m.session, m.agent ORDER BY m.session, m.agent`, []any{ledger.AgentRoot, since, session}, func(scan func(...any) error) error {
		r := &SubagentRun{Did: DidNotRecorded}
		if err := scan(&r.Session, &r.Agent, &r.AgentParent, &r.Type, &r.ModelCalls, &r.Tokens); err != nil {
			return err
		}
		r.Type = cmp.Or(r.Type, "unknown")
		runs[key{r.Session, r.Agent}] = r
		return nil
	}); err != nil {
		return report, err
	}
	// A run's tool calls are counted whenever they happened: a run is in or out of the window whole.
	rank := map[string]int{DidNotRecorded: 0, DidReads: 1, DidRunsCommands: 2, DidGathers: 3, DidChangesFiles: 4}
	if err := each(db, `SELECT session, agent, tool, server, outcome, count(*) FROM tool_calls
		WHERE session != '' AND agent NOT IN ('', ?1) AND (?2 = '' OR session = ?2) GROUP BY session, agent, tool, server, outcome`,
		[]any{ledger.AgentRoot, session}, func(scan func(...any) error) error {
			var k key
			var tool, server, outcome string
			var n int
			if err := scan(&k.session, &k.agent, &tool, &server, &outcome, &n); err != nil {
				return err
			}
			r := runs[k]
			if r == nil {
				return nil
			}
			r.ToolCalls += n
			did := DidReads
			switch {
			case writeTools[tool] && server == "" && (outcome == ledger.OutcomeOK || outcome == ""):
				did = DidChangesFiles
			case server != "" || tool == "WebSearch" || tool == "WebFetch":
				did = DidGathers
			case tool == "Bash" && server == "":
				did = DidRunsCommands
			}
			if rank[did] > rank[r.Did] {
				r.Did = did
			}
			return nil
		}); err != nil {
		return report, err
	}
	rows := map[[2]string]*SubagentWorkRow{}
	for _, r := range runs {
		report.Runs = append(report.Runs, *r)
		row := rows[[2]string{r.Type, r.Did}]
		if row == nil {
			row = &SubagentWorkRow{Type: r.Type, Did: r.Did}
			rows[[2]string{r.Type, r.Did}] = row
		}
		for _, sum := range []*SubagentWorkRow{row, &report.Total} {
			sum.Runs, sum.ModelCalls, sum.ToolCalls, sum.Tokens = sum.Runs+1, sum.ModelCalls+r.ModelCalls, sum.ToolCalls+r.ToolCalls, sum.Tokens+r.Tokens
		}
	}
	slices.SortFunc(report.Runs, func(a, b SubagentRun) int {
		return cmp.Or(cmp.Compare(a.Session, b.Session), cmp.Compare(a.Agent, b.Agent))
	})
	for _, row := range rows {
		report.Rows = append(report.Rows, *row)
	}
	slices.SortFunc(report.Rows, func(a, b SubagentWorkRow) int {
		return cmp.Or(cmp.Compare(b.Runs, a.Runs), cmp.Compare(a.Type, b.Type), cmp.Compare(a.Did, b.Did))
	})
	return report, nil
}
