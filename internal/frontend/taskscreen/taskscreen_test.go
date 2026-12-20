package taskscreen

import (
	"errors"
	"fmt"
	"regexp"

	"strings"
	"testing"

	"github.com/mattn/go-runewidth"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/diff"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
)

// screenFixture is the owner's #348 as aimux tasks get reads it: three rounds of fix and review, the last asking
// for changes, then blocked.
func screenFixture() (controller.TaskDetail, []store.Review) {
	const id = "t-510a994e1bdec236"
	tk := task.Task{ID: id, Repo: "zanetworker/aimux", Issue: 348, Kind: "bug", Priority: "p2", Status: task.StatusBlocked,
		Prompt:      "System view: footer says Esc:back while an action preview is open",
		Description: "The footer says Esc:back while an action preview is open.\nEsc should cancel the preview, and the footer should say so."}
	var h []store.AttemptRecord
	var reviews []store.Review
	heads := []string{"87dfcc9b2a1c55aa", "880a0891bb11cc22", "e2cabbeb33dd44ee"}
	for i, head := range heads {
		h = append(h,
			store.AttemptRecord{ID: "f" + head[:4], Generation: 2*i + 1, Model: "vertex:claude-opus-5-5", Head: head, Step: store.StepFix,
				Session: "fix-" + head[:4], EndReason: store.EndBranchReady},
			store.AttemptRecord{ID: "r" + head[:4], Generation: 2*i + 2, Model: "codex:gpt-6.3-astra", Step: store.StepReview,
				Session: "rev-" + head[:4], EndReason: store.EndReviewed})
		reviews = append(reviews, store.Review{Attempt: "r" + head[:4], Head: head, TaskID: id, Round: i + 1, Model: "codex:gpt-6.3-astra",
			Verdict: store.VerdictChanges, Findings: []store.Finding{
				{Severity: "P1", File: "internal/frontend/tui/app.go", Line: 1689, Summary: "Moving Back() ahead of the agents filter reset also changes Esc on a System page with no action open."},
				{Severity: "P3", File: "internal/frontend/tui/render.go", Line: 337, Summary: "The label splits."},
			}})
	}
	branch := controller.TaskBranch{Name: "task/" + id, Worktree: "/wt/" + id, Exists: true, Tip: "e2cabbeb33dd44ee",
		Stat: diff.RangeStat{Commits: 3, Files: 3, Insertions: 119, Deletions: 13}}
	prices := map[string]controller.Price{}
	for _, head := range heads {
		prices["fix-"+head[:4]] = controller.Price{USD: 0.84, Priced: true}
		prices["rev-"+head[:4]] = controller.Price{USD: 0.20, Priced: true}
	}
	return controller.TaskView(tk, h, reviews, branch, prices), reviews
}

