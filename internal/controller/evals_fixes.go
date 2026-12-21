package controller

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

// PastFix is an applied fix of a failure type: when it took effect, where it landed, and how many corrections of the
// type came after it (the FIX column's count).
type PastFix struct {
	At         time.Time `json:"at"`
	TargetType string    `json:"target_type"`
	Path       string    `json:"path"`
	Since      int       `json:"since"`
	Settled    bool      `json:"settled"` // a week or more since it took effect (fixSettles)
}

// FixPage is what the owner sees about one failure type's fixes: how many corrections it has (kept and not yet
// reviewed counted apart, dropped ones left out) across how many projects, the fixes applied before, the owner's
// notes and those no draft has carried yet, and the open fix, if any.
type FixPage struct {
	Type       string       `json:"type"`
	Label      string       `json:"label"`
	Kept       int          `json:"kept"`
	Unreviewed int          `json:"unreviewed"`
	Projects   int          `json:"projects"`
	Past       []PastFix    `json:"past"`
	Notes      []evals.Note `json:"notes"`
	Uncarried  []evals.Note `json:"uncarried"`
	Open       *evals.Fix   `json:"open,omitempty"`
	Unreadable int          `json:"unreadable"`
	Now        time.Time    `json:"now"`
}

// ErrNotAFailureType is returned for a type that is neither in aimux's list nor carried by any correction.
var ErrNotAFailureType = errors.New("is not a failure type")

// ErrFixNotOpen is returned for a status change on a fix that is no longer open (applied, dropped or superseded).
var ErrFixNotOpen = errors.New("the fix is not open")

// effectiveAt is when a fix took effect: its applied time when it says one, else the time of its line.
func effectiveAt(f evals.Fix) time.Time {
	if f.Applied != nil && !f.Applied.At.IsZero() {
		return f.Applied.At
	}
	return f.At
}

// OpenFix is the failure type's open fix: proposed, or approved and not yet applied, and not superseded by a later
// fix. There is at most one; if lines on file ever hold more, the newest wins.
func OpenFix(all []evals.Fix, failureType string) (evals.Fix, bool) {
	superseded := map[string]bool{}
	for _, f := range all {
		if f.Supersedes != "" && f.FailureType == failureType {
			superseded[f.Supersedes] = true
		}
	}
	var open evals.Fix
	found := false
	for id, f := range evals.LatestFixes(all) {
		if f.Kind != evals.KindPattern || f.FailureType != failureType || superseded[id] {
			continue
		}
		if f.Status != evals.StatusProposed && f.Status != evals.StatusApproved {
			continue
		}
		if !found || f.At.After(open.At) {
			open, found = f, true
		}
	}
	return open, found
}

// knownType says whether id is a failure type: in the store's list, or carried by a correction as reviews leave it.
func knownType(store evals.Store, rows []reviewed, id string) bool {
	if types, err := store.FailureTypes(); err == nil && types.Has(id) {
		return true
	}
	for _, r := range rows {
		if r.c.FailureType != nil && *r.c.FailureType == id {
			return true
		}
	}
	return false
}

// ReadFixPage reads the fix page of one failure type.
func ReadFixPage(store evals.Store, failureType string, now time.Time) (FixPage, error) {
	rows, _, unreadable, err := readReviewed(store)
	if err != nil {
		return FixPage{}, err
	}
	if !knownType(store, rows, failureType) {
		return FixPage{}, fmt.Errorf("%q %w", failureType, ErrNotAFailureType)
	}
	fixes, fixProblems, err := store.Fixes()
	if err != nil {
		return FixPage{}, err
	}
	notes, noteProblems, err := store.Notes()
	if err != nil {
		return FixPage{}, err
	}
	page := FixPage{Type: failureType, Label: patternLabel(failureType), Past: []PastFix{}, Notes: []evals.Note{}, Uncarried: []evals.Note{}, Now: now,
		Unreadable: unreadable + len(fixProblems) + len(noteProblems)}
	projects := map[string]bool{}
	var mine []reviewed
	for _, r := range rows {
		if r.verdict == evals.VerdictDrop || patternOf(r.c) != failureType {
			continue
		}
		mine = append(mine, r)
		if r.c.Project != "" {
			projects[r.c.Project] = true
		}
		if r.verdict == evals.VerdictKeep {
			page.Kept++
		} else {
			page.Unreviewed++
		}
	}
	page.Projects = len(projects)
	for _, f := range evals.LatestFixes(fixes) {
		if f.Kind != evals.KindPattern || f.FailureType != failureType || f.Status != evals.StatusApplied {
			continue
		}
		at := effectiveAt(f)
		since := 0
		for _, r := range mine {
			if r.c.CapturedAt.After(at) {
				since++
			}
		}
		page.Past = append(page.Past, PastFix{At: at, TargetType: f.Target.Type, Path: f.Target.Path, Since: since, Settled: now.Sub(at) >= fixSettles})
	}
	sort.Slice(page.Past, func(i, j int) bool { return page.Past[i].At.After(page.Past[j].At) })
	carried := map[string]bool{}
	for _, f := range fixes {
		if f.FailureType == failureType {
			for _, id := range f.Notes {
				carried[id] = true
			}
		}
	}
	for _, n := range notes {
		if n.FailureType != failureType {
			continue
		}
		page.Notes = append(page.Notes, n)
		if !carried[n.NoteID] {
			page.Uncarried = append(page.Uncarried, n)
		}
	}
	if open, ok := OpenFix(fixes, failureType); ok {
		page.Open = &open
	}
	return page, nil
}

