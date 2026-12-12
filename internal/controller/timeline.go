package controller

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/ledger/index"
)

// The versions of the structures below. They are what a judgment is attached to (a session, an agent of it, a
// call, each by its full id), so a reader that stored one can tell when the shape has changed.
const (
	TimelineVersion = "aimux.timeline/1"
	ProfileVersion  = "aimux.profile/1"
)

// The two kinds of timeline entry.
const (
	TimelineModel = "model_call"
	TimelineTool  = "tool_call"
)

// AgentBackground is where a session's calls go that belong to no agent: the harness's own side work.
const AgentBackground = "background"

// ErrNoSession is a session the ledger holds no line of.
var ErrNoSession = errors.New("no such session in the ledger")

// TimelineSession is what the ledger knows of a session itself.
type TimelineSession struct {
	ID             string    `json:"id"`
	Harness        string    `json:"harness,omitempty"`
	HarnessVersion string    `json:"harness_version,omitempty"`
	Place          string    `json:"place,omitempty"` // host or sandbox, when something said
	Sandbox        string    `json:"sandbox,omitempty"`
	StartedBy      string    `json:"started_by,omitempty"`
	Profile        string    `json:"profile,omitempty"` // the profile aimux started it from, when it did
	ProfileDigest  string    `json:"profile_digest,omitempty"`
	Launcher       string    `json:"launcher,omitempty"` // what of aimux started it, when aimux did: "spawn"
	FirstAt        time.Time `json:"first_at"`
	LastAt         time.Time `json:"last_at"`
}

// TimelineAgent is a subagent of the session: who started it, and its kind when the harness reported one.
type TimelineAgent struct {
	ID     string `json:"id"`
	Parent string `json:"parent,omitempty"`
	Type   string `json:"type,omitempty"`
}

