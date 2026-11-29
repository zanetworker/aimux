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
	got := PickerLineup(pickerReport())
	var names []string
	for _, o := range got.Options {
		names = append(names, o.Model)
	}
	if want := "codex:gpt-6.2-sol codex:gpt-6.2-astra codex:gpt-5.6-luna"; strings.Join(names, " ") != want {
		t.Errorf("rows %q, want %q", names, want)
	}
	first := got.Options[0]
	if first.Label != "Codex gpt-6.2-sol" || !strings.Contains(first.Description, "475k") || !strings.Contains(first.Description, "default") {
		t.Errorf("first row %+v", first)
	}
	if !strings.Contains(got.Options[1].Description, "258k") {
		t.Errorf("astra's row %+v", got.Options[1])
	}
	// The window told to a session that may switch between these rows is the smallest of them, so every one
	// of them compacts before it is refused.
	if got.Window != 258400 || got.WindowModel != "codex:gpt-6.2-astra" {
		t.Errorf("window %d from %q, want 258400 from astra", got.Window, got.WindowModel)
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
	got := PickerLineup(report)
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
	}))
	if len(noWindow.Options) != 1 || noWindow.Options[0].Model != "codex:gpt-6.2-sol" || noWindow.Window != 475000 {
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
	got := PickerLineup(ModelsReport{})
	if len(got.Options) != 0 || got.Window != 0 || got.WindowModel != "" {
		t.Fatalf("%+v", got)
	}
}

// The settings document a launch hands Claude Code: the picker's rows, and the window for a session that may
// switch between them. Rows aimux did not write are not in it, so it never carries a model the proxy cannot
// answer; with no rows there is no document to write.
func TestPickerSettings(t *testing.T) {
	doc, ok := PickerSettings(PickerLineup(pickerReport()))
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
	env, _ := doc["env"].(map[string]string)
	if env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "258400" {
		t.Errorf("env %v", env)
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

// The command line a wrapper runs: aimux's settings file first, then everything the caller typed, untouched,
// so a --settings of the caller's own is the later one and wins.
func TestClaudeArgs(t *testing.T) {
	got := ClaudeArgs("/tmp/lineup.json", []string{"-c", "--settings", "mine.json"})
	want := "--settings /tmp/lineup.json -c --settings mine.json"
	if strings.Join(got, " ") != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := ClaudeArgs("", []string{"-c"}); strings.Join(got, " ") != "-c" {
		t.Errorf("with no file: %q", got)
	}
	if got := ClaudeArgs("", nil); len(got) != 0 {
		t.Errorf("with nothing: %q", got)
	}
}
