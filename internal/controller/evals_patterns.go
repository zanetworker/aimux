package controller

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

// The two rows that are not a failure type.
const (
	PatternPreferences = "preferences" // corrections of kind preference, whatever their type
	PatternUntyped     = "untyped"     // errors with no type yet
)

// PatternWeeks is how many weeks the week strip shows, whatever the window counts.
const PatternWeeks = 13

// PatternReport is the Evals view's front page: one row per pattern, and the totals in the window.
type PatternReport struct {
	Patterns   []Pattern `json:"patterns"`
	Total      int       `json:"total"`      // corrections in the window, dropped ones left out
	New        int       `json:"new"`        // of those, how many have no verdict yet
	Unreadable int       `json:"unreadable"` // lines of the store's files that could not be read
}

// Pattern is one failure type (or "preferences", or "untyped") as the owner's reviews leave it.
type Pattern struct {
	ID     string            `json:"id"`
	Label  string            `json:"label"`
	All    int               `json:"all"` // in the window
	New    int               `json:"new"` // in the window, no verdict yet
	Weeks  [PatternWeeks]int `json:"weeks"`
	Newest time.Time         `json:"newest"`
	Fixes  []PatternFix      `json:"fixes"`
}

// PatternFix is an applied fix of the pattern and how many of its corrections came after it: recurrence, not
// proof that the fix works (that is a replay's to say).
type PatternFix struct {
	At    time.Time `json:"at"`
	Where string    `json:"where"`
	Since int       `json:"since"`
	// Settled says the fix has had a week (fixSettles): until then, no correction since it does not yet show it
	// holds. Age is how long it has had, as a list says it ("2h", "3d").
	Settled bool   `json:"settled"`
	Age     string `json:"age"`
}

// fixSettles is how long a fix has to go before "0 since" says it holds.
const fixSettles = 7 * 24 * time.Hour

type reviewed struct {
	c       evals.Correction
	verdict string
}

// readReviewed reads every correction as the owner's reviews leave it, the standing reviews, and how many lines of
// corrections and reviews could not be read.
func readReviewed(store evals.Store) ([]reviewed, map[string]evals.Review, int, error) {
	rows, latest, problems, reviewProblems, err := readReviewedApart(store)
	return rows, latest, problems + reviewProblems, err
}

// readReviewedApart is readReviewed with the unreadable lines of corrections and of reviews counted apart, from the
// same read the rows come from: a caller that must not act on a decision it could not read checks the second.
func readReviewedApart(store evals.Store) ([]reviewed, map[string]evals.Review, int, int, error) {
	all, problems, err := store.Corrections()
	if err != nil {
		return nil, nil, 0, 0, err
	}
	reviews, reviewProblems, err := store.Reviews()
	if err != nil {
		return nil, nil, 0, 0, err
	}
	latest := evals.LatestReviews(reviews)
	out := make([]reviewed, 0, len(all))
	for _, c := range all {
		verdict, ft, kind := ReviewState(c, latest)
		c.FailureType, c.Kind = ft, kind
		out = append(out, reviewed{c, verdict})
	}
	return out, latest, len(problems), len(reviewProblems), nil
}

// patternOf is the row a correction belongs to.
func patternOf(c evals.Correction) string {
	switch {
	case c.Kind == evals.KindPreference:
		return PatternPreferences
	case c.FailureType == nil:
		return PatternUntyped
	default:
		return *c.FailureType
	}
}

func patternLabel(id string) string {
	switch id {
	case PatternPreferences:
		return "(preferences)"
	case PatternUntyped:
		return "(no type yet)"
	}
	return id
}

