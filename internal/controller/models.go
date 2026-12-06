package controller

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// The models a session can name, in one list. Nothing here is a new source: each fact is read from where it
// already lives (Codex's list of its models, the proxy's engines, the settings' named models and roles, the price
// table, the ledger) and shown with where it came from, so a gap is seen and not found out by a session.

// Where a model's context window is known from.
const (
	WindowFromCodex   = "Codex's list"
	WindowFromSession = "a session" // what a session's status line reported; the only way a Claude model's is known
	// WindowFromSameClaudeModel: a model on an engine that serves Claude models elsewhere (Vertex) takes the window
	// a session reported for the same Claude model.
	WindowFromSameClaudeModel = "the same Claude model, from a session"
)

// CodexModelInfo is a model from Codex's own list, with the tokens of conversation it takes.
type CodexModelInfo struct {
	Name   string // without the codex: prefix
	Window int
}

// ModelUse is how much a model answered, from the ledger.
type ModelUse struct {
	Model  string    `json:"model"`
	Engine string    `json:"engine"`
	Calls  int       `json:"calls"`
	LastAt time.Time `json:"last_at"`
}

// ModelSources is what the list is put together from. The caller reads each; Models only joins them.
type ModelSources struct {
	Codex        []CodexModelInfo
	CodexListed  bool              // Codex's list was read
	DefaultCodex string            // the model a plain Codex session and the /model entry use
	Named        map[string]string // the settings' models: a name of the owner's to a model
	Roles        map[string]string // the settings' roles: a kind of work to one of those names
	// SettingsProblem says why the settings' names and roles are not here, when they could not be read.
	SettingsProblem string
	EnginesOn       []string // the engines the proxy answers with; nil when it did not say
	Priced          func(model string) bool
	Used            []ModelUse
	// ClaudeEngines are the engines that serve Claude models under their own names (a Vertex engine): a model on
	// one is named <engine>:<Claude model>.
	ClaudeEngines []string
	// Seen is the window last reported for a model by a session's status line. Only a model no other source
	// gives a window for takes it: Codex's models keep Codex's.
	Seen map[string]ModelWindow
	// Sessions are the sessions seen lately and how full each is; passed through.
	Sessions []WindowRow
	// WindowsProblem says why Seen and Sessions are not here, when the file of them could not be read.
	WindowsProblem string
}

// ModelRow is one model.
type ModelRow struct {
	Name   string `json:"name"` // as a session names it: codex:gpt-6.2-sol, claude-opus-5-5, <upstream>:<model>
	Engine string `json:"engine"`
	// EngineOn: the proxy answers with this model's engine. Meaningful only when EngineKnown.
	EngineOn    bool      `json:"engine_on"`
	EngineKnown bool      `json:"engine_known"`
	Window      int       `json:"window,omitempty"` // tokens of conversation; 0 when aimux does not know
	WindowFrom  string    `json:"window_from,omitempty"`
	Priced      bool      `json:"priced"`
	Default     bool      `json:"default,omitempty"`
	Names       []string  `json:"names,omitempty"` // the owner's names for it in the settings
	Roles       []string  `json:"roles,omitempty"` // the kinds of work that use it
	Calls       int       `json:"calls"`           // answered, in the stretch the usage covers
	LastAt      time.Time `json:"last_at,omitzero"`
	Notes       []string  `json:"notes,omitempty"`
}

// ModelsReport is the list, with what is wrong with the whole of it said first.
type ModelsReport struct {
	Rows []ModelRow `json:"rows"`
	// Sessions seen lately by how full their window is, the fullest first.
	Sessions []WindowRow `json:"sessions"`
	Problems []string    `json:"problems,omitempty"`
}

// engineOfModel is the engine in front of a model's first colon, or anthropic for a name with none.
func engineOfModel(name string) string {
	if prefix, _, ok := strings.Cut(name, ":"); ok && prefix != "" && !strings.ContainsAny(prefix, "/ ") {
		return prefix
	}
	return "anthropic"
}

// sameClaudeRelease is the window seen for the Claude model named bare: the same name, or for a dated name
// (claude-opus-5-5@20261001) the same base and date in either spelling. A dated name never takes an undated
// report, or another date's.
func sameClaudeRelease(seen map[string]ModelWindow, bare string) ModelWindow {
	if w, ok := seen[bare]; ok {
		return w
	}
	base, version := modelVersion(bare)
	if version == "" {
		return ModelWindow{}
	}
	for name, w := range seen {
		if b, v := modelVersion(name); b == base && v == version {
			return w
		}
	}
	return ModelWindow{}
}

