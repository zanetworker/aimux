package controller

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

// maxExamples is how many kept corrections a proposal is drafted from.
const maxExamples = 30

// targetOrder is where a fix may go, in the owner's order of preference.
var targetOrder = []string{"hook", "skill", "tool", "knowledge", "rule"}

// ErrFixChanged is returned when the type's open fix changed while a proposal was drafted (another proposal was
// written, or the owner approved or dropped the draft); nothing is written.
var ErrFixChanged = errors.New("the open fix changed while the proposal was drafted; nothing was written")

// ProposeOptions are what ProposeFix needs: the store, the type, the model (its proxy proven by the caller), how to
// read the skills a correction's turn used (nil: none known), the folders a fix may land under, and the clock.
type ProposeOptions struct {
	Store     evals.Store
	Type      string
	Model     evals.Model
	ModelName string
	Skills    func(session string, turn *string) []string
	Roots     []string
	Now       func() time.Time
	// BeforeCall runs right before the model call, after every input is gathered (the caller proves its proxy
	// again there); an error stops the proposal.
	BeforeCall func(context.Context) error
	// Expect, when set, is the open fix the owner was shown ("" for none): another open fix now means the owner has
	// not seen what would be replaced, and nothing is drafted. WithdrawApproval says the owner agreed to revise an
	// approved fix, which withdraws its approval; without it an approved fix is not revised (when Expect is set).
	Expect           *string
	WithdrawApproval bool
}

// ProposeResult is the fix written, or the model's words when it declined.
type ProposeResult struct {
	Fix      *evals.Fix `json:"fix,omitempty"`
	Declined string     `json:"declined,omitempty"`
}

// ProposeFix drafts one fix for a failure type from its kept corrections and writes it as the type's open
// proposal, superseding the open draft if there is one. The model is called with no lock held; the write checks
// that the open fix is still the one the draft started from.
func ProposeFix(ctx context.Context, o ProposeOptions) (ProposeResult, error) {
	rows, _, _, reviewProblems, err := readReviewedApart(o.Store)
	if err != nil {
		return ProposeResult{}, err
	}
	if reviewProblems > 0 { // from the same read as the rows: a decision that could not be read may be a later drop
		return ProposeResult{}, fmt.Errorf("%d lines of your review decisions cannot be read; one may be a later drop, so nothing is proposed "+
			"until they are repaired", reviewProblems)
	}
	if !knownType(o.Store, rows, o.Type) {
		return ProposeResult{}, fmt.Errorf("%q %w", o.Type, ErrNotAFailureType)
	}
	fixes, unreadable, err := o.Store.FixHistory()
	if err != nil {
		return ProposeResult{}, err
	}
	var open *evals.Fix
	if f, ok := OpenFix(fixes, o.Type); ok {
		open = &f
	}
	openID := ""
	if open != nil {
		openID = open.FixID
	}
	if o.Expect != nil && *o.Expect != openID {
		return ProposeResult{}, ErrFixChanged
	}
	if o.Expect != nil && open != nil && open.Status == evals.StatusApproved && !o.WithdrawApproval {
		return ProposeResult{}, fmt.Errorf("revising %s withdraws its approval; confirm that first", open.FixID)
	}
	if u, bad := naming(unreadable, openID, o.Type); bad {
		return ProposeResult{}, fmt.Errorf("line %d of fixes.jsonl may be about %s and cannot be read; remove or repair it first", u.Line, o.Type)
	}
	linesOfType := countOfType(fixes, o.Type)
	notes, _, err := o.Store.Notes()
	if err != nil {
		return ProposeResult{}, err
	}
	ft := evals.FailureType{ID: o.Type}
	if types, err := o.Store.FailureTypes(); err == nil {
		for _, t := range types.Types {
			if t.ID == o.Type {
				ft = t
			}
		}
	}
	carried := map[string]bool{}
	for _, f := range fixes {
		for _, id := range f.Notes {
			carried[id] = true
		}
	}
	var fresh []evals.Note
	for _, n := range notes {
		if n.FailureType == o.Type && !carried[n.NoteID] {
			fresh = append(fresh, n)
		}
	}
	in := proposeInput(rows, ft, fixes, open, fresh, o.Skills, o.Roots)
	if in.Summary.Kept == 0 {
		return ProposeResult{}, fmt.Errorf("none of its corrections is kept yet: review some first (E, Enter, y)")
	}
	if o.BeforeCall != nil {
		if err := o.BeforeCall(ctx); err != nil {
			return ProposeResult{}, err
		}
	}
	p, declined, err := evals.Propose(ctx, o.Model, o.ModelName, in)
	if err != nil {
		return ProposeResult{}, err
	}
	if p == nil {
		return ProposeResult{Declined: declined}, nil
	}
	now := o.Now()
	fix := evals.Fix{Schema: evals.FixSchema, FixID: newID("f-"), Kind: evals.KindPattern, FailureType: o.Type, Target: p.Target,
		Text: p.Text, Changes: p.Changes, Hook: p.Hook, Why: p.Why, Cases: p.Cases, Status: evals.StatusProposed, At: now, By: evals.ByPropose}
	for _, n := range fresh {
		fix.Notes = append(fix.Notes, n.NoteID)
	}
	if open != nil {
		fix.Supersedes = open.FixID
	}
	wrote, err := o.Store.AppendFixIf(fix, func(_ map[string]evals.Fix, all []evals.Fix, unreadable []evals.Unreadable) bool {
		if _, bad := naming(unreadable, openID, o.Type); bad {
			return false
		}
		// Any line written for the type meanwhile (a proposal, an approval, a draft since closed) means the open fix
		// may not be the one this draft started from.
		return countOfType(all, o.Type) == linesOfType
	})
	if err != nil {
		return ProposeResult{}, err
	}
	if !wrote {
		return ProposeResult{}, ErrFixChanged
	}
	return ProposeResult{Fix: &fix}, nil
}