// Patterns counts the corrections within window of now (0 is every one) per pattern, dropped ones left out, with
// a 13-week strip (whatever the window) and each applied pattern fix with the corrections since. Typed patterns come
// first, most new then most corrections; preferences and untyped last. The TUI's Evals view, the dashboard and
// `aimux evals patterns` read this.
func Patterns(store evals.Store, window time.Duration, now time.Time) (PatternReport, error) {
	rows, _, unreadable, err := readReviewed(store)
	if err != nil {
		return PatternReport{}, err
	}
	fixes, fixProblems, err := store.Fixes()
	if err != nil {
		return PatternReport{}, err
	}
	report := PatternReport{Patterns: []Pattern{}, Unreadable: unreadable + len(fixProblems)}
	byID := map[string]*Pattern{}
	week := 7 * 24 * time.Hour
	for _, r := range rows {
		if r.verdict == evals.VerdictDrop {
			continue
		}
		id := patternOf(r.c)
		p := byID[id]
		if p == nil {
			p = &Pattern{ID: id, Label: patternLabel(id), Fixes: []PatternFix{}}
			byID[id] = p
		}
		age := now.Sub(r.c.CapturedAt)
		if age >= 0 && age < PatternWeeks*week {
			p.Weeks[PatternWeeks-1-int(age/week)]++
		}
		if window != 0 && age > window {
			continue
		}
		p.All++
		report.Total++
		if r.verdict == "" {
			p.New++
			report.New++
		}
		if r.c.CapturedAt.After(p.Newest) {
			p.Newest = r.c.CapturedAt
		}
	}
	for _, f := range evals.LatestFixes(fixes) {
		p := byID[f.FailureType]
		if f.Kind != evals.KindPattern || f.Status != evals.StatusApplied || p == nil {
			continue
		}
		at := effectiveAt(f)
		since := 0
		for _, r := range rows {
			if r.verdict != evals.VerdictDrop && patternOf(r.c) == f.FailureType && r.c.CapturedAt.After(at) {
				since++
			}
		}
		p.Fixes = append(p.Fixes, PatternFix{At: at, Where: f.Target.Path, Since: since, Settled: now.Sub(at) >= fixSettles,
			Age: strings.TrimSuffix(Ago(at, now), " ago")})
	}
	for _, p := range byID {
		if p.All == 0 && sum(p.Weeks[:]) == 0 {
			continue
		}
		sort.Slice(p.Fixes, func(i, j int) bool { return p.Fixes[i].At.After(p.Fixes[j].At) })
		report.Patterns = append(report.Patterns, *p)
	}
	rank := func(p Pattern) int {
		switch {
		case p.All == 0:
			return 3 // nothing in the window: listed for its week strip, after the rest
		case p.ID == PatternPreferences:
			return 1
		case p.ID == PatternUntyped:
			return 2
		}
		return 0
	}
	sort.Slice(report.Patterns, func(i, j int) bool {
		a, b := report.Patterns[i], report.Patterns[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if a.New != b.New {
			return a.New > b.New
		}
		if a.All != b.All {
			return a.All > b.All
		}
		return a.ID < b.ID
	})
	return report, nil
}

// PatternCorrections is one pattern's corrections within window of now (0 is every one), newest first, as
// reviewed (dropped ones included, so a drop can be undone), with the standing reviews by case key.
func PatternCorrections(store evals.Store, id string, window time.Duration, now time.Time) (CorrectionList, map[string]evals.Review, error) {
	rows, latest, unreadable, err := readReviewed(store)
	if err != nil {
		return CorrectionList{}, nil, err
	}
	out := CorrectionList{Items: []evals.Correction{}, Unreadable: unreadable}
	for _, r := range rows {
		if patternOf(r.c) != id || (window != 0 && now.Sub(r.c.CapturedAt) > window) {
			continue
		}
		out.Items = append(out.Items, r.c)
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].CapturedAt.After(out.Items[j].CapturedAt) })
	return out, latest, nil
}

func sum(xs []int) int {
	n := 0
	for _, x := range xs {
		n += x
	}
	return n
}

// WeekStrip draws counts as bars scaled to the busiest week; an empty week is a space, so a quiet week reads as one.
func WeekStrip(weeks []int) string {
	bars := []rune("▁▂▃▄▅▆▇█")
	top := 0
	for _, n := range weeks {
		top = max(top, n)
	}
	out := make([]rune, len(weeks))
	for i, n := range weeks {
		if n == 0 {
			out[i] = ' '
			continue
		}
		idx := len(bars) - 1 // the busiest week is the full bar
		if top > 1 {
			idx = (n - 1) * (len(bars) - 1) / (top - 1) // one correction is the lowest bar
		}
		out[i] = bars[idx]
	}
	return string(out)
}