// Models joins the sources into one row per model: every model Codex lists, every model the settings name, the
// default, and every model that answered a call.
func Models(src ModelSources) ModelsReport {
	report := ModelsReport{Rows: []ModelRow{}, Sessions: src.Sessions}
	if report.Sessions == nil {
		report.Sessions = []WindowRow{}
	}
	rows := map[string]*ModelRow{}
	row := func(name string) *ModelRow {
		if rows[name] == nil {
			rows[name] = &ModelRow{Name: name, Engine: engineOfModel(name)}
		}
		return rows[name]
	}
	listed := map[string]bool{}
	for _, m := range src.Codex {
		r := row("codex:" + m.Name)
		r.Window, r.WindowFrom = m.Window, WindowFromCodex
		listed["codex:"+m.Name] = true
	}
	if src.DefaultCodex != "" {
		row("codex:" + src.DefaultCodex).Default = true
	}
	names := make([]string, 0, len(src.Named))
	for name := range src.Named {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if model := src.Named[name]; model != "" {
			r := row(model)
			r.Names = append(r.Names, name)
		}
	}
	roles := make([]string, 0, len(src.Roles))
	for role := range src.Roles {
		roles = append(roles, role)
	}
	slices.Sort(roles)
	for _, role := range roles {
		if model := src.Named[src.Roles[role]]; model != "" {
			r := row(model)
			r.Roles = append(r.Roles, role)
		}
	}
	for name, w := range src.Seen {
		if w.Window > 0 && engineOfModel(name) == "anthropic" {
			r := row(name)
			r.Window, r.WindowFrom = w.Window, WindowFromSession
		}
	}
	for _, u := range src.Used {
		if u.Model == "" {
			continue
		}
		// The ledger keeps the model as the engine that answered named it; a session names it with that engine in
		// front, unless the engine is Anthropic.
		name := u.Model
		if u.Engine != "" && u.Engine != "anthropic" && !strings.HasPrefix(name, u.Engine+":") {
			name = u.Engine + ":" + name
		}
		r := row(name)
		r.Calls += u.Calls
		if u.LastAt.After(r.LastAt) {
			r.LastAt = u.LastAt
		}
	}
	// A model on an engine that serves Claude models is the same model a Claude session runs. A window a session
	// reported for the route itself counts first; otherwise it inherits the one reported for that Claude model,
	// of the same release when the name carries a date. Done once every row is in, so a model only the ledger
	// knows inherits too. If the engine holds less, the session is told its prompt is too long, which Claude Code
	// answers by compacting, so a wrong guess costs a compaction, not the session.
	for _, r := range rows {
		engine, bare, ok := strings.Cut(r.Name, ":")
		if !ok || r.Window > 0 || !slices.Contains(src.ClaudeEngines, engine) {
			continue
		}
		if !strings.HasPrefix(bare, "claude-") || strings.ContainsAny(bare, ":/ ") {
			continue // not a Claude model id: the engine refuses it before it reaches Google
		}
		if w := src.Seen[r.Name]; w.Window > 0 {
			r.Window, r.WindowFrom = w.Window, WindowFromSession
			continue
		}
		if w := sameClaudeRelease(src.Seen, bare); w.Window > 0 {
			r.Window, r.WindowFrom = w.Window, WindowFromSameClaudeModel
		}
	}
	for _, r := range rows {
		if src.EnginesOn != nil {
			r.EngineKnown, r.EngineOn = true, slices.Contains(src.EnginesOn, r.Engine)
		}
		if src.Priced != nil {
			r.Priced = src.Priced(r.Name)
		}
		if r.Engine == "codex" && src.CodexListed && !listed[r.Name] {
			r.Notes = append(r.Notes, "not in Codex's list of its models, so its window is not known")
		}
		if r.EngineKnown && !r.EngineOn {
			r.Notes = append(r.Notes, "the "+r.Engine+" engine is not on in the running proxy")
		}
		if !r.Priced {
			r.Notes = append(r.Notes, "no price in aimux's table: its calls are counted, not costed")
		}
		report.Rows = append(report.Rows, *r)
	}
	slices.SortFunc(report.Rows, func(a, b ModelRow) int {
		return cmp.Or(cmp.Compare(a.Engine, b.Engine), cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Name, b.Name))
	})
	switch {
	case !src.CodexListed && (src.DefaultCodex != "" || len(src.Named) > 0 || len(src.Used) > 0):
		report.Problems = append(report.Problems, "Codex's list of its models could not be read, so no Codex window is known; Codex writes it when it runs")
	case src.CodexListed && src.DefaultCodex != "" && !listed["codex:"+src.DefaultCodex]:
		report.Problems = append(report.Problems, "the default Codex model, "+src.DefaultCodex+", is not in Codex's list of its models: a plain Codex session asks for a model Codex may no longer serve")
	}
	if src.SettingsProblem != "" {
		report.Problems = append(report.Problems, src.SettingsProblem)
	}
	if src.WindowsProblem != "" {
		report.Problems = append(report.Problems, src.WindowsProblem)
	}
	return report
}

// ModelsUsed is what answered since a time, per model, from the ledger's index: most calls first. A call that
// failed did not answer. A missing
// ledger is nothing used.
func ModelsUsed(dir string, since time.Time) ([]ModelUse, error) {
	ix, ok, err := openLedgerIndex(dir)
	if err != nil || !ok {
		return nil, err
	}
	defer func() { _ = ix.Close() }()
	from := int64(0)
	if !since.IsZero() {
		from = since.UnixMilli()
	}
	var used []ModelUse
	err = each(ix.DB(), `SELECT response_model, engine, count(*), max(at) FROM model_calls
		WHERE at >= ? AND response_model != '' AND outcome = 'ok' GROUP BY 1, 2 ORDER BY 3 DESC, 1`, []any{from}, func(scan func(...any) error) error {
		var u ModelUse
		var last int64
		if err := scan(&u.Model, &u.Engine, &u.Calls, &last); err != nil {
			return err
		}
		u.LastAt = time.UnixMilli(last).UTC()
		used = append(used, u)
		return nil
	})
	return used, err
}