// proposeInput builds what the proposer reads from the reviewed corrections: a summary over every kept error of the
// type, and up to maxExamples of them spread across projects, those after the last applied fix first, newest first.
func proposeInput(rows []reviewed, ft evals.FailureType, fixes []evals.Fix, open *evals.Fix, notes []evals.Note,
	skills func(string, *string) []string, roots []string) evals.ProposeInput {
	s := evals.Summary{Projects: map[string]int{}, Skills: map[string]int{}}
	var lastFix time.Time
	for _, f := range evals.LatestFixes(fixes) {
		if f.Kind != evals.KindPattern || f.FailureType != ft.ID || f.Status != evals.StatusApplied {
			continue
		}
		s.Past = append(s.Past, evals.PastTarget{At: effectiveAt(f), Type: f.Target.Type, Path: f.Target.Path, Text: f.Text})
		if at := effectiveAt(f); at.After(lastFix) {
			lastFix = at
		}
	}
	sort.Slice(s.Past, func(i, j int) bool { return s.Past[i].At.After(s.Past[j].At) })
	byProject := map[string][]evals.Example{}
	var projects []string
	for _, r := range rows {
		if r.verdict != evals.VerdictKeep || patternOf(r.c) != ft.ID {
			continue
		}
		c := r.c
		s.Kept++
		s.Projects[c.Project]++
		for i := range s.Past {
			if c.CapturedAt.After(s.Past[i].At) {
				s.Past[i].Since++
			}
		}
		after := !lastFix.IsZero() && c.CapturedAt.After(lastFix)
		if after {
			s.SinceLastFix++
		}
		var used []string
		if skills != nil {
			used = skills(c.SessionID, c.TurnID)
		}
		if len(used) == 0 {
			s.NoSkills++
		}
		for _, k := range used {
			s.Skills[k]++
		}
		if _, ok := byProject[c.Project]; !ok {
			projects = append(projects, c.Project)
		}
		byProject[c.Project] = append(byProject[c.Project], evals.Example{CaseKey: c.CaseKey, Project: c.Project, Asked: c.Request,
			AgentSaid: c.WrongResponse.Excerpt, OwnerSaid: c.Said.Text, Skills: used, AfterLastFix: after, CapturedAt: c.CapturedAt})
	}
	sort.Strings(projects)
	for _, p := range projects {
		ex := byProject[p]
		// Newest first: a correction after the last fix is newer than every one before it, so those come first.
		sort.SliceStable(ex, func(i, j int) bool { return ex[i].CapturedAt.After(ex[j].CapturedAt) })
	}
	// Corrections after the last fix first, one from each project in turn; then the rest the same way. Each project's
	// list has its post-fix corrections first, so the first pass takes only those.
	var examples []evals.Example
	taken := map[string]int{}
	for len(examples) < maxExamples {
		added := false
		for _, p := range projects {
			if taken[p] < len(byProject[p]) && byProject[p][taken[p]].AfterLastFix && len(examples) < maxExamples {
				examples = append(examples, byProject[p][taken[p]])
				taken[p]++
				added = true
			}
		}
		if !added {
			break
		}
	}
	for len(examples) < maxExamples {
		added := false
		for _, p := range projects {
			if taken[p] < len(byProject[p]) && len(examples) < maxExamples {
				examples = append(examples, byProject[p][taken[p]])
				taken[p]++
				added = true
			}
		}
		if !added {
			break
		}
	}
	sort.SliceStable(examples, func(i, j int) bool { return examples[i].CapturedAt.After(examples[j].CapturedAt) })
	return evals.ProposeInput{Type: ft, Summary: s, Examples: examples, Open: open, Notes: notes, Order: targetOrder, Roots: roots}
}

// countOfType is how many fix lines are about the failure type.
func countOfType(fixes []evals.Fix, failureType string) int {
	n := 0
	for _, f := range fixes {
		if f.FailureType == failureType {
			n++
		}
	}
	return n
}
