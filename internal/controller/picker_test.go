package controller

import (
	"strings"
	"testing"
)

func pickerReport() ModelsReport {
	return Models(ModelSources{
		Codex: []CodexModelInfo{
			{Name: "gpt-6.2-sol", Window: 475000},
			{Name: "gpt-6.2-astra", Window: 258400},
			{Name: "gpt-5.6-luna", Window: 258400},
		},
		CodexListed:  true,
		DefaultCodex: "gpt-6.2-sol",
		EnginesOn:    []string{"codex", "anthropic"},
		Priced:       func(string) bool { return true },
		// The rows are ordered by how much each model answered, so the picker lists the used ones first.
		Used: []ModelUse{{Model: "codex:gpt-6.2-sol", Calls: 600}, {Model: "codex:gpt-6.2-astra", Calls: 10}},
	})
}

// The lineup Claude Code's picker is given: a row per model the proxy can answer, the default first, each
// labelled and with its window said. Claude's own models are left out, since the picker has them already.
func TestPickerLineup(t *testing.T) {
	got := PickerLineup(pickerReport(), true)
	var names []string
	for _, o := range got.Options {
		names = append(names, o.Model)
	}
	if want := "codex:gpt-6.2-sol codex:gpt-6.2-astra codex:gpt-5.6-luna"; strings.Join(names, " ") != want {
		t.Errorf("rows %q, want %q", names, want)
	}
	first := got.Options[0]
	if first.Label != "Codex gpt-6.2-sol" || !strings.Contains(first.Description, "900k") || !strings.Contains(first.Description, "default") {
		t.Errorf("first row %+v", first)
	}
	if !strings.Contains(got.Options[1].Description, "900k") {
		t.Errorf("astra's row %+v", got.Options[1])
	}
	// The window the session is told is the largest of the rows, so the biggest model is not crippled; each
	// row's own window is carried beside it, for a per-model auto-compact window.
	if got.Window != 900000 || got.WindowModel != "codex:gpt-6.2-sol" {
		t.Errorf("window %d from %q, want 900000 from sol", got.Window, got.WindowModel)
	}
	if got.Windows["codex:gpt-6.2-astra"] != 900000 || got.Windows["codex:gpt-6.2-sol"] != 900000 || got.Windows["codex:gpt-5.6-luna"] != 258400 {
		t.Errorf("per-model windows %v", got.Windows)
	}
}

// Only a model the proxy can answer is offered, and what was left out says why.
func TestPickerLineup_LeavesOutWhatCannotAnswer(t *testing.T) {
	report := Models(ModelSources{
		Codex:        []CodexModelInfo{{Name: "gpt-6.2-sol", Window: 475000}},
		CodexListed:  true,
		DefaultCodex: "gpt-6.2-sol",
		Named:        map[string]string{"house": "rits/zai-org/glm-5-3"},
		EnginesOn:    []string{"anthropic"}, // codex is off
		Priced:       func(string) bool { return false },
	})
	got := PickerLineup(report, true)
	if len(got.Options) != 0 || got.Window != 0 {
		t.Fatalf("%+v", got)
	}
	joined := strings.Join(got.LeftOut, " | ")
	if !strings.Contains(joined, "codex:gpt-6.2-sol") || !strings.Contains(joined, "codex is off") {
		t.Errorf("left out: %s", joined)
	}
	// A model whose window aimux does not know is not offered: the window told to the session is the smallest
	// of the rows, and an unknown one could be smaller still, so a session on it would be refused, not compact.
	noWindow := PickerLineup(Models(ModelSources{
		Codex:        []CodexModelInfo{{Name: "gpt-6.2-sol", Window: 475000}, {Name: "gpt-new", Window: 0}},
		CodexListed:  true,
		DefaultCodex: "gpt-6.2-sol",
		EnginesOn:    []string{"codex"},
		Priced:       func(string) bool { return true },
	}), true)
	if len(noWindow.Options) != 1 || noWindow.Options[0].Model != "codex:gpt-6.2-sol" || noWindow.Window != 900000 {
		t.Errorf("with a model of unknown window: %+v", noWindow)
	}
	if !strings.Contains(strings.Join(noWindow.LeftOut, " | "), "gpt-new: how much conversation it holds is not known") {
		t.Errorf("left out: %v", noWindow.LeftOut)
	}

	// A model with no engine prefix is Claude's as far as the proxy is concerned: it is not offered as its own
	// row, and the picker's built-in Claude rows stand.
	if strings.Contains(joined, "glm-5-3") && !strings.Contains(joined, "anthropic") {
		t.Errorf("left out: %s", joined)
	}
}

// Nothing known: an empty lineup, said plainly, and no window.
func TestPickerLineup_Empty(t *testing.T) {
	got := PickerLineup(ModelsReport{}, true)
	if len(got.Options) != 0 || got.Window != 0 || got.WindowModel != "" {
		t.Fatalf("%+v", got)
	}
}