// aimux tasks get: the title and facts, the issue, why it needs the owner, the branch, a row per round with its
// cost, the last round's findings with the command that shows each file, how to read the change and what to do.
func TestWriteTaskDetail(t *testing.T) {
	v, reviews := screenFixture()
	var b strings.Builder
	if err := WriteDetail(&b, v, Options{Width: 100}); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	t.Log("\n" + got)
	order := []string{"System view: footer says", "zanetworker/aimux#348 · bug · p2 · needs you", "The issue", "Esc should cancel the preview",
		"Why", "round 3 still has 1 P0/P1 open", "Branch    task/t-510a994e1bdec236 · 3 commits on main · 3 files, +119 −13",
		"tip e2cabbeb33dd, the commit the last review read", "Worktree  /wt/t-510a994e1bdec236",
		"Rounds", "1  claude-opus-5-5 · 87dfcc9b · $0.84", "gpt-6.3-astra · $0.20 · changes requested: 1 P1, 1 P3", "Spent $3.12 over 6 sessions",
		"Findings of round 3", "P1  internal/frontend/tui/app.go:1689", "→ git diff origin/main...task/t-510a994e1bdec236 -- ':(top,literal)internal/frontend/tui/app.go'",
		"Every round's findings: aimux tasks get t-510a994e1bdec236 --rounds",
		"Read it", "The whole change", "What round 3 changed", "git diff 880a0891bb11cc22..e2cabbeb33dd44ee",
		"What you can do", "Put it back in its queue", "aimux tasks retry t-510a994e1bdec236", "aimux tasks drop t-510a994e1bdec236"}
	at := 0
	for _, want := range order {
		i := strings.Index(got[at:], want)
		if i < 0 {
			t.Fatalf("missing, or out of order: %q", want)
		}
		at += i + len(want)
	}
	if strings.Contains(got, "\x1b[") {
		t.Error("colour without a terminal")
	}
	for _, line := range strings.Split(got, "\n") {
		if w := runewidth.StringWidth(line); w > 100 && !strings.Contains(line, "→ ") {
			t.Errorf("line of %d columns at 100: %q", w, line)
		}
	}

	// Every round's findings with --rounds.
	b.Reset()
	_ = WriteDetail(&b, v, Options{Width: 100, AllRounds: true, Reviews: reviews})
	if strings.Count(b.String(), "Findings of round") != 3 || strings.Contains(b.String(), "--rounds") {
		t.Errorf("--rounds:\n%s", b.String())
	}

	// Colour on a terminal: the status, P1 red, places and commands cyan, the change's lines green and red.
	b.Reset()
	_ = WriteDetail(&b, v, Options{Width: 100, Color: true})
	for _, want := range []string{"\x1b[33mneeds you\x1b[0m", "\x1b[31mP1\x1b[0m", "\x1b[36minternal/frontend/tui/app.go:1689\x1b[0m",
		"\x1b[32m+119\x1b[0m", "\x1b[31m−13\x1b[0m", "\x1b[36maimux tasks retry t-510a994e1bdec236\x1b[0m", "\x1b[1mWhy\x1b[0m"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("coloured output lacks %q", want)
		}
	}

	// A command too long for its line goes under its label, whole; the home folder reads as ~.
	b.Reset()
	_ = WriteDetail(&b, v, Options{Width: 60, HomeDir: "/wt"})
	if !strings.Contains(b.String(), "  Finish it yourself, then retry for a review\n    cd ~/t-510a994e1bdec236\n") ||
		!strings.Contains(b.String(), "Worktree  ~/t-510a994e1bdec236") {
		t.Errorf("narrow: commands should go under their labels:\n%s", b.String())
	}

	if err := WriteDetail(failingWriter{}, v, Options{}); err == nil {
		t.Error("a failed write was not reported")
	}
}

