package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func TestModels_OneListFromEverySource(t *testing.T) {
	src := ModelSources{
		Codex: []CodexModelInfo{
			{Name: "gpt-6.2-sol", Window: 475000},
			{Name: "gpt-6.2-astra", Window: 258400},
		},
		CodexListed:  true,
		DefaultCodex: "gpt-6.2-sol",
		Named:        map[string]string{"implement": "codex:gpt-6.2-sol", "review": "claude-opus-5-5", "old": "codex:gpt-5-retired", "lab": "enmaas:rits/deepseek-v4"},
		Roles:        map[string]string{"subagent": "implement"},
		EnginesOn:    []string{"codex", "anthropic"},
		Priced:       func(model string) bool { return strings.HasPrefix(model, "claude-") },
		// Windows a status line reported: a Claude model's are known only this way; a Codex model's stay Codex's.
		Seen:     map[string]ModelWindow{"claude-opus-5-5": {Window: 200000}, "claude-opus-5-5[1m]": {Window: 1000000}, "codex:gpt-6.2-sol": {Window: 1}},
		Sessions: []WindowRow{{Session: "s1", Model: "claude-opus-5-5", Window: 200000, Used: 100000, Percent: 50}},
		Used: []ModelUse{
			{Model: "codex:gpt-6.2-sol", Engine: "codex", Calls: 900, LastAt: time.Unix(200, 0)},
			{Model: "claude-opus-5-5", Engine: "anthropic", Calls: 300, LastAt: time.Unix(300, 0)},
			{Model: "claude-fable-5-2", Engine: "anthropic", Calls: 40, LastAt: time.Unix(100, 0)},
			// The ledger keeps an answer's model as the engine named it; the engine says how a session names it.
			{Model: "rits/deepseek-v4", Engine: "enmaas", Calls: 4, LastAt: time.Unix(50, 0)},
			{Model: "gpt-6.2-sol", Engine: "codex", Calls: 100, LastAt: time.Unix(10, 0)},
		},
	}
	report := Models(src)
	row := func(name string) ModelRow {
		for _, r := range report.Rows {
			if r.Name == name {
				return r
			}
		}
		t.Fatalf("no row %s in %+v", name, report.Rows)
		return ModelRow{}
	}
	var order []string
	for _, r := range report.Rows {
		order = append(order, r.Name)
	}
	// By engine, then the most used first, then by name.
	want := "claude-opus-5-5 claude-fable-5-2 claude-opus-5-5[1m] codex:gpt-6.2-sol codex:gpt-5-retired codex:gpt-6.2-astra enmaas:rits/deepseek-v4"
	if got := strings.Join(order, " "); got != want {
		t.Errorf("rows:\n%s\nwant\n%s", got, want)
	}
	sol := row("codex:gpt-6.2-sol")
	if sol.Engine != "codex" || sol.Window != 475000 || sol.WindowFrom != WindowFromCodex || !sol.Default || sol.Calls != 1000 || !sol.LastAt.Equal(time.Unix(200, 0)) ||
		strings.Join(sol.Names, ",") != "implement" || strings.Join(sol.Roles, ",") != "subagent" || !sol.EngineOn || len(sol.Notes) != 1 || !strings.Contains(sol.Notes[0], "no price") {
		t.Errorf("sol %+v", sol)
	}
	// A Claude model's window is the one a session reported; one no session reported is not known, never guessed.
	if big := row("claude-opus-5-5[1m]"); big.Window != 1000000 || big.WindowFrom != WindowFromSession || !big.Priced || big.Calls != 0 {
		t.Errorf("1m %+v", big)
	}
	if fable := row("claude-fable-5-2"); fable.Window != 0 || fable.WindowFrom != "" {
		t.Errorf("fable %+v", fable)
	}
	if len(report.Sessions) != 1 || report.Sessions[0].Session != "s1" {
		t.Errorf("sessions %+v", report.Sessions)
	}
	opus := row("claude-opus-5-5")
	if opus.Window != 200000 || opus.WindowFrom != WindowFromSession || !opus.Priced || strings.Join(opus.Names, ",") != "review" || len(opus.Notes) != 0 {
		t.Errorf("opus %+v", opus)
	}
	// Named in the settings and gone from Codex's list: the row says so.
	if old := row("codex:gpt-5-retired"); old.Window != 0 || !strings.Contains(strings.Join(old.Notes, "; "), "not in Codex's list") {
		t.Errorf("retired %+v", old)
	}
	// A named upstream whose engine the proxy does not run.
	if lab := row("enmaas:rits/deepseek-v4"); lab.Engine != "enmaas" || lab.EngineOn || lab.Calls != 4 || lab.WindowFrom != "" || !strings.Contains(strings.Join(lab.Notes, "; "), "enmaas engine is not on") {
		t.Errorf("lab %+v", lab)
	}
	if astra := row("codex:gpt-6.2-astra"); astra.Calls != 0 || astra.Default || len(astra.Names) != 0 {
		t.Errorf("astra %+v", astra)
	}

	// The default Codex model missing from Codex's list is a problem with every Codex session: said at the top.
	src.DefaultCodex = "gpt-9-not-yet"
	if got := Models(src); len(got.Problems) != 1 || !strings.Contains(got.Problems[0], "gpt-9-not-yet") || row2(got, "codex:gpt-9-not-yet").Default != true {
		t.Errorf("problems %v", got.Problems)
	}
	// Codex's list could not be read: windows are not known, and that is said once, not per row.
	src.Codex, src.CodexListed, src.DefaultCodex = nil, false, "gpt-6.2-sol"
	got := Models(src)
	if len(got.Problems) != 1 || !strings.Contains(got.Problems[0], "Codex's list of its models could not be read") {
		t.Errorf("problems %v", got.Problems)
	}
	if r := row2(got, "codex:gpt-6.2-sol"); r.Window != 0 || strings.Contains(strings.Join(r.Notes, ";"), "not in Codex's list") {
		t.Errorf("%+v", r)
	}
	// Settings that could not be read: the names column is empty for that reason, and the report says so.
	src.SettingsProblem = "~/.aimux/config.yaml has a problem, so your names for models are not shown; aimux setup --check says what"
	if got := Models(src); len(got.Problems) != 2 || !strings.Contains(got.Problems[1], "aimux setup --check") {
		t.Errorf("problems %v", got.Problems)
	}
	src.WindowsProblem = "~/.aimux/windows.json could not be read"
	if got := Models(src); len(got.Problems) != 3 || got.Problems[2] != src.WindowsProblem {
		t.Errorf("problems %v", got.Problems)
	}
	if empty := Models(ModelSources{}); empty.Rows == nil || len(empty.Rows) != 0 || empty.Sessions == nil {
		t.Errorf("nothing known: %+v", empty)
	}
}

