package cmd

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// The fix page in the terminal: the counts, the past fixes (newest first, then how many more), the notes with the
// ones no draft carried marked, and the open fix's status, target, text and reason. No test runs a cobra command.
func TestWriteFixPage(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	open := evals.Fix{FixID: "f-1", Status: evals.StatusProposed, At: now.Add(-time.Hour),
		Target: evals.Target{Type: "hook", Path: "/h/.claude/hooks/verify.py"}, Text: "check claims", Why: "13 projects"}
	page := controller.FixPage{Type: "dont_overstate", Label: "dont_overstate", Kept: 4, Unreviewed: 39, Projects: 13, Now: now,
		Past: []controller.PastFix{{At: now.Add(-14 * 24 * time.Hour), TargetType: "skill", Path: "/m/writing-foundations/SKILL.md", Since: 30},
			{At: now.Add(-30 * 24 * time.Hour), TargetType: "skill", Path: "/m/humanizer/SKILL.md", Since: 41}},
		Notes:     []evals.Note{{NoteID: "n-1", Text: "a hook", At: now}, {NoteID: "n-2", Text: "every project", At: now}},
		Uncarried: []evals.Note{{NoteID: "n-2", Text: "every project", At: now}}, Open: &open}
	var b bytes.Buffer
	if err := writeFixPage(&b, page, false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"dont_overstate · 4 kept · 39 not reviewed · 13 projects", "skill  writing-foundations  30 since",
		"skill  humanizer  41 since", "every project  (new)", "proposed · hook · /h/.claude/hooks/verify.py", "check claims", "why: 13 projects", "f-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "a hook  (new)") {
		t.Errorf("a carried note is marked new:\n%s", out)
	}
	b.Reset()
	if err := writeFixPage(&b, page, true); err != nil || !strings.Contains(b.String(), `"kept": 4`) {
		t.Errorf("json: %v\n%s", err, b.String())
	}
	b.Reset()
	page.Open, page.Past = nil, nil
	_ = writeFixPage(&b, page, false)
	if !strings.Contains(b.String(), "No open proposal") || !strings.Contains(b.String(), "none applied") {
		t.Errorf("empty page:\n%s", b.String())
	}
}

// Marking applied needs exactly one of a commit or what changed; --at is RFC 3339 and defaults to now.
func TestAppliedFlags(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if _, _, err := appliedFlags("", "", "", now); err == nil {
		t.Error("neither flag was accepted")
	}
	if _, _, err := appliedFlags("abc1234", "x", "", now); err == nil {
		t.Error("both flags were accepted")
	}
	if _, _, err := appliedFlags("", "x", "yesterday", now); err == nil {
		t.Error("a bad --at was accepted")
	}
	a, commit, err := appliedFlags("abc1234", "", "", now)
	if err != nil || commit == nil || *commit != "abc1234" || !a.At.Equal(now) || a.What != "" {
		t.Errorf("commit: %+v %v %v", a, commit, err)
	}
	a, commit, err = appliedFlags("", "added the rule", "2026-12-20T09:00:00Z", now)
	if err != nil || commit != nil || a.What != "added the rule" || a.At.Hour() != 9 {
		t.Errorf("what: %+v %v %v", a, commit, err)
	}
}

