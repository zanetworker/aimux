package controller

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// diffRig is a clone whose task branch changes a.go and adds b.go, reviewed at its tip with three findings: one on a
// line the change shows, one on a line it does not, one on a file it does not change.
type diffRig struct {
	home, clone, id string
	place           TaskPlace
	git             func(args ...string) string
}

func newDiffRig(t *testing.T) diffRig {
	t.Helper()
	ctx := context.Background()
	g := diffRig{home: t.TempDir(), clone: filepath.Join(t.TempDir(), "aimux")}
	g.place = TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"}
	if err := os.MkdirAll(g.clone, 0o700); err != nil {
		t.Fatal(err)
	}
	g.git = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
		cmd.Dir, cmd.Env = g.clone, worktree.CleanGitEnv(os.Environ())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(g.clone, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g.git("init", "-q", "-b", "main")
	g.git("config", "user.email", "t@example.com")
	g.git("config", "user.name", "t")
	write("a.go", "one\ntwo\nthree\nfour\n")
	g.git("add", ".")
	g.git("commit", "-qm", "base")
	g.git("update-ref", "refs/remotes/origin/main", "HEAD")

	dir, _ := TaskPaths(g.home, g.clone)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	tk, _ := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 1, Title: "t", Kind: task.KindBug, Priority: task.P1})
	g.id = tk.ID
	g.git("checkout", "-q", "-b", "task/"+tk.ID)
	write("a.go", "one\ntwo\nTHREE\nfour\n")
	write("b.go", "new\n")
	g.git("add", ".")
	g.git("commit", "-qm", "fix")
	tip := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "main")
	n := store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "s", Model: "m"}
	_, a, _ := st.ClaimNext(ctx, n)
	_ = st.EndFix(ctx, a.ID, a.Generation, tip)
	n.Step = store.StepReview
	_, r, _ := st.ClaimNext(ctx, n)
	findings := []store.Finding{
		{Severity: "P1", File: "a.go", Line: 3, Summary: "THREE should stay lower case"},
		{Severity: "P2", File: "a.go", Line: 40, Summary: "a line the change does not show"},
		{Severity: "P3", File: "c.go", Line: 1, Summary: "a file the change does not touch"},
		{Severity: "P2", Summary: "no file at all"},
	}
	if _, err := st.EndReview(ctx, r.ID, r.Generation, tip, findings); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestReadTaskDiff(t *testing.T) {
	g := newDiffRig(t)
	ctx := context.Background()
	d, err := ReadTaskDiff(ctx, g.home, g.place, g.id)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Placed || d.Head != g.git("rev-parse", "task/"+g.id) || d.Base != g.git("rev-parse", "main") {
		t.Fatalf("diff = %+v", d)
	}
	if len(d.Files) != 2 || d.Files[0].Path != "a.go" || len(d.Files[0].Findings) != 2 || d.Files[1].Path != "b.go" || len(d.Files[1].Findings) != 0 {
		t.Fatalf("files = %+v", d.Files)
	}
	if len(d.Unplaced) != 2 {
		t.Errorf("findings on no file of the change = %+v, want the c.go one and the one with no file", d.Unplaced)
	}

	// The branch moves on: the findings were about another commit, so none is placed, and it says why.
	g.git("checkout", "-q", "task/"+g.id)
	if err := os.WriteFile(filepath.Join(g.clone, "a.go"), []byte("zero\none\ntwo\nTHREE\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.git("commit", "-qam", "more")
	g.git("checkout", "-q", "main")
	d, err = ReadTaskDiff(ctx, g.home, g.place, g.id)
	if err != nil || d.Placed || !strings.Contains(d.Note, "moved since") || len(d.Unplaced) != 4 {
		t.Errorf("a moved branch: placed %v, note %q, unplaced %d, %v", d.Placed, d.Note, len(d.Unplaced), err)
	}

	if _, err := ReadTaskDiff(ctx, g.home, TaskPlace{}, g.id); err == nil || !strings.Contains(err.Error(), "clone") {
		t.Errorf("outside a clone of the task's repository: %v", err)
	}
	if _, err := ReadTaskDiff(ctx, g.home, g.place, "t-nope"); err == nil {
		t.Error("an unknown task had a diff")
	}
}

func TestReadTaskFilePatch(t *testing.T) {
	g := newDiffRig(t)
	ctx := context.Background()
	d, err := ReadTaskDiff(ctx, g.home, g.place, g.id)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ReadTaskFilePatch(ctx, g.place, d, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	marked := 0
	for _, l := range p.Lines {
		if len(l.Findings) > 0 {
			marked++
			if l.Text != "+THREE" || l.Findings[0].Line != 3 {
				t.Errorf("a finding on %q (new line %d)", l.Text, l.New)
			}
		}
	}
	if marked != 1 || len(p.Unplaced) != 1 || p.Unplaced[0].Line != 40 {
		t.Errorf("marked %d lines, unplaced %+v", marked, p.Unplaced)
	}
	if _, err := ReadTaskFilePatch(ctx, g.place, d, "not-in-the-change.go"); err == nil {
		t.Error("a file the change does not have was read")
	}
}

// PlaceFindings puts a finding on the line of the new file it names; a line the patch does not show is unplaced,
// never moved to a line near it.
func TestPlaceFindings(t *testing.T) {
	lines := []PatchFindingLine{{Text: "@@ -1,2 +1,2 @@"}, {Text: " a", New: 1}, {Text: "-b"}, {Text: "+B", New: 2}}
	fs := []TaskFinding{{Finding: store.Finding{Severity: "P1", File: "x", Line: 2}}, {Finding: store.Finding{Severity: "P2", File: "x", Line: 3}}, {Finding: store.Finding{Severity: "P3", File: "x"}}}
	placed, unplaced := PlaceFindings(lines, fs)
	if len(placed[3].Findings) != 1 || placed[3].Findings[0].Severity != "P1" || len(placed[1].Findings) != 0 {
		t.Errorf("placed = %+v", placed)
	}
	if len(unplaced) != 2 {
		t.Errorf("unplaced = %+v, want the line 3 one and the one with no line", unplaced)
	}
}

// A finding on the patch's very first line is placed there, like any other.
func TestPlaceFindings_TheFirstLine(t *testing.T) {
	lines := []PatchFindingLine{{Text: "+first", New: 1}, {Text: "+second", New: 2}}
	placed, unplaced := PlaceFindings(lines, []TaskFinding{{Finding: store.Finding{Severity: "P1", File: "x", Line: 1}}})
	if len(placed[0].Findings) != 1 || len(unplaced) != 0 {
		t.Errorf("placed %+v, unplaced %+v", placed, unplaced)
	}
}

// A file the change does not have is not found, so the dashboard answers 404, not a server error.
func TestReadTaskFilePatch_AFileNotInTheChangeIsNotFound(t *testing.T) {
	g := newDiffRig(t)
	d, err := ReadTaskDiff(context.Background(), g.home, g.place, g.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTaskFilePatch(context.Background(), g.place, d, "nope.go"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want store.ErrNotFound", err)
	}
}

// ReadTaskRoundDiff: what the last fix changed since the review before it read the branch, with that review's
// findings listed apart (they are about the commit before it, so their lines are not this diff's).
func TestReadTaskRoundDiff(t *testing.T) {
	g := newDiffRig(t)
	ctx := context.Background()
	if _, err := ReadTaskRoundDiff(ctx, g.home, g.place, g.id); err == nil || !strings.Contains(err.Error(), "no fix since") {
		t.Errorf("no fix since the review: %v", err)
	}
	reviewed := g.git("rev-parse", "task/"+g.id)
	g.git("checkout", "-q", "task/"+g.id)
	if err := os.WriteFile(filepath.Join(g.clone, "a.go"), []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.git("commit", "-qam", "answer the review")
	tip := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "main")
	dir, _ := TaskPaths(g.home, g.clone)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, a, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "s2", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.EndFix(ctx, a.ID, a.Generation, tip)
	_ = st.Close()

	d, err := ReadTaskRoundDiff(ctx, g.home, g.place, g.id)
	if err != nil {
		t.Fatal(err)
	}
	if d.Base != reviewed || d.Head != tip || d.Round != 2 || len(d.Files) != 1 || d.Files[0].Path != "a.go" {
		t.Fatalf("round diff = %+v", d)
	}
	if d.Placed || len(d.Unplaced) != 4 || !strings.Contains(d.Note, "round 1") {
		t.Errorf("the review's findings: placed %v, unplaced %d, note %q", d.Placed, len(d.Unplaced), d.Note)
	}
	// The round's file reads like any other.
	if p, err := ReadTaskFilePatch(ctx, g.place, d, "a.go"); err != nil || len(p.Lines) == 0 {
		t.Errorf("a file of the round: %+v, %v", p, err)
	}
	// The round's own review approves it with nothing found: the round still lists the findings it answered.
	if st, err = store.Open(dir); err != nil {
		t.Fatal(err)
	}
	_, r, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "s3", Model: "m", Step: store.StepReview})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EndReview(ctx, r.ID, r.Generation, tip, nil); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	d, err = ReadTaskRoundDiff(ctx, g.home, g.place, g.id)
	if err != nil || len(d.Unplaced) != 4 || !strings.Contains(d.Note, "round 1") || d.Unplaced[0].Summary != "THREE should stay lower case" {
		t.Errorf("after the round's review: unplaced %+v, note %q, %v", d.Unplaced, d.Note, err)
	}
}

// The note names the round whose findings the fix answers, and there is none when that review found nothing.
func TestAnsweredNote(t *testing.T) {
	if got := answeredNote(3, 0); got != "" {
		t.Errorf("no findings: %q", got)
	}
	if got := answeredNote(3, 2); !strings.HasPrefix(got, "round 3's findings, which this fix answers") {
		t.Errorf("two findings: %q", got)
	}
}