// TimelineEntry is one model call or one tool call.
type TimelineEntry struct {
	At    time.Time `json:"at"`
	Turn  string    `json:"turn,omitempty"`
	Kind  string    `json:"kind"`
	Agent string    `json:"agent"` // root, a subagent's id, or background
	Call  string    `json:"call"`
	// What is the model that answered (the one asked for when the answer named none), or the tool.
	What    string `json:"what"`
	Server  string `json:"server,omitempty"`   // a tool call: its MCP server
	AskedBy string `json:"asked_by,omitempty"` // a tool call: the model call whose answer asked for it
	// DurationKnown is false when nothing said how long it took: DurationMs is then not a measurement.
	DurationMs    int64  `json:"duration_ms"`
	DurationKnown bool   `json:"duration_known"`
	Outcome       string `json:"outcome,omitempty"`
	// EndedAt is when the harness reported a tool call finished; zero when it reported nothing. At is when the
	// model proxy saw the result come back, which for calls run together is when the slowest finished.
	EndedAt time.Time `json:"ended_at,omitzero"`
	// ErrorType is the class of a failed tool call, as the harness names it (ShellError); never its text.
	ErrorType string `json:"error_type,omitempty"`
	Learned   string `json:"learned,omitempty"` // seen, reported or verified
	// A model call.
	Engine   string `json:"engine,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Reasoned *bool  `json:"reasoned,omitempty"` // absent: the answer does not show it
	// UsageUnknown: the answer carried no token figures, so the three below are not a measurement.
	UsageUnknown bool  `json:"usage_unknown,omitempty"`
	InputTokens  int64 `json:"input_tokens,omitempty"`
	CachedTokens int64 `json:"cached_input_tokens,omitempty"`
	OutputTokens int64 `json:"output_tokens,omitempty"`
	// Why a failed model call failed: the HTTP status the session was given, the kind of limit met.
	Status int    `json:"http_status,omitempty"`
	Limit  string `json:"limit,omitempty"`
	// Asked is the model the client named, when another one answered or none did.
	Asked     string `json:"asked,omitempty"`
	RequestID string `json:"request_id,omitempty"` // the engine's id for the request
	TTFBMs    int64  `json:"ttfb_ms,omitempty"`    // time to the first byte of the answer
	// RequestBytes is the size of the request a model call sent, Images how many images it carried; UploadMs how
	// long it took to go out, nil when the model proxy did not time it (an engine that sends its own requests).
	RequestBytes int64  `json:"request_bytes,omitempty"`
	SentBytes    int64  `json:"sent_bytes,omitempty"` // what went over the wire, when it went compressed
	Images       int    `json:"images,omitempty"`
	UploadMs     *int64 `json:"upload_ms,omitempty"`
}

// TimelineReport is everything that happened in one session, in order: each model call, and under it the tool
// calls its answer asked for.
type TimelineReport struct {
	Version string          `json:"version"`
	Session TimelineSession `json:"session"`
	Agents  []TimelineAgent `json:"agents"`
	Entries []TimelineEntry `json:"entries"`
	// NotSeen names what the model proxy has no record of for this session ("model calls", "tool calls"): it
	// talked to its provider directly, or ran before the proxy recorded them.
	NotSeen []string `json:"not_seen"`
	// NotReturned is the tool calls an answer asked for that have no record of their own, though the agent that
	// asked went on to another model call.
	NotReturned []string `json:"not_returned"`
	// Reported is how many tool calls a harness reported that nothing recorded. They are in no entry.
	Reported int `json:"reported"`
	// Incomplete: the ledger had lines that could not be read or are missing from a writer's numbering, so this
	// may be short.
	Incomplete bool `json:"incomplete"`
}

// openLedgerIndex opens and refreshes the index of dir. ok is false when there is no ledger folder: nothing has
// been recorded, and none is made by asking.
func openLedgerIndex(dir string) (ix *index.Index, ok bool, err error) {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if ix, err = index.Open(dir); err != nil {
		return nil, false, err
	}
	if err := ix.Refresh(); err != nil {
		_ = ix.Close()
		return nil, false, err
	}
	return ix, true, nil
}

// resolveSession is the one session a full id or the start of one names.
func resolveSession(db *sql.DB, given string) (string, error) {
	if given == "" {
		return "", fmt.Errorf("%w: give a session id, or the start of one", ErrNoSession)
	}
	rows, err := db.Query(`SELECT id FROM sessions WHERE substr(id, 1, length(?1)) = ?1 ORDER BY id LIMIT 6`, given)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	switch {
	case len(ids) == 0:
		return "", fmt.Errorf("%w: %q", ErrNoSession, given)
	case len(ids) == 1 || ids[0] == given:
		return ids[0], rows.Err()
	}
	shown := ids
	more := ""
	if len(shown) > 5 {
		shown, more = shown[:5], " and more"
	}
	return "", fmt.Errorf("%w: %q matches %s%s; give more of the id", ErrAmbiguousSession, given, strings.Join(shown, ", "), more)
}

// rowAgent is the agent a call belongs to. A line from before agents were named says it by its role alone.
func rowAgent(agent, role string, side bool) string {
	switch {
	case agent != "":
		return agent
	case role == "main" || (role == "" && !side):
		return ledger.AgentRoot
	}
	return AgentBackground
}

// sessionData is one session as the index holds it, read once for the timeline and the profile.
type sessionData struct {
	session TimelineSession
	agents  []TimelineAgent
	models  []TimelineEntry
	tools   []TimelineEntry
	asked   [][2]string // every call id an answer asked for, with the model call that asked
	reports int
	partial bool // the index skipped lines, or a writer's numbering has holes
}

func readSession(dir, given string) (sessionData, error) {
	var d sessionData
	ix, ok, err := openLedgerIndex(dir)
	if err != nil {
		return d, err
	}
	if !ok {
		return d, fmt.Errorf("%w: %q (no ledger has been written here yet)", ErrNoSession, given)
	}
	defer func() { _ = ix.Close() }()
	stats := ix.Stats()
	d.partial = stats.Torn > 0 || stats.Skipped > 0 || stats.Missing > 0
	db := ix.DB()
	id, err := resolveSession(db, given)
	if err != nil {
		return d, err
	}
	d.session.ID = id
	var first, last int64
	if err := db.QueryRow(`SELECT harness, harness_version, place, sandbox, started_by, profile, profile_digest, launcher, first_at, last_at FROM sessions WHERE id = ?`, id).
		Scan(&d.session.Harness, &d.session.HarnessVersion, &d.session.Place, &d.session.Sandbox, &d.session.StartedBy, &d.session.Profile, &d.session.ProfileDigest, &d.session.Launcher, &first, &last); err != nil {
		return d, err
	}
	d.session.FirstAt, d.session.LastAt = time.UnixMilli(first).UTC(), time.UnixMilli(last).UTC()

	d.agents = []TimelineAgent{}
	if err := each(db, `SELECT agent, parent, type FROM agents WHERE session = ? ORDER BY agent`, []any{id}, func(scan func(...any) error) error {
		var a TimelineAgent
		err := scan(&a.ID, &a.Parent, &a.Type)
		d.agents = append(d.agents, a)
		return err
	}); err != nil {
		return d, err
	}
	if err := each(db, `SELECT call, agent, role, side, at, turn, engine, request_model, response_model, effort, reasoned, input_tokens,
			cached_tokens, output_tokens, usage_unknown, duration_ms, outcome, learned, status, limit_kind, request, ttfb_ms, request_bytes, sent_bytes, images,
			upload_ms FROM model_calls
			WHERE session = ? ORDER BY at, writer, seq`, []any{id},
		func(scan func(...any) error) error {
			e := TimelineEntry{Kind: TimelineModel}
			var agent, role, asked, served string
			var side bool
			var at, input int64
			var reasoned sql.NullBool
			var upload sql.NullInt64
			if err := scan(&e.Call, &agent, &role, &side, &at, &e.Turn, &e.Engine, &asked, &served, &e.Effort, &reasoned, &input,
				&e.CachedTokens, &e.OutputTokens, &e.UsageUnknown, &e.DurationMs, &e.Outcome, &e.Learned, &e.Status, &e.Limit, &e.RequestID,
				&e.TTFBMs, &e.RequestBytes, &e.SentBytes, &e.Images, &upload); err != nil {
				return err
			}
			// Another model answered than the one asked for; a name with its engine in front (vertex:claude-opus-5-5)
			// answered by that model is the same model.
			if bare := strings.TrimPrefix(asked, e.Engine+":"); served != "" && asked != served && (e.Engine == "" || bare != served) {
				e.Asked = asked
			}
			e.TTFBMs = max(e.TTFBMs, 0) // -1 says no byte was sent: not a time
			e.At, e.Agent, e.What = time.UnixMilli(at).UTC(), rowAgent(agent, role, side), cmp.Or(served, asked)
			e.InputTokens, e.DurationKnown = max(input-e.CachedTokens, 0), e.DurationMs > 0
			if reasoned.Valid {
				e.Reasoned = &reasoned.Bool
			}
			if upload.Valid {
				e.UploadMs = &upload.Int64
			}
			d.models = append(d.models, e)
			return nil
		}); err != nil {
		return d, err
	}
	if err := each(db, `SELECT call, agent, at, turn, tool, server, outcome, error_type, duration_ms, learned, asked_by, reported_at FROM tool_calls WHERE session = ? ORDER BY at, k`, []any{id},
		func(scan func(...any) error) error {
			e := TimelineEntry{Kind: TimelineTool}
			var at, reported int64
			if err := scan(&e.Call, &e.Agent, &at, &e.Turn, &e.What, &e.Server, &e.Outcome, &e.ErrorType, &e.DurationMs, &e.Learned, &e.AskedBy, &reported); err != nil {
				return err
			}
			if reported > 0 {
				e.EndedAt = time.UnixMilli(reported).UTC()
			}
			e.At, e.DurationKnown = time.UnixMilli(at).UTC(), e.DurationMs > 0
			d.tools = append(d.tools, e)
			return nil
		}); err != nil {
		return d, err
	}
	if err := each(db, `SELECT call, model_call FROM asks WHERE session = ? ORDER BY at, call`, []any{id}, func(scan func(...any) error) error {
		var call, by string
		err := scan(&call, &by)
		d.asked = append(d.asked, [2]string{call, by})
		return err
	}); err != nil {
		return d, err
	}
	return d, db.QueryRow(`SELECT count(*) FROM tool_reports WHERE session = ?`, id).Scan(&d.reports)
}

// each runs a query and hands every row's Scan to fn.
func each(db *sql.DB, query string, args []any, fn func(scan func(...any) error) error) error {
	rows, err := db.Query(query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := fn(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Timeline is what happened in one session, read through the index beside the ledger. session is its id or the
// start of it. Each model call is followed by the tool calls its answer asked for, whenever they came back; a
// tool call no answer is known to have asked for stands at its own time.
func Timeline(dir, session string) (TimelineReport, error) {
	report := TimelineReport{Version: TimelineVersion, Agents: []TimelineAgent{}, Entries: []TimelineEntry{}, NotSeen: []string{}, NotReturned: []string{}}
	d, err := readSession(dir, session)
	if err != nil {
		return report, err
	}
	report.Session, report.Agents, report.Reported, report.Incomplete = d.session, d.agents, d.reports, d.partial

	under := map[string][]TimelineEntry{}
	returned := map[string]bool{}
	calls := map[string]bool{}
	for _, m := range d.models {
		calls[m.Call] = true
	}
	var blocks [][]TimelineEntry
	for _, t := range d.tools {
		returned[t.Call] = true
		if t.AskedBy != "" && calls[t.AskedBy] {
			under[t.AskedBy] = append(under[t.AskedBy], t)
		} else {
			blocks = append(blocks, []TimelineEntry{t})
		}
	}
	for _, m := range d.models {
		blocks = append(blocks, append([]TimelineEntry{m}, under[m.Call]...))
	}
	slices.SortStableFunc(blocks, func(a, b []TimelineEntry) int { return a[0].At.Compare(b[0].At) })
	for _, block := range blocks {
		report.Entries = append(report.Entries, block...)
	}
	// Asked for, no record of its own, and the agent that asked has made a model call since: it moved on without
	// it. An ask of an agent's latest call may still be running.
	asker := map[string]TimelineEntry{}
	latest := map[string]time.Time{}
	for _, m := range d.models {
		asker[m.Call] = m
		if m.At.After(latest[m.Agent]) {
			latest[m.Agent] = m.At
		}
	}
	for _, ask := range d.asked {
		by, known := asker[ask[1]]
		if !returned[ask[0]] && known && latest[by.Agent].After(by.At) {
			report.NotReturned = append(report.NotReturned, ask[0])
		}
	}
	if len(d.models) == 0 {
		report.NotSeen = append(report.NotSeen, "model calls")
	}
	if len(d.tools) == 0 && (len(d.models) == 0 || d.reports > 0) {
		report.NotSeen = append(report.NotSeen, "tool calls")
	}
	return report, nil
}

// NameCount is a name and how many times it occurred.
type NameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// ProfileSums is the figures of an agent, or of an agent with everything under it.
type ProfileSums struct {
	ModelCalls  int `json:"model_calls"`
	ModelFailed int `json:"model_failed"`
	// Whether the answers reasoned: said yes, said no, and not shown by the engine, each apart.
	Reasoned        int   `json:"reasoned"`
	NotReasoned     int   `json:"not_reasoned"`
	ReasonedUnknown int   `json:"reasoned_unknown"`
	InputTokens     int64 `json:"input_tokens"` // uncached
	CachedTokens    int64 `json:"cached_input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	ToolCalls       int   `json:"tool_calls"`
	ToolFailed      int   `json:"tool_failed"`
	ToolTimed       int   `json:"tool_timed"` // tool calls with a known duration
	ToolMs          int64 `json:"tool_ms"`    // the time those took
}