// Approving covers everything on the page: further changes and a hook's spec are shown with the primary change.
func TestWriteFixPage_ShowsEveryChange(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	open := evals.Fix{FixID: "f-1", Status: evals.StatusProposed, At: now, Target: evals.Target{Type: "hook", Path: "/h/hooks/verify.py"},
		Text: "check claims", Why: "w", Hook: &evals.Hook{Trigger: "PreToolUse Write", Condition: "a claim with no source", FalsePositives: "quotes"},
		Changes: []evals.Change{{Target: evals.Target{Type: "rule", Path: "/h/settings.json"}, Text: "register the hook"}}}
	var b bytes.Buffer
	_ = writeFixPage(&b, controller.FixPage{Label: "t", Now: now, Open: &open}, false)
	for _, want := range []string{"trigger: PreToolUse Write", "checks: a claim with no source", "false positives: quotes",
		"also: rule · /h/settings.json", "register the hook"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q:\n%s", want, b.String())
		}
	}
	b.Reset()
	_ = writeFixPage(&b, controller.FixPage{Label: "t", Now: now}, false)
	if strings.Contains(b.String(), "aimux evals propose") || !strings.Contains(b.String(), "No open proposal.") {
		t.Errorf("the empty page points at a command that does not exist yet:\n%s", b.String())
	}
	// Line breaks in a proposal's text are kept, each line indented under its change.
	open.Text, open.Changes[0].Text = "first line\nsecond line", "a\nb"
	b.Reset()
	_ = writeFixPage(&b, controller.FixPage{Label: "t", Now: now, Open: &open}, false)
	for _, want := range []string{"  first line\n  second line\n", "    a\n    b\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("line breaks lost, missing %q:\n%s", want, b.String())
		}
	}
}

// The unreadable-lines warning shows only when some lines could not be read; NOTES says none only when there are none.
func TestWriteFixPage_Unreadable_AndNoNotes(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	_ = writeFixPage(&b, controller.FixPage{Label: "t", Now: now, Unreadable: 1}, false)
	if !strings.Contains(b.String(), "1 lines could not be read") || !strings.Contains(b.String(), "NOTES\n  none\n") {
		t.Errorf("one unreadable, no notes:\n%s", b.String())
	}
	b.Reset()
	_ = writeFixPage(&b, controller.FixPage{Label: "t", Now: now, Notes: []evals.Note{{NoteID: "n", Text: "x", At: now}}}, false)
	if strings.Contains(b.String(), "could not be read") || strings.Contains(b.String(), "NOTES\n  none\n") {
		t.Errorf("none unreadable, one note:\n%s", b.String())
	}
}

// A proposal is printed with everything approval covers and the commands to act on it; a decline with the model's
// words and what to do next.
func TestWriteProposeResult(t *testing.T) {
	f := evals.Fix{FixID: "f-1", Target: evals.Target{Type: "hook", Path: "/h/.claude/hooks/claims.py"}, Text: "check claims",
		Hook: &evals.Hook{Trigger: "Stop", Condition: "a claim with no source", FalsePositives: "quotes"}, Why: "13 projects", Supersedes: "f-0"}
	var b bytes.Buffer
	if err := writeProposeResult(&b, "dont_overstate", controller.ProposeResult{Fix: &f}, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Proposed for dont_overstate (f-1), replacing f-0", "hook · /h/.claude/hooks/claims.py", "check claims",
		"trigger: Stop", "why: 13 projects", "aimux evals fix approve f-1", "aimux evals note dont_overstate"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q:\n%s", want, b.String())
		}
	}
	b.Reset()
	_ = writeProposeResult(&b, "dont_overstate", controller.ProposeResult{Declined: "need more projects"}, false)
	if !strings.Contains(b.String(), "No proposal: need more projects") || !strings.Contains(b.String(), "aimux evals note") {
		t.Errorf("decline:\n%s", b.String())
	}
	b.Reset()
	_ = writeProposeResult(&b, "dont_overstate", controller.ProposeResult{Fix: &f}, true)
	if !strings.Contains(b.String(), `"fix_id": "f-1"`) {
		t.Errorf("json:\n%s", b.String())
	}
}

// The setup roots come from the harnesses: Claude Code's ~/.claude is among them.
func TestSetupRoots(t *testing.T) {
	home := t.TempDir()
	if roots := setupRoots(home); !slices.Contains(roots, filepath.Join(home, ".claude")) {
		t.Errorf("roots %v lack ~/.claude", roots)
	}
}

// The brief command is registered under evals fix.
func TestEvalsFixBriefRegistered(t *testing.T) {
	for _, c := range newEvalsFixCmd().Commands() {
		if c.Name() == "brief" {
			return
		}
	}
	t.Error("aimux evals fix brief is not registered")
}