// newID is a random id with a prefix, for notes and fixes aimux writes.
func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// AddNote keeps a note from the owner on a failure type, trimmed.
func AddNote(store evals.Store, failureType, text string, now time.Time) (evals.Note, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return evals.Note{}, errors.New("the note is empty")
	}
	rows, _, _, err := readReviewed(store)
	if err != nil {
		return evals.Note{}, err
	}
	if !knownType(store, rows, failureType) {
		return evals.Note{}, fmt.Errorf("%q %w", failureType, ErrNotAFailureType)
	}
	n := evals.Note{Schema: evals.NoteSchema, NoteID: newID("n-"), FailureType: failureType, Text: text, At: now, By: "owner"}
	if err := store.AppendNote(n); err != nil {
		return evals.Note{}, err
	}
	return n, nil
}

// SetFixStatus moves an open fix on: proposed to approved, approved to applied, either to dropped. Applying needs
// when the change took effect (not in the future, not before the approval) and what changed or the commit. The new
// line repeats the whole proposal and is written only if the fix is still open and in the status it was read in.
func SetFixStatus(store evals.Store, fixID, status string, applied *evals.Applied, commit *string, now time.Time) error {
	if commit != nil {
		trimmed := strings.TrimSpace(*commit)
		commit = &trimmed
	}
	fixes, unreadable, err := store.FixHistory()
	if err != nil {
		return err
	}
	f, ok := evals.LatestFixes(fixes)[fixID]
	if !ok || f.Kind != evals.KindPattern {
		return fmt.Errorf("no pattern fix %q", fixID)
	}
	if u, ok := naming(unreadable, fixID, f.FailureType); ok {
		return fmt.Errorf("line %d of fixes.jsonl may be about %s and cannot be read; it may be a later decision on it, so nothing is "+
			"changed (remove or repair that line to go on)", u.Line, fixID)
	}
	if open, isOpen := OpenFix(fixes, f.FailureType); !isOpen || open.FixID != fixID {
		return fmt.Errorf("%s: %w", fixID, ErrFixNotOpen)
	}
	from := f.Status
	switch status {
	case evals.StatusApproved:
		if from != evals.StatusProposed {
			return fmt.Errorf("%s is %s; only a proposed fix is approved", fixID, from)
		}
	case evals.StatusDropped:
	case evals.StatusApplied:
		if from != evals.StatusApproved {
			return fmt.Errorf("%s is %s; approve it before marking it applied", fixID, from)
		}
		switch {
		case applied == nil || applied.At.IsZero():
			return errors.New("say when the change took effect")
		case applied.At.After(now):
			return errors.New("the change cannot take effect in the future")
		case applied.At.Before(f.At):
			return fmt.Errorf("the change cannot take effect before the approval (%s)", f.At.Local().Format("Jan 02 15:04"))
		case strings.TrimSpace(applied.What) == "" && (commit == nil || *commit == ""):
			return errors.New("say what changed, or name the commit")
		}
	default:
		return fmt.Errorf("status %q: a fix is approved, applied or dropped", status)
	}
	next := f
	next.Status, next.At, next.By = status, now, "owner"
	if status == evals.StatusApplied {
		a := *applied
		a.What = strings.TrimSpace(a.What)
		next.Applied = &a
		if commit != nil && *commit != "" {
			next.Evidence.Commit = commit
		}
	}
	wrote, err := store.AppendFixIf(next, func(latest map[string]evals.Fix, all []evals.Fix, unreadable []evals.Unreadable) bool {
		if _, ok := naming(unreadable, fixID, f.FailureType); ok {
			return false
		}
		open, isOpen := OpenFix(all, f.FailureType)
		return isOpen && open.FixID == fixID && latest[fixID].Status == from
	})
	if err != nil {
		return err
	}
	if !wrote {
		return fmt.Errorf("%s changed meanwhile: %w", fixID, ErrFixNotOpen)
	}
	return nil
}

// naming is the first unreadable line that may be about the fix: whole JSON naming its id or type, or a line that is
// not JSON (a torn write, say) whose text holds either as a JSON string.
func naming(lines []evals.Unreadable, fixID, failureType string) (evals.Unreadable, bool) {
	for _, u := range lines {
		if (fixID != "" && u.FixID == fixID) || u.FailureType == failureType ||
			(u.Raw != "" && ((fixID != "" && strings.Contains(u.Raw, `"`+fixID+`"`)) || strings.Contains(u.Raw, `"`+failureType+`"`))) {
			return u, true
		}
	}
	return evals.Unreadable{}, false
}

// ProjectCount is "1 project" or "N projects", as the fix pages say it.
func ProjectCount(n int) string {
	if n == 1 {
		return "1 project"
	}
	return fmt.Sprintf("%d projects", n)
}
