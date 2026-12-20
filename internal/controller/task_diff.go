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