// aimux tasks on a terminal: one line per task that fits the width (the title cut with …), the issue as #N when
// every task is in one repository; piped, the title whole.
func TestWriteTaskList(t *testing.T) {
	tasks := []task.Task{
		{ID: "t-510a994e1bdec236", Repo: "zanetworker/aimux", Issue: 348, Kind: "bug", Priority: "p2", Status: task.StatusBlocked,
			Prompt: "System view: footer says Esc:back while an action preview is open"},
		{ID: "t-0000000000000001", Repo: "zanetworker/aimux", Issue: 7, Kind: "chore", Priority: "p1", Status: task.StatusPending, Prompt: "Short"},
	}
	var b strings.Builder
	_ = WriteList(&b, tasks, nil, 72, false)
	want := `ID                  ISSUE  STATUS     PRI  KIND   TITLE
t-510a994e1bdec236  #348   needs you  p2   bug    System view: footer…
t-0000000000000001  #7     waiting    p1   chore  Short
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	_ = WriteList(&b, tasks, nil, 0, false)
	if !strings.Contains(b.String(), "while an action preview is open\n") {
		t.Errorf("piped output cut a title:\n%s", b.String())
	}
	// Tasks of more than one repository name it.
	tasks[1].Repo = "zanetworker/other"
	b.Reset()
	_ = WriteList(&b, tasks, nil, 0, false)
	if !strings.Contains(b.String(), "zanetworker/aimux#348") || !strings.Contains(b.String(), "zanetworker/other#7") {
		t.Errorf("two repositories:\n%s", b.String())
	}
	b.Reset()
	_ = WriteList(&b, tasks[:1], nil, 120, true)
	if !strings.Contains(b.String(), "\x1b[33mneeds you\x1b[0m  p2") {
		t.Errorf("coloured status misaligned or missing:\n%q", b.String())
	}
}

// A terminal too narrow for every column drops kind and priority first, so the title keeps room, and cuts the
// title to what is left; only when nothing is left is it printed whole. No line is wider than the terminal while the
// title has room, even where the ellipsis takes two columns.
func TestWriteTaskList_Narrow(t *testing.T) {
	tasks := []task.Task{
		{ID: "t-510a994e1bdec236", Repo: "zanetworker/aimux-long-name", Issue: 348, Kind: "bug", Priority: "p2", Status: task.StatusBlocked,
			Prompt: "System view: footer says Esc:back while an action preview is open"},
		{ID: "t-0000000000000001", Repo: "zanetworker/other", Issue: 7, Kind: "chore", Priority: "p1", Status: task.StatusInProgress, Prompt: "Short"},
	}
	var b strings.Builder
	if err := WriteList(&b, tasks, nil, 80, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "KIND") || !strings.Contains(b.String(), "TITLE") {
		t.Errorf("80 columns, long repository names: want kind and priority dropped:\n%s", b.String())
	}
	for _, line := range strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n") {
		if w := runewidth.StringWidth(line); w > 80 {
			t.Errorf("line of %d columns at 80:\n%s", w, line)
		}
	}
	b.Reset()
	_ = WriteList(&b, tasks, nil, 30, false)
	if !strings.Contains(b.String(), "while an action preview is open") {
		t.Errorf("30 columns: want the title whole rather than a sliver:\n%s", b.String())
	}
	defer func(was bool) { runewidth.DefaultCondition.EastAsianWidth = was }(runewidth.DefaultCondition.EastAsianWidth)
	runewidth.DefaultCondition.EastAsianWidth = true // … takes two columns
	b.Reset()
	_ = WriteList(&b, tasks[:1], nil, 70, false)
	for _, line := range strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n") {
		if w := runewidth.StringWidth(line); w > 70 {
			t.Errorf("a two-column ellipsis: line of %d columns at 70:\n%s", w, line)
		}
	}
	if err := WriteList(failingWriter{}, tasks, nil, 0, false); err == nil {
		t.Error("a failed write was not reported")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// A round whose fix ran before fixes recorded their commit says so instead of an empty column.
func TestWriteTaskDetail_NoCommitRecorded(t *testing.T) {
	v, _ := screenFixture()
	v.Rounds[0].Fix.Commit = ""
	var b strings.Builder
	_ = WriteDetail(&b, v, Options{Width: 100})
	if !strings.Contains(b.String(), "1  claude-opus-5-5 · no commit recorded · $0.84") {
		t.Errorf("got:\n%s", b.String())
	}
}

// The rounds line up on a terminal too, where colour codes take no columns; a fix that recorded no model says so.
func TestWriteTaskDetail_RoundsAlignWithColour(t *testing.T) {
	v, _ := screenFixture()
	v.Rounds[0].Fix.Commit, v.Rounds[0].Fix.Model = "", ""
	var b strings.Builder
	_ = WriteDetail(&b, v, Options{Width: 120, Color: true})
	plain := ansi.ReplaceAllString(b.String(), "")
	var at []int
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "changes requested") && strings.Contains(line, "gpt-6.3-astra") {
			at = append(at, strings.Index(line, "gpt-6.3-astra"))
		}
	}
	if len(at) != 3 || at[0] != at[1] || at[1] != at[2] {
		t.Errorf("review column at %v, want one column:\n%s", at, plain)
	}
	if !strings.Contains(plain, "1  model not recorded · no commit recorded") {
		t.Errorf("got:\n%s", plain)
	}
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// Text from the issue, the reviewer and the runner cannot move the cursor or clear the screen; a branch whose
// change could not be read says so instead of an empty change.
func TestWriteTaskDetail_OutsideTextAndUnknownStats(t *testing.T) {
	v, _ := screenFixture()
	v.Why = "Blocked: \x1b[2Jcleared"
	v.Task.Description = "issue \x1b]0;title\x07 text"
	v.Open[0].Summary = "finding \x1b[31mred"
	v.Branch.StatErr = errors.New("no origin/main")
	var b strings.Builder
	_ = WriteDetail(&b, v, Options{Width: 100})
	if strings.ContainsRune(b.String(), '\x1b') || strings.ContainsRune(b.String(), '\x07') {
		t.Errorf("control characters reached the terminal: %q", b.String())
	}
	if !strings.Contains(b.String(), "what it changes is unknown here") || strings.Contains(b.String(), "0 commits") {
		t.Errorf("unknown stats:\n%s", b.String())
	}
}

// The issue's first four lines show; a fifth brings the command for the rest, for an issue that has a number.
func TestWriteDetail_TheIssueIsCutAtFourLines(t *testing.T) {
	v, _ := screenFixture()
	render := func(lines, issue int) string {
		t.Helper()
		d := v
		parts := make([]string, lines)
		for i := range parts {
			parts[i] = fmt.Sprintf("line%d", i+1)
		}
		d.Task.Description, d.Task.Issue = strings.Join(parts, "\n"), issue
		var b strings.Builder
		_ = WriteDetail(&b, d, Options{Width: 100})
		return b.String()
	}
	if out := render(4, 348); !strings.Contains(out, "line4") || strings.Contains(out, "the rest") {
		t.Errorf("four lines: all shown, no hint:\n%s", out)
	}
	out := render(5, 348)
	if !strings.Contains(out, "line4") || strings.Contains(out, "line5") || !strings.Contains(out, "(the rest: gh issue view 348 -R zanetworker/aimux)") {
		t.Errorf("five lines: four shown and the hint:\n%s", out)
	}
	if out := render(5, 0); strings.Contains(out, "the rest") {
		t.Errorf("an issue with no number has no command for the rest:\n%s", out)
	}
}

// Piped (width 0), text is never wrapped; on a narrow terminal it wraps at no fewer than minTitle columns.
func TestWriteDetail_Wrapping(t *testing.T) {
	v, _ := screenFixture()
	v.Why = strings.Repeat("word ", 40)
	var piped strings.Builder
	_ = WriteDetail(&piped, v, Options{})
	if !strings.Contains(piped.String(), strings.TrimSpace(v.Why)) {
		t.Errorf("piped output wrapped the why:\n%s", piped.String())
	}
	var narrow strings.Builder
	_ = WriteDetail(&narrow, v, Options{Width: 10})
	widest := 0
	for _, line := range strings.Split(narrow.String(), "\n") {
		if !strings.HasPrefix(line, "  word") {
			continue
		}
		if len(line) > 2+minTitle {
			t.Errorf("a why line at width 10 is %d columns, over %d: %q", len(line), 2+minTitle, line)
		}
		widest = max(widest, len(line))
	}
	if widest < 2+minTitle-4 { // "word" lines fill to within one word of minTitle
		t.Errorf("at width 10 the why wrapped narrower than minTitle: widest line %d columns", widest)
	}
}

// The branch line: what it changes on main, and whether it moved since the commit its last review read.
func TestWriteDetail_TheBranch(t *testing.T) {
	v, _ := screenFixture()
	v.Branch.Exists, v.Branch.Tip, v.Reviewed = true, "bbbbbbbbbbbbbbbb", "aaaaaaaaaaaaaaaa"
	v.Branch.Stat.Commits, v.Branch.Stat.Files, v.Branch.Stat.Insertions, v.Branch.Stat.Deletions = 2, 1, 5, 3
	var b strings.Builder
	_ = WriteDetail(&b, v, Options{Width: 120})
	out := b.String()
	for _, want := range []string{"2 commits on main · 1 file, +5 −3", "tip bbbbbbbbbbbb, moved since the last review read aaaaaaaaaaaa"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	v.Reviewed = v.Branch.Tip
	b.Reset()
	_ = WriteDetail(&b, v, Options{Width: 120})
	if !strings.Contains(b.String(), "tip bbbbbbbbbbbb, the commit the last review read") {
		t.Errorf("at the reviewed commit:\n%s", b.String())
	}
}