func row2(r ModelsReport, name string) ModelRow {
	for _, x := range r.Rows {
		if x.Name == name {
			return x
		}
	}
	return ModelRow{}
}

// What answered, from the ledger: per model that answered, how many calls and when last.
func TestModelsUsed(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	call := func(served, engine string, ago time.Duration) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: "s1", Role: "main", Call: "m" + served + ago.String(), At: now.Add(-ago),
			RequestModel: served, ResponseModel: served, Engine: engine, Outcome: ledger.OutcomeOK}
	}
	dir := meterLedger(t,
		call("codex:gpt-6.2-sol", "codex", time.Hour), call("codex:gpt-6.2-sol", "codex", 2*time.Hour),
		call("claude-opus-5-5", "anthropic", 3*time.Hour),
		call("claude-opus-5-5", "anthropic", 30*24*time.Hour),
		call("", "anthropic", time.Hour), // nothing answered
		func() ledger.Line { // a call that failed did not answer
			l := call("claude-opus-5-5", "anthropic", 4*time.Hour)
			l.Outcome = "upstream_error"
			return l
		}(),
	)
	used, err := ModelsUsed(dir, now.Add(-7*24*time.Hour))
	if err != nil || len(used) != 2 {
		t.Fatalf("%+v %v", used, err)
	}
	if u := used[0]; u.Model != "codex:gpt-6.2-sol" || u.Engine != "codex" || u.Calls != 2 || !u.LastAt.Equal(now.Add(-time.Hour)) {
		t.Errorf("%+v", u)
	}
	if u := used[1]; u.Model != "claude-opus-5-5" || u.Calls != 1 {
		t.Errorf("%+v", u)
	}
	if none, err := ModelsUsed(t.TempDir()+"/none", time.Time{}); err != nil || len(none) != 0 {
		t.Errorf("no ledger: %+v %v", none, err)
	}
}