// FixLine is a pattern's FIX column: "-" for the rows that are not a failure type, "none" without an applied fix,
// else the latest fix and how many corrections came after it ("applied · 3 since"): recurrence, not proof.
func FixLine(p Pattern) string {
	if p.ID == PatternPreferences || p.ID == PatternUntyped {
		return "-"
	}
	if len(p.Fixes) == 0 {
		return "none"
	}
	f := p.Fixes[0]
	if f.Since == 0 && !f.Settled {
		return fmt.Sprintf("applied · 0 since · %s", f.Age)
	}
	return fmt.Sprintf("applied · %d since", f.Since)
}

// Ago is how long ago a moment was, as a list says it: "now", "5m ago", "2h ago", "3d ago", then the date.
func Ago(at, now time.Time) string {
	if at.IsZero() {
		return "-"
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
	return at.Local().Format("Jan 02")
}

// pastedContent is Claude Code's wrapper around pasted text in a saved message.
var pastedContent = regexp.MustCompile(`(?s)<pasted_content id="[^"]*">(.*?)</pasted_content(?: id="[^"]*")?>`)

// SaidText is the owner's words as a list shows them: a paste wrapper becomes "[pasted]" before its text.
// A wrapper cut off before its closing tag (a clipped excerpt) is shown the same way.
func SaidText(s string) string {
	s = pastedContent.ReplaceAllString(s, " [pasted] $1 ")
	s = pastedOpen.ReplaceAllString(s, " [pasted] ")
	return strings.Join(strings.Fields(s), " ")
}

// pastedOpen is an opening wrapper whose closing tag was clipped away.
var pastedOpen = regexp.MustCompile(`<pasted_content id="[^"]*">`)

// PatternSentence says what a pattern's row means, in plain words: its size in the window, how much of it is
// reviewed, and what its last fix is doing. The TUI shows it under the table for the selected row; the dashboard
// can say the same.
func PatternSentence(p Pattern, window string) string {
	noun := "corrections"
	if p.All == 1 {
		noun = "correction"
	}
	reviewed := p.All - p.New
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s in %s, ", p.All, noun, window)
	switch {
	case p.All == 0:
		b.WriteString("none in this window. ")
	case reviewed == 0:
		b.WriteString("none reviewed yet. ")
	case p.New == 0:
		b.WriteString("all reviewed. ")
	default:
		fmt.Fprintf(&b, "%d reviewed. ", reviewed)
	}
	switch {
	case p.ID == PatternUntyped:
		b.WriteString("These have no type yet: open them (Enter, then t on each) or let aimux evals sort propose one.")
	case p.ID == PatternPreferences:
		b.WriteString("Preferences: how you like things done, not mistakes.")
	case len(p.Fixes) == 0:
		b.WriteString("No fix recorded for it yet.")
	default:
		f := p.Fixes[0]
		where := FixPlace(f.Where)
		if f.Since == 0 {
			fmt.Fprintf(&b, "Its last fix (%s, %s) has had no corrections since.", f.At.Local().Format("Jan 02"), where)
		} else {
			since := "corrections"
			if f.Since == 1 {
				since = "correction"
			}
			fmt.Fprintf(&b, "Its last fix (%s, %s) has had %d %s since: the mistake keeps coming back after it.", f.At.Local().Format("Jan 02"), where, f.Since, since)
		}
	}
	return b.String()
}

// FixPlace is a short name for where a fix landed: a skill's folder name for its SKILL.md, else the file's name.
func FixPlace(path string) string {
	parts := strings.Split(strings.TrimRight(path, "/"), "/")
	if len(parts) >= 2 && parts[len(parts)-1] == "SKILL.md" {
		return parts[len(parts)-2]
	}
	return parts[len(parts)-1]
}
