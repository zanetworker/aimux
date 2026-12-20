package controller

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/history"
)

// DetectOptions are what a detection run reads and how far it goes.
type DetectOptions struct {
	ProjectsDir string             // Claude Code's transcripts, ~/.claude/projects
	Store       evals.Store        // where corrections and the read sessions are kept
	Model       evals.Model        // the detector's model, an llm.Client labelled "detect" through the model proxy
	ModelName   string             // the model asked, e.g. "sonnet"
	Types       evals.FailureTypes // the failure types the detector sorts into
	IdleFor     time.Duration      // a transcript untouched this long is a finished session
	Since       time.Duration      // only transcripts changed within this window are read
	Limit       int                // at most this many sessions are read in one run
	Now         func() time.Time
	// BeforeCall, when set, runs before each session's model call; an error stops the run. The CLI proves the
	// model proxy again here, so a listener that replaced it mid-run is sent nothing more.
	BeforeCall func(context.Context) error
}

// DetectReport is what one run did.
type DetectReport struct {
	Read     int      `json:"read"`     // sessions read
	Found    int      `json:"found"`    // corrections the detector found in them
	Added    int      `json:"added"`    // of those, new ones (not already recorded)
	Waiting  int      `json:"waiting"`  // sessions still active, read once they have been idle long enough
	Left     int      `json:"left"`     // finished sessions over the limit, read by a later run
	Problems []string `json:"problems"` // what the detector named that could not be a correction
	Failures []string `json:"failures"` // sessions whose reading failed; they are read again next time
}

// DetectCorrections reads the finished sessions changed since the last run, newest first and at most Limit of them,
// and records the corrections the detector finds. A session with no turn the owner typed costs no model call; a
// session is marked read only when its reading succeeded, so a failure is retried by the next run.
func DetectCorrections(ctx context.Context, o DetectOptions) (DetectReport, error) {
	report := DetectReport{Problems: []string{}, Failures: []string{}}
	unlock, err := o.Store.Lock()
	if err != nil {
		return report, err
	}
	defer unlock()
	now := o.Now()
	paths, err := filepath.Glob(filepath.Join(o.ProjectsDir, "*", "*.jsonl"))
	if err != nil {
		return report, fmt.Errorf("list transcripts: %w", err)
	}
	type candidate struct {
		path, id string
		size     int64
		modified time.Time
	}
	var todo []candidate
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil || (o.Since > 0 && now.Sub(st.ModTime()) > o.Since) { // 0: every session
			continue
		}
		if now.Sub(st.ModTime()) < o.IdleFor {
			report.Waiting++
			continue
		}
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if o.Store.Seen(id, st.Size(), st.ModTime()) {
			continue
		}
		todo = append(todo, candidate{path: p, id: id, size: st.Size(), modified: st.ModTime()})
	}
	sort.Slice(todo, func(i, j int) bool { return todo[i].modified.After(todo[j].modified) })
	// What the store already holds, by session and words, whatever detector or key it came from: a migrated
	// correction is not recorded again under detection's own key.
	held := map[string]bool{}
	existing, _, err := o.Store.Corrections()
	if err != nil {
		return report, err
	}
	for _, c := range existing {
		held[heldKey(c)] = true
	}
	if o.Limit > 0 && len(todo) > o.Limit {
		report.Left = len(todo) - o.Limit
		todo = todo[:o.Limit]
	}
	for _, c := range todo {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if o.BeforeCall != nil {
			if err := o.BeforeCall(ctx); err != nil {
				return report, err
			}
		}
		found, problems, err := detectOne(ctx, o, c.path, c.id, now)
		if err != nil {
			report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", c.id, err))
			continue
		}
		// Checked against what the store held before this reading only: two findings of one message (an error and a
		// preference) are distinct corrections with their own keys.
		fresh := found[:0:0]
		for _, c := range found {
			if !held[heldKey(c)] {
				fresh = append(fresh, c)
			}
		}
		added, err := o.Store.AppendCorrections(fresh)
		if err != nil {
			return report, err
		}
		if err := o.Store.MarkSeen(c.id, c.size, c.modified); err != nil {
			return report, err
		}
		report.Read++
		report.Found += len(found)
		report.Added += added
		for _, p := range problems {
			report.Problems = append(report.Problems, c.id+": "+p)
		}
	}
	if len(todo) > 0 && report.Read == 0 {
		return report, fmt.Errorf("no session could be read (%d failed); the first: %s", len(report.Failures), report.Failures[0])
	}
	return report, nil
}

func detectOne(ctx context.Context, o DetectOptions, path, id string, now time.Time) ([]evals.Correction, []string, error) {
	f, err := os.Open(path) // #nosec G304 -- a transcript under the projects folder
	if err != nil {
		return nil, nil, err
	}
	turns, err := evals.DigestTurnsErr(f)
	_ = f.Close()
	if err != nil {
		return nil, nil, err
	}
	project := ""
	if cwd, err := history.SessionCwd(path); err == nil && cwd != "" {
		project = filepath.Base(cwd)
	}
	return evals.Detect(ctx, o.Model, o.ModelName, evals.Session{ID: id, Harness: "claude-code", Project: project}, turns, o.Types, now)
}

// CorrectionList is what the frontends show: corrections newest first, and how many lines of the file could not be
// read as one.
type CorrectionList struct {
	Items      []evals.Correction `json:"items"`
	Unreadable int                `json:"unreadable"`
}

// Corrections reads the recorded corrections captured within window of now, newest first; a window of 0 is every
// correction. The CLI (aimux evals corrections), the TUI's Evals view and the dashboard read this.
func Corrections(store evals.Store, window time.Duration, now time.Time) (CorrectionList, error) {
	all, problems, err := store.Corrections()
	if err != nil {
		return CorrectionList{}, err
	}
	out := CorrectionList{Items: []evals.Correction{}, Unreadable: len(problems)}
	for _, c := range all {
		if window == 0 || now.Sub(c.CapturedAt) <= window {
			out.Items = append(out.Items, c)
		}
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].CapturedAt.After(out.Items[j].CapturedAt) })
	return out, nil
}

// heldKey is a correction's identity across detectors: its session and the owner's words (whitespace folded, the
// first 200 characters).
func heldKey(c evals.Correction) string {
	words := []rune(strings.Join(strings.Fields(c.Said.Text), " "))
	return c.SessionID + "\n" + string(words[:min(len(words), 200)])
}
