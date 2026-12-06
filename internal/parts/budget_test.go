package parts

import (
	"slices"
	"strings"
	"testing"
)

const vertexEngine = "      vertex:\n        type: vertex\n        project: my-corp-ai-123\n        location: global\n"

// A budget is an engine's setting: money (USD unless it says another currency, which then needs the owner's
// rate) or tokens, per calendar day, week or month, warning at a share of it (80% when left out).
func TestEngineBudget(t *testing.T) {
	for name, c := range map[string]struct {
		budget string
		want   Budget
	}{
		"dollars":       {"{limit: 300, per: month}", Budget{Limit: 300, Currency: "USD", Per: "month", WarnAt: 0.8}},
		"another share": {"{limit: 300, per: month, warn_at: 90%}", Budget{Limit: 300, Currency: "USD", Per: "month", WarnAt: 0.9}},
		"euros":         {"{limit: 280, per: week, currency: EUR, usd_rate: 0.92}", Budget{Limit: 280, Currency: "EUR", USDRate: 0.92, Per: "week", WarnAt: 0.8}},
		"tokens":        {"{tokens: 50M, per: day}", Budget{Tokens: 50_000_000, Per: "day", WarnAt: 0.8}},
		"thousands":     {"{tokens: 250k, per: day}", Budget{Tokens: 250_000, Per: "day", WarnAt: 0.8}},
	} {
		t.Run(name, func(t *testing.T) {
			s, p := parseProxy(t, vertexEngine+"        budget: "+c.budget+"\n")
			if probs := s.Validate(); len(probs) != 0 {
				t.Fatalf("problems: %+v", probs)
			}
			got := p.Engine("vertex").Budget
			if got == nil || *got != c.want {
				t.Fatalf("budget %+v; want %+v", got, c.want)
			}
		})
	}
	// An engine with no budget has none: nothing is assumed.
	_, p := parseProxy(t, vertexEngine)
	if b := p.Engine("vertex").Budget; b != nil {
		t.Fatalf("no budget stated, got %+v", b)
	}
}

// Every mistake in a budget is named at its line.
func TestEngineBudget_Problems(t *testing.T) {
	const at = "parts.inference-proxy.engines.vertex.budget"
	for name, c := range map[string]struct{ budget, path string }{
		"money and tokens":       {"{limit: 300, tokens: 5M, per: month}", at},
		"neither":                {"{per: month}", at},
		"no period":              {"{limit: 300}", at + ".per"},
		"another period":         {"{limit: 300, per: year}", at + ".per"},
		"a negative limit":       {"{limit: -5, per: month}", at + ".limit"},
		"words for a limit":      {"{limit: lots, per: month}", at + ".limit"},
		"tokens not a count":     {"{tokens: many, per: day}", at + ".tokens"},
		"euros without the rate": {"{limit: 280, per: month, currency: EUR}", at + ".usd_rate"},
		"a rate for dollars":     {"{limit: 300, per: month, usd_rate: 1.1}", at + ".usd_rate"},
		"not a currency code":    {"{limit: 300, per: month, currency: euro, usd_rate: 0.9}", at + ".currency"},
		"a currency on tokens":   {"{tokens: 5M, per: day, currency: EUR, usd_rate: 0.9}", at + ".currency"},
		"a share past 100%":      {"{limit: 300, per: month, warn_at: 150%}", at + ".warn_at"},
		"a share of 100%":        {"{limit: 300, per: month, warn_at: 100%}", at + ".warn_at"},
		"refusing, not built":    {"{limit: 300, per: month, at_limit: refuse}", at + ".at_limit"},
		"an unknown setting":     {"{limit: 300, per: month, colour: red}", at + ".colour"},
		"not a mapping":          {"300", at},
		"an infinite limit":      {"{limit: .inf, per: month}", at + ".limit"},
		"not a number":           {"{limit: .nan, per: month}", at + ".limit"},
		"Inf as text":            {"{limit: Inf, per: month}", at + ".limit"},
		"a zero limit":           {"{limit: 0, per: month}", at + ".limit"},
		"a zero share":           {"{limit: 300, per: month, warn_at: 0%}", at + ".warn_at"},
		"a zero rate":            {"{limit: 3, per: month, currency: EUR, usd_rate: 0}", at + ".usd_rate"},
		"zero tokens":            {"{tokens: 0k, per: day}", at + ".tokens"},
		"too many tokens":        {"{tokens: 9e12M, per: day}", at + ".tokens"},
		"an infinite rate":       {"{limit: 3, per: month, currency: EUR, usd_rate: Inf}", at + ".usd_rate"},
	} {
		s, _ := parseProxy(t, vertexEngine+"        budget: "+c.budget+"\n")
		probs := s.Validate()
		if !slices.ContainsFunc(probs, func(p Problem) bool { return p.Path == c.path }) {
			t.Errorf("%s: no problem at %s: %+v", name, c.path, probs)
		}
	}
}

