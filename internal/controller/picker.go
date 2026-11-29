package controller

import (
	"fmt"
	"strings"
)

// PickerEntry is one row of Claude Code's /model picker, as its modelPicker setting takes it.
type PickerEntry struct {
	Model       string `json:"model"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Lineup is the rows to offer a session that goes through the proxy, with the context window to tell it.
type Lineup struct {
	Options []PickerEntry `json:"options"`
	// Window is the window to tell a session that may switch between these rows: the smallest known among
	// them, so every one of them compacts before its engine refuses the conversation. 0 when none is known.
	Window      int    `json:"window,omitempty"`
	WindowModel string `json:"window_model,omitempty"` // the row that window comes from
	// LeftOut says, a line each, which model aimux knows of but did not offer, and why.
	LeftOut []string `json:"left_out,omitempty"`
}

// PickerLineup is the lineup for the models in report: one row per model the running proxy can answer under a
// name of its own and whose context window aimux knows. Claude's own models are left out, since Claude Code's picker already lists them and a row
// for one would be skipped; so is a model whose engine the proxy does not answer with, which would fail only
// when it was chosen. The default model comes first, then the rest in the report's order.
func PickerLineup(report ModelsReport) Lineup {
	lineup := Lineup{Options: []PickerEntry{}}
	// The default first, then the rest in the report's order.
	var rows []ModelRow
	for _, r := range report.Rows {
		if r.Default {
			rows = append(rows, r)
		}
	}
	for _, r := range report.Rows {
		if !r.Default {
			rows = append(rows, r)
		}
	}
	for _, r := range rows {
		switch {
		case r.Engine == "anthropic":
			// Named without an engine, so the proxy sends it to Anthropic: Claude Code's own rows cover its
			// models, and anything else there is not the proxy's to offer.
			lineup.LeftOut = append(lineup.LeftOut, fmt.Sprintf("%s: goes to anthropic, which the picker lists already", r.Name))
			continue
		case r.EngineKnown && !r.EngineOn:
			lineup.LeftOut = append(lineup.LeftOut, fmt.Sprintf("%s: %s is off", r.Name, r.Engine))
			continue
		case !r.EngineKnown:
			lineup.LeftOut = append(lineup.LeftOut, fmt.Sprintf("%s: the proxy did not say whether %s answers", r.Name, r.Engine))
			continue
		case r.Window <= 0:
			// The window told to the session is the smallest of the rows. A row whose window aimux does not
			// know could be smaller than any of them, and a session on it would be refused rather than
			// compact, so it is not offered at all.
			lineup.LeftOut = append(lineup.LeftOut, fmt.Sprintf("%s: how much conversation it holds is not known", r.Name))
			continue
		}
		lineup.Options = append(lineup.Options, PickerEntry{Model: r.Name, Label: pickerLabel(r), Description: pickerWords(r)})
		if lineup.Window == 0 || r.Window < lineup.Window {
			lineup.Window, lineup.WindowModel = r.Window, r.Name
		}
	}
	return lineup
}

// pickerLabel is the row's name in the picker: the engine, then the model as its own people write it.
func pickerLabel(r ModelRow) string {
	engine, model, found := strings.Cut(r.Name, ":")
	if !found {
		return r.Name
	}
	return strings.ToUpper(engine[:1]) + engine[1:] + " " + model
}

// pickerWords is the row's second line: how much conversation it holds, that it is the default, and the names
// of the owner's that point at it.
func pickerWords(r ModelRow) string {
	var parts []string
	if r.Window > 0 {
		parts = append(parts, fmt.Sprintf("%s window", shortTokenCount(r.Window)))
	}
	if r.Default {
		parts = append(parts, "the default")
	}
	if len(r.Names) > 0 {
		parts = append(parts, "your "+strings.Join(r.Names, ", "))
	}
	parts = append(parts, "through the aimux proxy")
	return strings.Join(parts, " · ")
}

// shortTokenCount is a window as a person reads it: 258k, 1.0M.
func shortTokenCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

// PickerSettings is the Claude Code settings document that carries a lineup: the rows for its /model picker,
// and the context window to tell a session that may switch between them. The built-in Claude rows are kept
// (replaceBuiltInOptions stays off), so a session can still pick a Claude model. ok is false when the lineup
// has no rows, and then there is nothing to write.
func PickerSettings(l Lineup) (map[string]any, bool) {
	if len(l.Options) == 0 {
		return nil, false
	}
	doc := map[string]any{"modelPicker": map[string]any{"options": l.Options}}
	if l.Window > 0 {
		doc["env"] = map[string]string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS": fmt.Sprintf("%d", l.Window)}
	}
	return doc, true
}

// ClaudeArgs is the command line a wrapper runs: aimux's settings file first, then what the caller typed,
// untouched. Ours comes first so a --settings of the caller's own is the later one and wins. An empty path
// adds nothing.
func ClaudeArgs(settingsPath string, args []string) []string {
	out := make([]string, 0, len(args)+2)
	if settingsPath != "" {
		out = append(out, "--settings", settingsPath)
	}
	return append(out, args...)
}
