package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/zanetworker/aimux/internal/diff"
	"github.com/zanetworker/aimux/internal/task/store"
)

// maxPatch is the most of one file's patch read for a task's diff; a bigger one is cut at a line, and says so.
const maxPatch = 512 << 10

// TaskDiff is what a task's branch changes, as the owner reads it with the review's findings: from Base (where the
// branch left origin/main) to Head (the branch's tip), file by file with each file's open findings. The findings
// are placed on lines only when Head is the commit their review read (Placed); otherwise Note says why, and every
// finding is in Unplaced, as are those on no file of the change.
type TaskDiff struct {
	ID       string         `json:"id"`
	Round    int            `json:"round,omitempty"` // a round's change (ReadTaskRoundDiff), not the whole branch
	Base     string         `json:"base"`
	Head     string         `json:"head"`
	Placed   bool           `json:"placed"`
	Note     string         `json:"note,omitempty"`
	Files    []TaskDiffFile `json:"files"`
	Unplaced []TaskFinding  `json:"unplaced"`
}

// TaskDiffFile is one file of a task's change and the open findings on it (when they are placed).
type TaskDiffFile struct {
	Path     string        `json:"path"`
	Status   string        `json:"status"`
	Findings []TaskFinding `json:"findings"`
}

// errNoTaskClone is a diff asked for outside a clone of the task's repository, where its branch is not.
var errNoTaskClone = errors.New("the task's branch is read in a clone of its repository: run aimux there")

// ReadTaskDiff reads task id's change from the clone place names, with the last review's open findings.
func ReadTaskDiff(ctx context.Context, home string, place TaskPlace, id string) (TaskDiff, error) {
	v, err := ReadTaskScreenAt(ctx, home, place, id, false)
	if err != nil {
		return TaskDiff{}, err
	}
	clone := place.of(v.Task)
	if clone == "" {
		return TaskDiff{}, errNoTaskClone
	}
	if !v.Branch.Exists {
		return TaskDiff{}, fmt.Errorf("the branch %s is not in this clone", v.Branch.Name)
	}
	d := TaskDiff{ID: id, Head: v.Branch.Tip}
	if d.Base, err = taskGit(ctx, clone, "merge-base", "refs/remotes/origin/main", d.Head); err != nil {
		return TaskDiff{}, fmt.Errorf("where %s left origin/main is unknown here (no origin/main?): %w", v.Branch.Name, err)
	}
	files, err := diff.FilesRange(clone, d.Base, d.Head)
	if err != nil {
		return TaskDiff{}, err
	}
	d.Placed = v.Reviewed != "" && v.Reviewed == d.Head
	switch {
	case len(v.Open) == 0:
	case v.Reviewed == "":
		d.Note = "the review that found these recorded no commit, so they are listed, not placed"
	case !d.Placed:
		d.Note = "the branch moved since the review read " + short(v.Reviewed) + ", so its findings are listed, not placed"
	}
	for _, f := range files {
		d.Files = append(d.Files, TaskDiffFile{Path: f.Path, Status: f.Status})
	}
	for _, f := range v.Open {
		i := slices.IndexFunc(d.Files, func(x TaskDiffFile) bool { return x.Path == f.File })
		if !d.Placed || i < 0 {
			d.Unplaced = append(d.Unplaced, f)
			continue
		}
		d.Files[i].Findings = append(d.Files[i].Findings, f)
	}
	return d, nil
}

