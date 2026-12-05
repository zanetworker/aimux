package controller

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// FindingNote is the level of a finding that is good to know and asks for nothing now. What can break or cost now
// is FindingWarn.
const FindingNote = "note"

// FindingRow is one line of a finding: what it is about, and what is said of it.
type FindingRow struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Ref is the ID of the problem the row is about when another source owns it (a services row is a
	// service's attention), so the overview shows that problem once.
	Ref string `json:"ref,omitempty"`
}

// UsageFinding is one thing worth a look, with what to do about it. A screen shows findings; it does not work
// them out.
type UsageFinding struct {
	ID    string       `json:"id"`
	Level string       `json:"level"` // FindingWarn or FindingNote
	Title string       `json:"title"` // the finding in one sentence
	Rows  []FindingRow `json:"rows"`
	Fix   string       `json:"fix,omitempty"` // a command, or what to do in words
	// Session is the session the finding points at, when it names one, so a frontend can open it.
	Session string `json:"session,omitempty"`
}

// FindingsReport is what is worth a look on this machine, most pressing first.
type FindingsReport struct {
	Since      time.Time      `json:"since"`
	Findings   []UsageFinding `json:"findings"`
	Incomplete bool           `json:"incomplete"`
	Files      int            `json:"files"` // ledger files read; 0: nothing has written a ledger here yet
}

// SandboxState is one sandbox as its gateway lists it.
type SandboxState struct {
	Name     string `json:"name"`
	Phase    string `json:"phase"`
	ID       string `json:"id,omitempty"`       // OpenShell's id for this sandbox: a sandbox recreated under its name has another
	Gateway  string `json:"gateway,omitempty"`  // the gateway it was listed on
	Endpoint string `json:"endpoint,omitempty"` // that gateway's address, as openshell had it
}

// FindingsInputs is what the findings are worked out from. The ledger is read here; what lives outside it (the
// MCP servers the owner configured, the sandboxes, what the services need) is handed in by the caller, so this
// reads no config file and runs no program.
type FindingsInputs struct {
	LedgerDir  string
	Now        time.Time
	Since      time.Time // the window for what happened; zero: everything
	MCPServers []string
	Sandboxes  []SandboxState
	Attention  []Attention
}

const (
	// A tool is called failing when it was used at least this often and this share of its calls failed.
	failingMinCalls = 5
	failingShare    = 0.2
	// A server is called unused only when the record of tool calls covers at least this long.
	unusedMinRecord = 7 * 24 * time.Hour
	findingTopRows  = 5
)

// serverKey is an MCP server's name as a harness writes it into a tool's name: anything but letters, digits, '-'
// and '_' becomes '_'. A configured name and a recorded one are compared through it.
func serverKey(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '_'
	}, name)
}

func countWord(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func findingTook(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", ms)
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%.1fm", d.Minutes())
	}
	return fmt.Sprintf("%.1fh", d.Hours())
}

func findingTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprintf("%d", n)
}

