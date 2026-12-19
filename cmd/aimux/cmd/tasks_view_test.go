package cmd

import (
	"errors"

	"github.com/mattn/go-runewidth"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
)

// aimux tasks get on a terminal: the title on its own line, the task's facts under it, a block per round with
// each finding's severity and place on one line and its text wrapped under them, and what to do next. A round
// from before reviews recorded their commit names none (no empty "of").
func TestWriteTaskDetail(t *testing.T) {
	tk := task.Task{ID: "t-510a994e1bdec236", Repo: "zanetworker/aimux", Issue: 348, Kind: "bug", Priority: "p2",
		Prompt: "System view: footer says Esc:back while an action preview is open", Status: task.StatusBlocked}
	reviews := []store.Review{
		{Round: 1, Model: "codex:gpt-6.3-astra", Verdict: "changes", Findings: []store.Finding{
			{Severity: "P1", File: "internal/frontend/tui/render.go", Line: 336, Summary: "The new hint is wrong when an agent filter is active, so Esc clears the filter first."},
		}},
		{Round: 2, Model: "codex:gpt-6.3-astra", Verdict: "approve", Head: "87dfcc9b2a1c55aa00ff"},
	}
	var b strings.Builder
	if err := writeTaskDetail(&b, tk, reviews, 60, false); err != nil {
		t.Fatal(err)
	}
	want := `System view: footer says Esc:back while an action preview is
open
zanetworker/aimux#348 · bug · p2 · needs you

Round 1 · codex:gpt-6.3-astra · changes requested
  P1  internal/frontend/tui/render.go:336
      The new hint is wrong when an agent filter is active,
      so Esc clears the filter first.

Round 2 · codex:gpt-6.3-astra · approved · commit 87dfcc9b2a1c
  No findings.

Needs you: read its branch task/t-510a994e1bdec236, then put
it back in its queue:
  aimux tasks retry t-510a994e1bdec236
`
	if got := b.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// No reviews, and piped (width 0): nothing is wrapped.
	b.Reset()
	tk.Status = task.StatusPending
	_ = writeTaskDetail(&b, tk, nil, 0, false)
	want = `System view: footer says Esc:back while an action preview is open
zanetworker/aimux#348 · bug · p2 · waiting

No reviews yet.

Waiting for a fix. Run from a checkout of zanetworker/aimux, aimux tasks start runs the most urgent waiting fix there, which may be another task's:
  aimux tasks start
`
	if got := b.String(); got != want {
		t.Errorf("no reviews, piped:\n%s\nwant:\n%s", got, want)
	}

	// A write that fails is the error.
	if err := writeTaskDetail(failingWriter{}, tk, nil, 0, false); err == nil {
		t.Error("a failed write was not reported")
	}

	// Colour on a terminal: a P0 or P1 in red, the status of a task that needs you in yellow.
	b.Reset()
	tk.Status = task.StatusBlocked
	_ = writeTaskDetail(&b, tk, reviews[:1], 80, true)
	for _, want := range []string{"\x1b[31mP1\x1b[0m", "\x1b[33mneeds you\x1b[0m", "\x1b[1mSystem view"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("coloured output lacks %q:\n%q", want, b.String())
		}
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
	_ = writeTaskList(&b, tasks, 72, false)
	want := `ID                  ISSUE  STATUS     PRI  KIND   TITLE
t-510a994e1bdec236  #348   needs you  p2   bug    System view: footer…
t-0000000000000001  #7     waiting    p1   chore  Short
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	_ = writeTaskList(&b, tasks, 0, false)
	if !strings.Contains(b.String(), "while an action preview is open\n") {
		t.Errorf("piped output cut a title:\n%s", b.String())
	}
	// Tasks of more than one repository name it.
	tasks[1].Repo = "zanetworker/other"
	b.Reset()
	_ = writeTaskList(&b, tasks, 0, false)
	if !strings.Contains(b.String(), "zanetworker/aimux#348") || !strings.Contains(b.String(), "zanetworker/other#7") {
		t.Errorf("two repositories:\n%s", b.String())
	}
	b.Reset()
	_ = writeTaskList(&b, tasks[:1], 120, true)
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
	if err := writeTaskList(&b, tasks, 80, false); err != nil {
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
	_ = writeTaskList(&b, tasks, 30, false)
	if !strings.Contains(b.String(), "while an action preview is open") {
		t.Errorf("30 columns: want the title whole rather than a sliver:\n%s", b.String())
	}
	defer func(was bool) { runewidth.DefaultCondition.EastAsianWidth = was }(runewidth.DefaultCondition.EastAsianWidth)
	runewidth.DefaultCondition.EastAsianWidth = true // … takes two columns
	b.Reset()
	_ = writeTaskList(&b, tasks[:1], 70, false)
	for _, line := range strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n") {
		if w := runewidth.StringWidth(line); w > 70 {
			t.Errorf("a two-column ellipsis: line of %d columns at 70:\n%s", w, line)
		}
	}
	if err := writeTaskList(failingWriter{}, tasks, 0, false); err == nil {
		t.Error("a failed write was not reported")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