// The settings document a launch hands Claude Code: the picker's rows, and the window for a session that may
// switch between them. Rows aimux did not write are not in it, so it never carries a model the proxy cannot
// answer; with no rows there is no document to write.
func TestPickerSettings(t *testing.T) {
	doc, ok := PickerSettings(PickerLineup(pickerReport(), true))
	if !ok {
		t.Fatal("no document for a lineup with rows")
	}
	picker, _ := doc["modelPicker"].(map[string]any)
	options, _ := picker["options"].([]PickerEntry)
	if len(options) != 3 || options[0].Model != "codex:gpt-6.2-sol" {
		t.Errorf("picker %+v", picker)
	}
	if replace, isSet := picker["replaceBuiltInOptions"]; isSet && replace != false {
		t.Errorf("the built-in Claude rows were dropped: %v", replace)
	}
	// The session is told the largest window, so the biggest model keeps its room; each model that holds less
	// gets its own auto-compact window, so it compacts at its own limit in the same session.
	env, _ := doc["env"].(map[string]string)
	if env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "900000" {
		t.Errorf("env %v", env)
	}
	per, _ := doc["modelSettings"].(map[string]any)
	for model, window := range map[string]int{"codex:gpt-6.2-astra": 900000, "codex:gpt-6.2-sol": 900000, "codex:gpt-5.6-luna": 258400} {
		entry, _ := per[model].(map[string]any)
		if entry["autoCompactWindow"] != window {
			t.Errorf("%s: got %v, want autoCompactWindow %d", model, entry, window)
		}
	}
	if _, ok := PickerSettings(Lineup{}); ok {
		t.Error("a document for an empty lineup")
	}
	// A lineup whose rows have no known window says no window at all, rather than a wrong one.
	noWindow, ok := PickerSettings(Lineup{Options: []PickerEntry{{Model: "codex:x", Label: "x"}}})
	if !ok {
		t.Fatal("no document for a lineup with a row")
	}
	if _, isSet := noWindow["env"]; isSet {
		t.Errorf("a window with none known: %v", noWindow["env"])
	}
}

// Without --all the picker stays short: the default and the models that answered something lately. The rest
// are named, with how to reach them anyway.
func TestPickerLineup_NarrowByDefault(t *testing.T) {
	narrow := PickerLineup(pickerReport(), false)
	var names []string
	for _, o := range narrow.Options {
		names = append(names, o.Model)
	}
	if want := "codex:gpt-6.2-sol codex:gpt-6.2-astra"; strings.Join(names, " ") != want {
		t.Errorf("rows %q, want %q", names, want)
	}
	if !strings.Contains(strings.Join(narrow.LeftOut, " | "), "codex:gpt-5.6-luna: not used lately; /model codex:gpt-5.6-luna still reaches it") {
		t.Errorf("left out: %v", narrow.LeftOut)
	}
	// A model kept out of the picker is still reachable by name, so its own window is still recorded and it
	// still compacts at its own limit.
	if narrow.Window != 900000 || narrow.Windows["codex:gpt-6.2-astra"] != 900000 || narrow.Windows["codex:gpt-5.6-luna"] != 258400 {
		t.Errorf("window %d, per-model %v", narrow.Window, narrow.Windows)
	}
	doc, _ := PickerSettings(narrow)
	per, _ := doc["modelSettings"].(map[string]any)
	if _, held := per["codex:gpt-5.6-luna"]; !held {
		t.Errorf("a model kept out of the picker lost its window: %v", per)
	}
}

// A model that holds less than the smallest auto-compact window Claude Code takes cannot be held to its own
// limit, so it is not offered at all, and it says why.
func TestPickerLineup_LeavesOutATinyWindow(t *testing.T) {
	got := PickerLineup(Models(ModelSources{
		Codex:        []CodexModelInfo{{Name: "gpt-6.2-sol", Window: 475000}, {Name: "gpt-tiny", Window: 40000}},
		CodexListed:  true,
		DefaultCodex: "gpt-6.2-sol",
		EnginesOn:    []string{"codex"},
		Priced:       func(string) bool { return true },
	}), true)
	if len(got.Options) != 1 || got.Options[0].Model != "codex:gpt-6.2-sol" {
		t.Errorf("rows %+v", got.Options)
	}
	if _, recorded := got.Windows["codex:gpt-tiny"]; recorded {
		t.Errorf("a window was recorded for a model that cannot be held to it: %v", got.Windows)
	}
	if !strings.Contains(strings.Join(got.LeftOut, " | "), "gpt-tiny: holds 40k, less than the smallest auto-compact window") {
		t.Errorf("left out: %v", got.LeftOut)
	}
}

// gpt-6.3-astra holds the same explicit 900k picker budget as the 6.2 models it follows, so a session can
// switch onto it without being held to its smaller listed window; a model with no budget keeps its own.
func TestPickerLineup_Astra63Budget(t *testing.T) {
	report := Models(ModelSources{
		Codex: []CodexModelInfo{
			{Name: "gpt-6.3-astra", Window: 258400},
			{Name: "gpt-6.2-sol", Window: 475000},
			{Name: "gpt-5.6-luna", Window: 258400},
		},
		CodexListed:  true,
		DefaultCodex: "gpt-6.2-sol",
		EnginesOn:    []string{"codex"},
		Priced:       func(string) bool { return true },
	})
	got := PickerLineup(report, true)
	if got.Windows["codex:gpt-6.3-astra"] != 900000 {
		t.Errorf("6.3-astra window %d, want 900000", got.Windows["codex:gpt-6.3-astra"])
	}
	if got.Windows["codex:gpt-5.6-luna"] != 258400 {
		t.Errorf("luna window %d, want its own 258400", got.Windows["codex:gpt-5.6-luna"])
	}
	doc, _ := PickerSettings(got)
	per, _ := doc["modelSettings"].(map[string]any)
	if entry, _ := per["codex:gpt-6.3-astra"].(map[string]any); entry["autoCompactWindow"] != 900000 {
		t.Errorf("6.3-astra settings %v, want autoCompactWindow 900000", entry)
	}
}
