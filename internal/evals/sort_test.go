package evals

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/llm"
)

func sortItems() []Correction {
	mk := func(session, said string) Correction {
		turn := "2"
		return Correction{Schema: CorrectionSchema, CaseKey: CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
			CapturedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Request: "run the suite", WrongResponse: Excerpt{Excerpt: "all tests pass"},
			Said: Said{Form: FormWritten, Text: said}, Kind: KindError}
	}
	return []Correction{mk("s1", "you never ran the e2e tests"), mk("s2", "only the README, please"), mk("s3", "token ghp_"+strings.Repeat("a", 36)+" leaked")}
}

func sortTypes() FailureTypes {
	return FailureTypes{Schema: FailureTypesSchema, Version: 1, Types: []FailureType{
		{ID: "verify_before_concluding", Description: "declares without checking"}, {ID: "scope_to_what_was_given", Description: "does more than asked"}}}
}

func sortOn(t *testing.T, reply string) ([]Assignment, []string, string, error) {
	t.Helper()
	cli, promptFile := answering(t, reply)
	client := &llm.Client{Primary: cli, Label: "sort", Record: func(cost.Usage) error { return nil }}
	got, problems, err := Sort(t.Context(), client, "sonnet", sortItems(), sortTypes())
	prompt, _ := os.ReadFile(promptFile) // #nosec G304 -- the test's own file
	return got, problems, string(prompt), err
}

// Each correction gets a type from the list, a proposed new one, or none; the prompt holds the types and what was
// said (secrets redacted), and the answer's keys must be the ones asked about.
func TestSort(t *testing.T) {
	items := sortItems()
	reply := `{"types":[{"case_key":"` + items[0].CaseKey + `","type":"verify_before_concluding"},` +
		`{"case_key":"` + items[1].CaseKey + `","type":"new:does_more_than_asked"},` +
		`{"case_key":"` + items[2].CaseKey + `","type":null},` +
		`{"case_key":"000000000000","type":"verify_before_concluding"},` +
		`{"case_key":"` + items[1].CaseKey + `","type":"Made Up"}]}`
	got, problems, prompt, err := sortOn(t, reply)
	if err != nil {
		t.Fatal(err)
	}
	// The null answer comes back as an empty type (not placeable), so the caller can remember it.
	if len(got) != 3 || got[0].CaseKey != items[0].CaseKey || got[0].Type != "verify_before_concluding" || got[1].Type != "new:does_more_than_asked" ||
		got[2].CaseKey != items[2].CaseKey || got[2].Type != "" {
		t.Errorf("assignments %+v", got)
	}
	if len(problems) != 2 {
		t.Errorf("problems %q; want the unknown key and the bad type", problems)
	}
	for _, want := range []string{"verify_before_concluding", "declares without checking", "you never ran the e2e tests", items[0].CaseKey, SortPromptVersion} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if strings.Contains(prompt, "ghp_"+strings.Repeat("a", 36)) {
		t.Error("a token reached the prompt")
	}
}

// An answer with no types list is an error, not "nothing to sort".
func TestSort_NoList(t *testing.T) {
	if _, _, _, err := sortOn(t, `{"found":[]}`); err == nil {
		t.Error("an answer with no types list was accepted")
	}
}

// A model that writes "null" (or "none") as a string means null: not placeable, set aside, never an unknown type.
func TestSort_NullAsAString(t *testing.T) {
	items := sortItems()
	reply := `{"types":[{"case_key":"` + items[0].CaseKey + `","type":"null"},{"case_key":"` + items[1].CaseKey + `","type":"None"}]}`
	got, problems, _, err := sortOn(t, reply)
	if err != nil || len(problems) != 0 || len(got) != 2 || got[0].Type != "" || got[1].Type != "" {
		t.Errorf("got %+v, problems %q, err %v; want both answered as not placeable", got, problems, err)
	}
}