// UsageFindings works out what is worth a look: services and sandboxes that need something, tools that fail,
// calls that never came back, MCP servers nothing uses, where tool time goes, and what subagents spend. Each
// finding carries what to do about it. It never claims what the record cannot show: a server is unused only
// against the days the ledger covers.
func UsageFindings(in FindingsInputs) (FindingsReport, error) {
	report := FindingsReport{Since: in.Since, Findings: []UsageFinding{}}
	add := func(f UsageFinding) {
		if len(f.Rows) > 0 {
			report.Findings = append(report.Findings, f)
		}
	}

	// What the caller already knows needs something.
	var services, broken []FindingRow
	for _, item := range in.Attention {
		services = append(services, FindingRow{Name: item.Problem, Value: item.Fix, Ref: item.ID})
	}
	add(UsageFinding{ID: "services", Level: FindingWarn, Title: countWord(len(services), "service needs", "services need") + " attention", Rows: services})
	for _, s := range in.Sandboxes {
		if s.Phase == "Error" {
			broken = append(broken, FindingRow{Name: s.Name, Value: "in Error"})
		}
	}
	slices.SortFunc(broken, func(a, b FindingRow) int { return cmp.Compare(a.Name, b.Name) })
	add(UsageFinding{ID: "sandboxes", Level: FindingWarn, Title: countWord(len(broken), "sandbox is", "sandboxes are") + " in Error", Rows: broken,
		Fix: "see why: openshell sandbox get <name>. One you no longer need: openshell sandbox delete <name>"})

	ix, ok, err := openLedgerIndex(in.LedgerDir)
	if err != nil || !ok {
		return report, err
	}
	defer func() { _ = ix.Close() }()
	stats := ix.Stats()
	report.Files, report.Incomplete = stats.Files, stats.Torn > 0 || stats.Skipped > 0 || stats.Missing > 0
	db := ix.DB()
	since := int64(0)
	if !in.Since.IsZero() {
		since = in.Since.UnixMilli()
	}

	// Tools that fail, and the session where each fails most.
	var failing []FindingRow
	var worst, topServer, topTool string
	if err := each(db, `SELECT server, tool, count(*), sum(outcome NOT IN ('ok', '')) FROM tool_calls WHERE at >= ?
		GROUP BY server, tool HAVING count(*) >= ? ORDER BY sum(outcome NOT IN ('ok', '')) DESC, server, tool`, []any{since, failingMinCalls}, func(scan func(...any) error) error {
		var server, tool string
		var calls, failed int
		if err := scan(&server, &tool, &calls, &failed); err != nil {
			return err
		}
		if float64(failed) >= failingShare*float64(calls) && failed > 0 && len(failing) < findingTopRows {
			if len(failing) == 0 {
				topServer, topTool = server, tool
			}
			failing = append(failing, FindingRow{Name: toolLabel(server, tool), Value: fmt.Sprintf("%d of %d failed (%d%%)", failed, calls, failed*100/calls)})
		}
		return nil
	}); err != nil {
		return report, err
	}
	fix := "aimux cost --by tool"
	if len(failing) > 0 {
		// The session to open is one that holds failures of the tool at the top of the list.
		_ = db.QueryRow(`SELECT session FROM tool_calls WHERE at >= ? AND outcome NOT IN ('ok', '') AND session != ''
				AND server = ? AND tool = ? GROUP BY session ORDER BY count(*) DESC, session LIMIT 1`, since, topServer, topTool).Scan(&worst)
	}
	if worst != "" {
		fix = "aimux timeline " + shortSession(worst) + "   (the session where " + failing[0].Name + " failed most)"
	}
	add(UsageFinding{ID: "failing-tools", Level: FindingWarn, Title: countWord(len(failing), "tool fails", "tools fail") + " often", Rows: failing, Fix: fix, Session: worst})

	// Asked for, never came back, and the agent that asked went on.
	var lost []FindingRow
	if err := each(db, `SELECT a.session, count(*) FROM asks a JOIN model_calls m ON m.session = a.session AND m.call = a.model_call
		WHERE a.at >= ? AND NOT EXISTS (SELECT 1 FROM tool_rows t WHERE t.session = a.session AND t.k = a.call AND t.secondary = 0)
			AND EXISTS (SELECT 1 FROM model_calls n WHERE n.session = m.session AND n.agent = m.agent AND n.at > m.at)
		GROUP BY a.session ORDER BY count(*) DESC, a.session LIMIT ?`, []any{since, findingTopRows}, func(scan func(...any) error) error {
		var session string
		var n int
		if err := scan(&session, &n); err != nil {
			return err
		}
		lost = append(lost, FindingRow{Name: shortSession(session), Value: countWord(n, "call", "calls")})
		return nil
	}); err != nil {
		return report, err
	}
	add(UsageFinding{ID: "not-returned", Level: FindingWarn, Title: "tool calls a model asked for never came back", Rows: lost,
		Fix: "aimux timeline <session>   (often an interrupt or a crash)"})

	// Configured MCP servers nothing called, against the days the record covers.
	var first int64
	_ = db.QueryRow(`SELECT COALESCE(min(at), 0) FROM tool_calls`).Scan(&first)
	if record := in.Now.Sub(time.UnixMilli(first)); first > 0 && record >= unusedMinRecord && len(in.MCPServers) > 0 {
		used := map[string]bool{}
		if err := each(db, `SELECT DISTINCT server FROM tool_calls WHERE server != ''`, nil, func(scan func(...any) error) error {
			var server string
			err := scan(&server)
			used[serverKey(server)] = true
			return err
		}); err != nil {
			return report, err
		}
		var unused []FindingRow
		for _, name := range in.MCPServers {
			if !used[serverKey(name)] {
				unused = append(unused, FindingRow{Name: name, Value: "no calls"})
			}
		}
		slices.SortFunc(unused, func(a, b FindingRow) int { return cmp.Compare(a.Name, b.Name) })
		days := int(record.Hours() / 24)
		// A note, not a warning: the ledger sees the sessions that go through the model proxy, and a server may
		// be used by one that does not.
		add(UsageFinding{ID: "unused-servers", Level: FindingNote,
			Title: fmt.Sprintf("%s had no calls in the %d days of sessions the ledger saw", countWord(len(unused), "MCP server", "MCP servers"), days), Rows: unused,
			Fix: "a server costs context in every session. If no session outside the proxy uses it either: claude mcp remove <name>"})
	}

	// Where tool time goes.
	var slow []FindingRow
	if err := each(db, `SELECT server, tool, sum(duration_ms), sum(duration_ms != 0) FROM tool_calls WHERE at >= ? AND duration_ms != 0
		GROUP BY server, tool ORDER BY sum(duration_ms) DESC, server, tool LIMIT ?`, []any{since, findingTopRows}, func(scan func(...any) error) error {
		var server, tool string
		var ms int64
		var timed int
		if err := scan(&server, &tool, &ms, &timed); err != nil {
			return err
		}
		slow = append(slow, FindingRow{Name: toolLabel(server, tool), Value: fmt.Sprintf("%s over %s, %s each", findingTook(ms), countWord(timed, "call", "calls"), findingTook(ms/int64(timed)))})
		return nil
	}); err != nil {
		return report, err
	}
	add(UsageFinding{ID: "slow-tools", Level: FindingNote, Title: "where tool time goes", Rows: slow, Fix: "aimux cost --by tool"})

	// What subagents spend, by what their tools show they did.
	work, err := SubagentWork(in.LedgerDir, MeterOptions{By: MeterBySubagent, Since: in.Since})
	if err != nil {
		return report, err
	}
	rows := slices.Clone(work.Rows)
	slices.SortFunc(rows, func(a, b SubagentWorkRow) int {
		return cmp.Or(cmp.Compare(b.Tokens, a.Tokens), cmp.Compare(a.Type, b.Type), cmp.Compare(a.Did, b.Did))
	})
	var spend []FindingRow
	for _, r := range rows[:min(len(rows), findingTopRows)] {
		spend = append(spend, FindingRow{Name: r.Type + " · " + r.Did, Value: countWord(r.Runs, "run", "runs") + ", " + findingTokens(r.Tokens) + " tokens"})
	}
	add(UsageFinding{ID: "subagent-spend", Level: FindingNote, Title: "what subagents spent, by what they did", Rows: spend,
		Fix: "runs that only read or gather are the candidates for a cheaper model: aimux cost --by subagent"})

	// Warnings before notes, each group in the order above.
	slices.SortStableFunc(report.Findings, func(a, b UsageFinding) int {
		rank := map[string]int{FindingWarn: 0, FindingNote: 1}
		return cmp.Compare(rank[a.Level], rank[b.Level])
	})
	return report, nil
}

func toolLabel(server, tool string) string {
	if tool == "" {
		tool = "(not named)"
	}
	if server != "" {
		return server + ": " + tool
	}
	return tool
}

// shortSession is a session id as a table shows it and a command takes it back.
func shortSession(id string) string {
	if len(id) > 13 && strings.Count(id, "-") >= 4 {
		return id[:13]
	}
	return id
}