// A budget is set and cleared as one line of the file, the rest kept as it was; a wrong one writes nothing.
func TestSetAndClearBudget(t *testing.T) {
	before := "shell: /bin/zsh   # mine\nparts:\n  inference-proxy:\n    enabled: true\n    engines:\n" + vertexEngine
	file := writeConfig(t, before)
	// 80% is the default, so it is not written out.
	if err := SetBudget(file, "vertex", Budget{Limit: 300, Per: PerMonth, WarnAt: 0.8}); err != nil {
		t.Fatal(err)
	}
	s, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if b := s.Parts["inference-proxy"].Engine("vertex").Budget; b == nil || b.Limit != 300 || b.Currency != "USD" || b.Per != PerMonth {
		t.Fatalf("budget %+v", b)
	}
	if text := readFile(t, file); !strings.HasPrefix(text, before) || !strings.Contains(text, "budget: {limit: 300, per: month}") {
		t.Fatalf("file:\n%s", text)
	}
	// Euros with a rate, and a share; changing a budget replaces it.
	if err := SetBudget(file, "vertex", Budget{Limit: 280.5, Per: PerWeek, Currency: "EUR", USDRate: 0.92, WarnAt: 0.9}); err != nil {
		t.Fatal(err)
	}
	s, _ = Load(file)
	if b := s.Parts["inference-proxy"].Engine("vertex").Budget; b == nil || b.Limit != 280.5 || b.Currency != "EUR" || b.USDRate != 0.92 || b.WarnAt != 0.9 || b.Per != PerWeek {
		t.Fatalf("changed budget %+v", b)
	}
	// One that would not be valid is refused, and the file stays as it was.
	kept := readFile(t, file)
	if err := SetBudget(file, "vertex", Budget{Limit: 300, Per: PerMonth, Currency: "EUR"}); err == nil {
		t.Fatal("euros with no rate were written")
	}
	if readFile(t, file) != kept {
		t.Fatal("a refused budget changed the file")
	}
	if err := SetBudget(file, "nosuch", Budget{Limit: 1, Per: PerDay}); err == nil {
		t.Fatal("a budget for an engine the file does not have was written")
	}
	if err := ClearBudget(file, "vertex"); err != nil {
		t.Fatal(err)
	}
	s, _ = Load(file)
	if b := s.Parts["inference-proxy"].Engine("vertex").Budget; b != nil {
		t.Fatalf("cleared, still %+v", b)
	}
	if err := ClearBudget(file, "vertex"); err == nil {
		t.Fatal("clearing a budget that is not there said nothing")
	}
}

// A budget never changes which engines run: an engine the file does not state, built-in or not, is refused,
// since adding it would make the file's list of engines the whole list.
func TestSetBudget_OnlyStatedEngines(t *testing.T) {
	before := "parts:\n  inference-proxy:\n    enabled: true\n"
	file := writeConfig(t, before)
	for _, engine := range []string{EngineCodex, EngineAnthropic} {
		if err := SetBudget(file, engine, Budget{Tokens: 50_000_000, Per: PerDay}); err == nil || !strings.Contains(err.Error(), "first") {
			t.Fatalf("%s: %v; want a refusal saying to add it first", engine, err)
		}
	}
	if readFile(t, file) != before {
		t.Fatal("a refused budget changed the file")
	}
	// Once the file states it, it takes one.
	file = writeConfig(t, before+"    engines:\n      anthropic:\n        enabled: true\n")
	if err := SetBudget(file, EngineAnthropic, Budget{Limit: 50, Per: PerMonth}); err != nil {
		t.Fatal(err)
	}
}

// The warning share is written as the percent the file reads back.
func TestSetBudget_WritesTheShareAsAPercent(t *testing.T) {
	file := writeConfig(t, "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n"+vertexEngine)
	if err := SetBudget(file, "vertex", Budget{Limit: 300, Per: PerMonth, WarnAt: 0.9}); err != nil {
		t.Fatal(err)
	}
	if text := readFile(t, file); !strings.Contains(text, `warn_at: "90%"`) {
		t.Fatalf("file:\n%s", text)
	}
}
