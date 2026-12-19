package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// newSuggestRoot builds a root shaped like aimux's: a RunE root (so a stray
// word is an unknown command), a top-level status, and sessions with star.
func newSuggestRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "aimux",
		RunE:          func(*cobra.Command, []string) error { return nil },
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newStatusCmd(), newSessionsCmd(nil, nil, nil))
	return root
}

// runForError executes root with args and returns the message Execute prints.
func runForError(t *testing.T, args ...string) string {
	t.Helper()
	root := newSuggestRoot()
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		t.Fatalf("aimux %v: expected an error", args)
	}
	return errorMessage(root, err)
}

func TestUnknownCommandSuggestsNestedCommand(t *testing.T) {
	msg := runForError(t, "star")
	want := "unknown command \"star\" for \"aimux\"\n\nDid you mean: aimux sessions star  (Toggle star on a session)"
	if msg != want {
		t.Errorf("got:\n%q\nwant:\n%q", msg, want)
	}
}

func TestUnknownCommandSuggestsNestedTypo(t *testing.T) {
	// "stra" is within cobra's distance (2) of "star", not of any top-level name.
	msg := runForError(t, "stra")
	if !strings.Contains(msg, "Did you mean: aimux sessions star  (Toggle star on a session)") {
		t.Errorf("expected a suggestion for a nested typo, got:\n%s", msg)
	}
}

func TestUnknownCommandUnrelatedWordSuggestsNothing(t *testing.T) {
	msg := runForError(t, "zzzz")
	if want := `unknown command "zzzz" for "aimux"`; msg != want {
		t.Errorf("got %q, want %q", msg, want)
	}
}

func TestUnknownCommandTopLevelTypoKeepsCobraSuggestion(t *testing.T) {
	root := newSuggestRoot()
	// A nested "status" also matches; cobra's top-level suggestion must win alone.
	mcp := &cobra.Command{Use: "mcp", Short: "m"}
	mcp.AddCommand(&cobra.Command{Use: "status", Short: "mcp status", Run: func(*cobra.Command, []string) {}})
	root.AddCommand(mcp)
	root.SetArgs([]string{"statsu"})
	msg := errorMessage(root, root.Execute())
	if !strings.Contains(msg, "Did you mean this?\n\tstatus") {
		t.Errorf("cobra's top-level suggestion lost:\n%s", msg)
	}
	if strings.Contains(msg, "aimux mcp status") {
		t.Errorf("nested hint added on top of a top-level suggestion:\n%s", msg)
	}
}

func TestUnknownCommandSkipsHiddenNested(t *testing.T) {
	root := newSuggestRoot()
	parent := &cobra.Command{Use: "secret", Short: "s"}
	parent.AddCommand(&cobra.Command{Use: "frob", Short: "hidden one", Hidden: true, Run: func(*cobra.Command, []string) {}})
	root.AddCommand(parent)
	root.SetArgs([]string{"frob"})
	err := root.Execute()
	if got := errorMessage(root, err); strings.Contains(got, "Did you mean") {
		t.Errorf("hidden command suggested:\n%s", got)
	}
}

func TestUnknownCommandListsSeveralMatches(t *testing.T) {
	root := newSuggestRoot()
	// alpha's "stars" is one edit away: exact matches hide it.
	for name, sub := range map[string]string{"alpha": "stars", "beta": "star"} {
		p := &cobra.Command{Use: name, Short: name}
		p.AddCommand(&cobra.Command{Use: sub, Short: name + " " + sub, Run: func(*cobra.Command, []string) {}})
		root.AddCommand(p)
	}
	root.SetArgs([]string{"star"})
	msg := errorMessage(root, root.Execute())
	want := "unknown command \"star\" for \"aimux\"\n\nDid you mean one of these:" +
		"\n\taimux beta star  (beta star)\n\taimux sessions star  (Toggle star on a session)"
	if msg != want {
		t.Errorf("got:\n%q\nwant:\n%q", msg, want)
	}
}