func (s ProfileSums) plus(o ProfileSums) ProfileSums {
	s.ModelCalls, s.ModelFailed = s.ModelCalls+o.ModelCalls, s.ModelFailed+o.ModelFailed
	s.Reasoned, s.NotReasoned, s.ReasonedUnknown = s.Reasoned+o.Reasoned, s.NotReasoned+o.NotReasoned, s.ReasonedUnknown+o.ReasonedUnknown
	s.InputTokens, s.CachedTokens, s.OutputTokens = s.InputTokens+o.InputTokens, s.CachedTokens+o.CachedTokens, s.OutputTokens+o.OutputTokens
	s.ToolCalls, s.ToolFailed, s.ToolTimed, s.ToolMs = s.ToolCalls+o.ToolCalls, s.ToolFailed+o.ToolFailed, s.ToolTimed+o.ToolTimed, s.ToolMs+o.ToolMs
	return s
}

// ProfileAgent is one agent of a session's tree: what it did itself (Own), and with the agents it started (Total).
type ProfileAgent struct {
	ID     string `json:"id"` // root, a subagent's id, or background
	Parent string `json:"parent,omitempty"`
	// ParentAssumed: nothing said who started this subagent, and it is placed under root because the main
	// conversation is what starts one. Claude Code names a parent only when it is another subagent.
	ParentAssumed bool            `json:"parent_assumed,omitempty"`
	Type          string          `json:"type,omitempty"`
	Own           ProfileSums     `json:"own"`
	Total         ProfileSums     `json:"total"`
	Models        []NameCount     `json:"models"`  // the models that answered it, most calls first
	Efforts       []NameCount     `json:"efforts"` // the efforts its calls ran at
	Tools         []ToolRow       `json:"tools"`   // its tool calls per tool, most calls first
	Servers       []NameCount     `json:"servers"` // its MCP calls per server
	Agents        []*ProfileAgent `json:"agents"`  // the agents it started
}