// ReadTaskRoundDiff reads what task id's last fix changed since the review before it read the branch: from the
// commit that review read to the fix's commit. That review's findings are about the commit before, so their lines
// are not this diff's: they are listed apart, as what the round answers.
func ReadTaskRoundDiff(ctx context.Context, home string, place TaskPlace, id string) (TaskDiff, error) {
	v, err := ReadTaskScreenAt(ctx, home, place, id, false)
	if err != nil {
		return TaskDiff{}, err
	}
	clone := place.of(v.Task)
	if clone == "" {
		return TaskDiff{}, errNoTaskClone
	}
	n := len(v.Rounds)
	if n < 2 {
		return TaskDiff{}, errors.New("there has been no fix since a review read the branch, so there is no round to show; d shows the whole change")
	}
	last, before := v.Rounds[n-1], v.Rounds[n-2]
	if before.Read == "" || last.Fix.Commit == "" {
		return TaskDiff{}, fmt.Errorf("round %d's review or round %d's fix recorded no commit, so what the round changed is not known; d shows the whole change", before.N, last.N)
	}
	d := TaskDiff{ID: id, Round: last.N, Base: before.Read, Head: last.Fix.Commit}
	// The findings the round answers are the review before it's, whatever the round's own review found since.
	answered, err := roundFindings(ctx, home, id, before.N)
	if err != nil {
		return TaskDiff{}, err
	}
	d.Unplaced = answered
	files, err := diff.FilesRange(clone, d.Base, d.Head)
	if err != nil {
		return TaskDiff{}, err
	}
	for _, f := range files {
		d.Files = append(d.Files, TaskDiffFile{Path: f.Path, Status: f.Status})
	}
	d.Note = answeredNote(before.N, len(answered))
	return d, nil
}

// answeredNote says why a round's findings are listed apart: they are round n's, about the commit before the fix.
// None when that review found nothing.
func answeredNote(n, findings int) string {
	if findings == 0 {
		return ""
	}
	return fmt.Sprintf("round %d's findings, which this fix answers, are about the commit before it: listed apart", n)
}

// roundFindings are the findings of task id's review of round n, from the store under home.
func roundFindings(ctx context.Context, home, id string, n int) ([]TaskFinding, error) {
	st, ok, err := openTasks(home)
	if err != nil || !ok {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	reviews, err := st.Reviews(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []TaskFinding
	for _, r := range reviews {
		if r.Round != n {
			continue
		}
		for _, f := range r.Findings {
			out = append(out, TaskFinding{Finding: f})
		}
	}
	return out, nil
}

// PatchFindingLine is one line of a file's patch, with the findings on it.
type PatchFindingLine struct {
	Text     string        `json:"text"`
	New      int           `json:"new"` // the line in the new file; 0 for a removed line or a header
	Findings []TaskFinding `json:"findings,omitempty"`
}

// TaskFilePatch is one file of a task's change, its lines with the findings placed on them; Unplaced holds that
// file's findings on lines the patch does not show, and Cut says the patch was too big to read whole.
type TaskFilePatch struct {
	Path     string             `json:"path"`
	Lines    []PatchFindingLine `json:"lines"`
	Unplaced []TaskFinding      `json:"unplaced"`
	Cut      bool               `json:"cut"`
}

// ReadTaskFilePatch reads file's patch in d (ReadTaskDiff) from the clone place names, with its findings placed.
func ReadTaskFilePatch(ctx context.Context, place TaskPlace, d TaskDiff, file string) (TaskFilePatch, error) {
	i := slices.IndexFunc(d.Files, func(x TaskDiffFile) bool { return x.Path == file })
	if i < 0 {
		return TaskFilePatch{}, fmt.Errorf("%w: %s is not a file the task's branch changes", store.ErrNotFound, file)
	}
	if place.Clone == "" {
		return TaskFilePatch{}, errNoTaskClone
	}
	raw, cut, err := diff.PatchRange(place.Clone, d.Base, d.Head, file, maxPatch)
	if err != nil {
		return TaskFilePatch{}, err
	}
	var lines []PatchFindingLine
	for _, l := range diff.ParsePatch(raw) {
		lines = append(lines, PatchFindingLine{Text: l.Text, New: l.New})
	}
	placed, unplaced := PlaceFindings(lines, d.Files[i].Findings)
	return TaskFilePatch{Path: file, Lines: placed, Unplaced: unplaced, Cut: cut}, nil
}

// PlaceFindings puts each finding on the patch line showing the new file's line it names. A finding whose line
// the patch does not show is unplaced: it is never moved to a line near it.
func PlaceFindings(lines []PatchFindingLine, findings []TaskFinding) ([]PatchFindingLine, []TaskFinding) {
	var unplaced []TaskFinding
	for _, f := range findings {
		i := slices.IndexFunc(lines, func(l PatchFindingLine) bool { return f.Line > 0 && l.New == f.Line })
		if i < 0 {
			unplaced = append(unplaced, f)
			continue
		}
		lines[i].Findings = append(lines[i].Findings, f)
	}
	return lines, unplaced
}