// With no exact match, near matches are listed closest first.
func TestUnknownCommandOrdersNearMatchesByDistance(t *testing.T) {
	root := newSuggestRoot()
	p := &cobra.Command{Use: "alpha", Short: "a"}
	p.AddCommand(&cobra.Command{Use: "stars", Short: "alpha stars", Run: func(*cobra.Command, []string) {}})
	root.AddCommand(p)
	root.SetArgs([]string{"tar"}) // "star" is 1 edit away, "stars" 2
	msg := errorMessage(root, root.Execute())
	want := "unknown command \"tar\" for \"aimux\"\n\nDid you mean one of these:" +
		"\n\taimux sessions star  (Toggle star on a session)\n\taimux alpha stars  (alpha stars)"
	if msg != want {
		t.Errorf("got:\n%q\nwant:\n%q", msg, want)
	}
}

// Without a cobra run the root's distance is unset; the cobra default (2) applies.
func TestErrorMessageDefaultDistance(t *testing.T) {
	root := newSuggestRoot()
	if got := errorMessage(root, errString(`unknown command "stra" for "aimux"`)); !strings.Contains(got, "aimux sessions star") {
		t.Errorf("typo within distance 2 not suggested: %q", got)
	}
	if got := errorMessage(root, errString(`unknown command "zzzz" for "aimux"`)); strings.Contains(got, "Did you mean") {
		t.Errorf("unrelated word suggested: %q", got)
	}
}

func TestUnknownCommandMatchesAliasIgnoringCase(t *testing.T) {
	root := newSuggestRoot()
	p := &cobra.Command{Use: "notes", Short: "n"}
	p.AddCommand(&cobra.Command{Use: "favorite", Aliases: []string{"fav"}, Short: "Mark a favorite", Run: func(*cobra.Command, []string) {}})
	root.AddCommand(p)
	root.SetArgs([]string{"FAV"})
	if got := errorMessage(root, root.Execute()); !strings.HasSuffix(got, "Did you mean: aimux notes favorite  (Mark a favorite)") {
		t.Errorf("alias match missing: %q", got)
	}
}

func TestUnknownCommandCapsSuggestions(t *testing.T) {
	root := &cobra.Command{Use: "aimux", RunE: func(*cobra.Command, []string) error { return nil }, SilenceUsage: true, SilenceErrors: true}
	for _, name := range []string{"a1", "a2", "a3", "a4", "a5", "a6"} {
		p := &cobra.Command{Use: name, Short: name}
		p.AddCommand(&cobra.Command{Use: "star", Short: "s", Run: func(*cobra.Command, []string) {}})
		root.AddCommand(p)
	}
	root.SetArgs([]string{"star"})
	got := errorMessage(root, root.Execute())
	if n := strings.Count(got, "\n\taimux "); n != 5 {
		t.Errorf("listed %d suggestions, want 5:\n%s", n, got)
	}
	if strings.Contains(got, "aimux a6 star") {
		t.Errorf("sixth match should be cut:\n%s", got)
	}
}

func TestErrorMessageRespectsDisableSuggestions(t *testing.T) {
	root := newSuggestRoot()
	root.DisableSuggestions = true
	root.SetArgs([]string{"star"})
	if got, want := errorMessage(root, root.Execute()), `unknown command "star" for "aimux"`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestErrorMessageLeavesOtherErrorsAlone(t *testing.T) {
	root := newSuggestRoot()
	// A nested unknown-command error, or any other error, passes through unchanged.
	for _, text := range []string{`unknown command "star" for "aimux sessions"`, "boom"} {
		if got := errorMessage(root, errString(text)); got != text {
			t.Errorf("errorMessage(%q) = %q, want unchanged", text, got)
		}
	}
}

func TestSessionsShortMentionsStar(t *testing.T) {
	if got, want := newSessionsCmd(nil, nil, nil).Short, "Browse, search and star past sessions"; got != want {
		t.Errorf("sessions Short = %q, want %q", got, want)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