// Profile is a session as a tree of agents with their figures: the session is the parent, root its main
// conversation, each subagent under the agent that started it. A subagent whose parent nothing said is placed
// under root and marked ParentAssumed; with no root in the session it stands at the top.
type Profile struct {
	Version string          `json:"version"`
	Session TimelineSession `json:"session"`
	Total   ProfileSums     `json:"total"` // the sum of Agents' totals
	Agents  []*ProfileAgent `json:"agents"`
	// NotSeen, NotReturned and Reported are the timeline's, as counts.
	NotSeen     []string `json:"not_seen"`
	NotReturned int      `json:"not_returned"`
	Reported    int      `json:"reported"`
	Incomplete  bool     `json:"incomplete"`
	// NoUsage is how many of the model calls carried no token figures: the token sums are short by those.
	NoUsage int `json:"no_usage"`
}

// SessionProfile sums one session per agent, read through the index beside the ledger.
func SessionProfile(dir, session string) (Profile, error) {
	tl, err := Timeline(dir, session)
	if err != nil {
		return Profile{Version: ProfileVersion, Agents: []*ProfileAgent{}, NotSeen: []string{}}, err
	}
	return profileOf(tl), nil
}

// profileOf sums a session's timeline per agent.
func profileOf(tl TimelineReport) Profile {
	profile := Profile{Version: ProfileVersion, Agents: []*ProfileAgent{}, NotSeen: []string{}}
	profile.Session, profile.NotSeen, profile.NotReturned, profile.Reported = tl.Session, tl.NotSeen, len(tl.NotReturned), tl.Reported
	profile.Incomplete = tl.Incomplete

	agents := map[string]*ProfileAgent{}
	first := map[string]time.Time{}
	agent := func(id string) *ProfileAgent {
		if agents[id] == nil {
			agents[id] = &ProfileAgent{ID: id, Models: []NameCount{}, Efforts: []NameCount{}, Tools: []ToolRow{}, Servers: []NameCount{}, Agents: []*ProfileAgent{}}
		}
		return agents[id]
	}
	for _, a := range tl.Agents {
		known := agent(a.ID)
		known.Parent, known.Type = a.Parent, a.Type
	}
	counts := map[string]map[string]map[string]int{"models": {}, "efforts": {}, "servers": {}}
	note := func(set, id, name string) {
		if name == "" {
			return
		}
		if counts[set][id] == nil {
			counts[set][id] = map[string]int{}
		}
		counts[set][id][name]++
	}
	tools := map[string]map[[2]string]*ToolRow{}
	for _, e := range tl.Entries {
		id := cmp.Or(e.Agent, AgentBackground)
		a := agent(id)
		if at, seen := first[id]; !seen || e.At.Before(at) {
			first[id] = e.At
		}
		if e.Kind == TimelineModel {
			if e.UsageUnknown {
				profile.NoUsage++
			}
			a.Own.ModelCalls++
			if e.Outcome != ledger.OutcomeOK {
				a.Own.ModelFailed++
			}
			switch {
			case e.Reasoned == nil:
				a.Own.ReasonedUnknown++
			case *e.Reasoned:
				a.Own.Reasoned++
			default:
				a.Own.NotReasoned++
			}
			a.Own.InputTokens, a.Own.CachedTokens, a.Own.OutputTokens = a.Own.InputTokens+e.InputTokens, a.Own.CachedTokens+e.CachedTokens, a.Own.OutputTokens+e.OutputTokens
			note("models", id, e.What)
			note("efforts", id, e.Effort)
			continue
		}
		failed := e.Outcome != ledger.OutcomeOK && e.Outcome != ""
		a.Own.ToolCalls++
		if tools[id] == nil {
			tools[id] = map[[2]string]*ToolRow{}
		}
		row := tools[id][[2]string{e.Server, e.What}]
		if row == nil {
			row = &ToolRow{Server: e.Server, Tool: e.What}
			tools[id][[2]string{e.Server, e.What}] = row
		}
		row.Calls++
		if failed {
			a.Own.ToolFailed++
			row.Failed++
		}
		if e.DurationKnown {
			a.Own.ToolTimed, a.Own.ToolMs = a.Own.ToolTimed+1, a.Own.ToolMs+e.DurationMs
			row.Timed, row.DurationMs = row.Timed+1, row.DurationMs+e.DurationMs
		}
		note("servers", id, e.Server)
	}
	named := func(set map[string]int) []NameCount {
		out := make([]NameCount, 0, len(set))
		for name, n := range set {
			out = append(out, NameCount{name, n})
		}
		slices.SortFunc(out, func(a, b NameCount) int { return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name)) })
		return out
	}
	for id, a := range agents {
		a.Models, a.Efforts, a.Servers = named(counts["models"][id]), named(counts["efforts"][id]), named(counts["servers"][id])
		for _, row := range tools[id] {
			a.Tools = append(a.Tools, *row)
		}
		slices.SortFunc(a.Tools, func(x, y ToolRow) int {
			return cmp.Or(cmp.Compare(y.Calls, x.Calls), cmp.Compare(x.Server, y.Server), cmp.Compare(x.Tool, y.Tool))
		})
	}

	// The tree. An agent goes under its parent when the parent is known and the chain above it ends: a line that
	// named an agent its own ancestor must not make a loop.
	ends := func(id string) bool {
		for steps := 0; steps < 64; steps++ {
			a := agents[id]
			if a == nil || a.Parent == "" || agents[a.Parent] == nil {
				return true
			}
			id = a.Parent
		}
		return false
	}
	ids := make([]string, 0, len(agents))
	for id := range agents {
		ids = append(ids, id)
	}
	// Root first, the harness's own side work last, the rest by when each first acted.
	rank := func(id string) int {
		switch id {
		case ledger.AgentRoot:
			return 0
		case AgentBackground:
			return 2
		}
		return 1
	}
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), first[a].Compare(first[b]), cmp.Compare(a, b))
	})
	for _, id := range ids {
		a := agents[id]
		parent := agents[a.Parent]
		if a.Parent == "" && id != ledger.AgentRoot && id != AgentBackground && agents[ledger.AgentRoot] != nil {
			parent, a.ParentAssumed = agents[ledger.AgentRoot], true
		}
		if parent != nil && parent != a && ends(id) {
			parent.Agents = append(parent.Agents, a)
		} else {
			profile.Agents = append(profile.Agents, a)
		}
	}
	var total func(a *ProfileAgent) ProfileSums
	total = func(a *ProfileAgent) ProfileSums {
		a.Total = a.Own
		for _, child := range a.Agents {
			a.Total = a.Total.plus(total(child))
		}
		return a.Total
	}
	for _, a := range profile.Agents {
		profile.Total = profile.Total.plus(total(a))
	}
	return profile
}

// TimelineUnavailable says why a row's Timeline cannot be opened, or "" when it can. sandbox is the row's
// OpenShell sandbox, "" for a session on this machine.
func TimelineUnavailable(sessionID, sandbox string) string {
	switch {
	case UUIDValid(sessionID):
		return ""
	case sandbox != "":
		return "This session runs in sandbox " + sandbox + ", whose model calls do not go through the model proxy yet, so the ledger has no record of it"
	default:
		return "This row has no session id yet, so there is nothing to look up in the ledger"
	}
}

// TimelineNoRecord says why the ledger has no record of a session: its calls did not go through the model
// proxy, and for a sandbox (sandbox != "") that is because sandboxes do not use it yet.
func TimelineNoRecord(sandbox string) string {
	if sandbox != "" {
		return "The ledger has no record of this session: it runs in sandbox " + sandbox + ", whose model calls do not go through the model proxy yet."
	}
	return "The ledger has no record of this session: its calls did not go through the model proxy."
}
