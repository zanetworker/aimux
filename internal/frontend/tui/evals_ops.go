package tui

import (
	"context"
	"github.com/zanetworker/aimux/internal/clipboard"
	"regexp"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
)

// EvalsReader is what the Evals view reads and records through: the controller's functions over one store. The
// program that builds the app supplies it (EvalsReaderOver the owner's store); tests give a temp store's.
type EvalsReader struct {
	Patterns    func(window time.Duration) (controller.PatternReport, error)
	Corrections func(id string, window time.Duration) (controller.CorrectionList, map[string]evals.Review, error)
	Queue       func(window time.Duration) (controller.CorrectionList, map[string]evals.Review, error)
	Review      func(keys []string, verdict string, failureType, kind *string) error
	Types       func() ([]string, error)
	Now         func() time.Time // the clock ages are told by
	// Context reads a correction's context from its transcript; nil when this build cannot open transcripts, and
	// a correction is then read on its stored excerpts.
	Context func(c evals.Correction) controller.CorrectionContext
	// The fix page: its reading, a note, a status change, and a proposal (nil when this build cannot reach the model
	// proxy; aimux evals propose drafts one in a terminal).
	FixPage   func(failureType string) (controller.FixPage, error)
	AddNote   func(failureType, text string) error
	SetStatus func(fixID, status string, applied *evals.Applied, commit *string) error
	// Propose drafts with the open fix the owner was shown ("" for none) and whether they agreed to withdraw an
	// approval.
	Propose func(ctx context.Context, failureType, expect string, withdraw bool) (controller.ProposeResult, error)
	// Brief is an approved fix's brief for the session that applies it; Copy puts text on the clipboard.
	Brief func(fixID string) (string, error)
	Copy  func(text string) error
}

// EvalsReaderOver is the reader of one store, on the given clock (time.Now for the owner's).
func EvalsReaderOver(store evals.Store, now func() time.Time) EvalsReader {
	return EvalsReader{
		Now: now,
		Patterns: func(w time.Duration) (controller.PatternReport, error) {
			return controller.Patterns(store, w, now())
		},
		FixPage: func(t string) (controller.FixPage, error) { return controller.ReadFixPage(store, t, now()) },
		Brief:   func(id string) (string, error) { return controller.FixBriefFor(store, id) },
		Copy:    clipboard.Copy,
		AddNote: func(t, text string) error { _, err := controller.AddNote(store, t, text, now()); return err },
		SetStatus: func(id, status string, applied *evals.Applied, commit *string) error {
			t := now()
			if applied != nil && applied.At.IsZero() {
				applied.At = t // took effect now, on the reader's clock
			}
			return controller.SetFixStatus(store, id, status, applied, commit, t)
		},
		Corrections: func(id string, w time.Duration) (controller.CorrectionList, map[string]evals.Review, error) {
			return controller.PatternCorrections(store, id, w, now())
		},
		Queue: func(w time.Duration) (controller.CorrectionList, map[string]evals.Review, error) {
			list, err := controller.ReviewQueue(store, w, now())
			if err != nil {
				return list, nil, err
			}
			reviews, _, err := store.Reviews() // so a proposal by sort is marked as one
			return list, evals.LatestReviews(reviews), err
		},
		Review: func(keys []string, verdict string, ft, kind *string) error {
			for _, k := range keys {
				if err := controller.Review(store, k, verdict, ft, kind, now()); err != nil {
					return err
				}
			}
			return nil
		},
		Types: func() ([]string, error) {
			types, err := store.FailureTypes()
			ids := make([]string, 0, len(types.Types))
			for _, t := range types.Types {
				ids = append(ids, t.ID)
			}
			return ids, err
		},
	}
}

// SetEvalsReader gives the app the Evals view's reader.
func (a *App) SetEvalsReader(r EvalsReader) {
	a.evalsReader = &r
	if r.Now != nil {
		a.evalsView.SetNow(r.Now)
	}
}

type evalsPatternsMsg struct {
	report controller.PatternReport
	err    error
}

type evalsCorrectionsMsg struct {
	level   string
	id      string        // the pattern it was read for ("" for the queue)
	window  time.Duration // the window it was read for
	list    controller.CorrectionList
	reviews map[string]evals.Review
	err     error
}

type evalsTypesMsg struct {
	types []string
	err   error
}

type evalsReviewedMsg struct {
	err     error
	decided string // the correction being read when the decision was made, or ""
}

type evalsFixPageMsg struct {
	page controller.FixPage
	err  error
}

type evalsFixDoneMsg struct {
	message string
	err     error
}

type evalsProposedMsg struct {
	typ string
	res controller.ProposeResult
	err error
}

// readFixPage reads the open fix page off the UI thread.
func (a App) readFixPage() tea.Cmd {
	if a.evalsReader == nil || a.evalsReader.FixPage == nil {
		return nil
	}
	read, typ := a.evalsReader.FixPage, a.evalsView.FixType()
	return func() tea.Msg { page, err := read(typ); return evalsFixPageMsg{page, err} }
}

// fixKey handles a key on the fix page.
func (a App) fixKey(k string) (tea.Model, tea.Cmd, bool) {
	v, r := a.evalsView, a.evalsReader
	typ, id := v.FixType(), v.OpenFixID()
	switch k {
	case "J", "pgdown":
		v.PageFix(1)
	case "K", "pgup":
		v.PageFix(-1)
	case "p":
		expect, withdraw, ok := v.ConfirmPropose()
		if !ok {
			return a, nil, true
		}
		if r.Propose == nil {
			v.SetFixMessage("This build cannot reach the model proxy here: run aimux evals propose " + typ + " in a terminal.")
			return a, nil, true
		}
		v.SetFixBusy(true)
		v.SetFixMessage("")
		propose := r.Propose
		return a, func() tea.Msg {
			res, err := propose(context.Background(), typ, expect, withdraw)
			return evalsProposedMsg{typ, res, err}
		}, true
	case "c":
		if !v.OpenApproved() {
			v.SetFixMessage("Approve the proposal (y) before copying its brief.")
			return a, nil, true
		}
		brief, cp := r.Brief, r.Copy
		return a, func() tea.Msg {
			text, err := brief(id)
			if err == nil {
				err = cp(text)
			}
			return evalsFixDoneMsg{"Brief copied: paste it into a session in the repository that holds the target.", err}
		}, true
	case "n":
		v.StartInput(views.InputNote)
	case "A":
		if !v.OpenApproved() {
			v.SetFixMessage("Approve the proposal (y) before marking it applied.")
			return a, nil, true
		}
		v.StartInput(views.InputApplied)
	case "y", "x":
		if id == "" {
			v.SetFixMessage("No open proposal to approve or drop.")
			return a, nil, true
		}
		status, said := evals.StatusApproved, "Approved. A marks it applied once a session has made the change."
		if k == "x" {
			status, said = evals.StatusDropped, "Dropped."
		}
		set := r.SetStatus
		return a, func() tea.Msg { return evalsFixDoneMsg{said, set(id, status, nil, nil)} }, true
	default:
		return a, nil, false
	}
	return a, nil, true
}

// fixInputKey takes a key while the fix page's input is open; Esc is the app's Back.
func (a App) fixInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	kind, text, done := a.evalsView.InputKey(msg)
	if !done {
		return a, nil
	}
	r, typ, id := a.evalsReader, a.evalsView.FixType(), a.evalsView.InputFix()
	if kind == views.InputNote {
		add := r.AddNote
		return a, func() tea.Msg { return evalsFixDoneMsg{"Noted. p revises the proposal with it.", add(typ, text)} }
	}
	// A line that looks like a commit is the commit; anything else says what changed. It took effect now (the reader
	// fills the time from its clock).
	applied, commit := &evals.Applied{}, (*string)(nil)
	if commitLike.MatchString(text) {
		commit = &text
	} else {
		applied.What = text
	}
	set := r.SetStatus
	return a, func() tea.Msg {
		return evalsFixDoneMsg{"Marked applied: the FIX column counts corrections from now.", set(id, evals.StatusApplied, applied, commit)}
	}
}

// commitLike is a git commit id as typed: 7 to 40 hex digits.
var commitLike = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

type evalsContextMsg struct {
	key string
	ctx controller.CorrectionContext
}

// readContext reads the open correction's context off the UI thread, when it is not read yet.
func (a App) readContext() tea.Cmd {
	key, need := a.evalsView.NeedsContext()
	if !need || a.evalsReader == nil {
		return nil
	}
	c, ok := a.evalsView.Correction(key)
	if !ok {
		return nil
	}
	read := a.evalsReader.Context
	if read == nil {
		missing := controller.CorrectionContext{Missing: "transcripts are not read in this build: the stored excerpts only",
			Asked: c.Request, Answer: c.WrongResponse.Excerpt, YouSaid: c.Said.Text}
		return func() tea.Msg { return evalsContextMsg{key, missing} }
	}
	return func() tea.Msg { return evalsContextMsg{key, read(c)} }
}

// openEvals opens the Evals view on the patterns and reads them.
func (a App) openEvals() (tea.Model, tea.Cmd) {
	if a.evalsReader == nil {
		a.statusHint = "This build cannot read corrections here; use aimux evals patterns in a terminal"
		return a, nil
	}
	model, _ := a.navigateTo(viewEvals, "Evals")
	return model, a.readEvals()
}

// readEvals reads the patterns and, when a pattern or the queue is open, its corrections, off the UI thread.
func (a App) readEvals() tea.Cmd {
	r, window, level, id := *a.evalsReader, a.evalsView.Window(), a.evalsView.Level(), a.evalsView.PatternID()
	cmds := []tea.Cmd{func() tea.Msg {
		report, err := r.Patterns(window)
		return evalsPatternsMsg{report, err}
	}}
	switch level {
	case views.EvalsPattern:
		cmds = append(cmds, func() tea.Msg {
			list, reviews, err := r.Corrections(id, window)
			return evalsCorrectionsMsg{level: views.EvalsPattern, id: id, window: window, list: list, reviews: reviews, err: err}
		})
	case views.EvalsQueue:
		cmds = append(cmds, func() tea.Msg {
			list, reviews, err := r.Queue(0) // every undecided correction, whatever its age: what the reminder counts
			return evalsCorrectionsMsg{level: views.EvalsQueue, list: list, reviews: reviews, err: err}
		})
	}
	return tea.Batch(cmds...)
}

// evalsMessage takes the Evals view's readings and the outcome of a decision.
func (a App) evalsMessage(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case evalsPatternsMsg:
		if m.err != nil {
			a.statusHint = "Could not read the corrections: " + m.err.Error()
			return a, nil
		}
		a.evalsView.SetPatterns(m.report)
	case evalsCorrectionsMsg:
		if m.err != nil {
			a.statusHint = "Could not read the corrections: " + m.err.Error()
			return a, nil
		}
		// A reading the owner has moved on from (another pattern, another window) is dropped.
		current := m.level == a.evalsView.Level() &&
			(m.level == views.EvalsQueue || (m.id == a.evalsView.PatternID() && m.window == a.evalsView.Window()))
		if current {
			a.evalsView.SetCorrections(m.list, m.reviews)
			return a, a.readContext()
		}
	case evalsContextMsg:
		a.evalsView.SetContext(m.key, m.ctx)
	case evalsFixPageMsg:
		if m.err != nil {
			a.evalsView.SetFixMessage("Could not read the fixes: " + m.err.Error())
			return a, nil
		}
		a.evalsView.SetFixPage(m.page)
	case evalsFixDoneMsg:
		if m.err != nil {
			a.evalsView.SetFixMessage(m.err.Error())
		} else {
			a.evalsView.SetFixMessage(m.message)
		}
		return a, a.readFixPage()
	case evalsProposedMsg:
		if m.typ != a.evalsView.FixType() {
			return a, nil // the owner left the page; the proposal, if written, shows when it is opened again
		}
		a.evalsView.SetFixBusy(false)
		switch {
		case m.err != nil:
			a.evalsView.SetFixMessage("No proposal: " + m.err.Error())
		case m.res.Fix == nil:
			a.evalsView.SetFixMessage("No proposal: " + m.res.Declined)
		default:
			a.evalsView.SetFixMessage("Proposed. y approves it, x drops it, n writes a note and p revises.")
		}
		return a, a.readFixPage()
	case evalsTypesMsg:
		if m.err != nil {
			a.statusHint = "Could not read the failure types: " + m.err.Error()
			return a, nil
		}
		// The kind choices come first, so t is never a dead end, even before any type exists.
		a.evalsView.StartTypePick(append([]string{pickPreference, pickError}, m.types...))
	case evalsReviewedMsg:
		if m.err != nil {
			a.statusHint = "Could not record the decision: " + m.err.Error()
			return a, nil
		}
		a.evalsView.ClearMarks()
		// Reading a pattern, a decided correction stays in the list, so the next one is opened; the queue drops it
		// by itself.
		if m.decided != "" && a.evalsView.Reading() && a.evalsView.Level() == views.EvalsPattern {
			a.evalsView.AdvancePast(m.decided) // moves on only if that correction is still on the row
		}
		return a, a.readEvals()
	}
	return a, nil
}

// review records one decision on the view's targets, off the UI thread, then reads again.
func (a App) review(verdict string, failureType, kind *string) tea.Cmd {
	keys := a.evalsView.Targets()
	if len(keys) == 0 || a.evalsReader == nil {
		return nil
	}
	r, decided := *a.evalsReader, a.evalsView.ReadingKey()
	return func() tea.Msg {
		return evalsReviewedMsg{err: r.Review(keys, verdict, failureType, kind), decided: decided}
	}
}

// evalsKey handles a key on the Evals view; handled is false for keys the app's own switch takes (Esc, quit).
func (a App) evalsKey(k string) (tea.Model, tea.Cmd, bool) {
	v := a.evalsView
	if v.Picking() {
		switch k {
		case "j", "down":
			v.Move(1)
		case "k", "up":
			v.Move(-1)
		case "enter":
			if t, ok := v.Picked(); ok {
				switch t {
				case pickPreference, pickError:
					kind := evals.KindPreference
					if t == pickError {
						kind = evals.KindError
					}
					return a, a.review(evals.VerdictRetype, nil, &kind), true
				}
				return a, a.review(evals.VerdictRetype, &t, nil), true
			}
		default:
			return a, nil, k != "esc"
		}
		return a, nil, true
	}
	if v.Level() == views.EvalsFix {
		return a.fixKey(k)
	}
	if k == "f" && v.Level() == views.EvalsPatterns {
		if _, ok := v.OpenFixPage(); ok {
			return a, a.readFixPage(), true
		}
		a.statusHint = "Fixes are kept per failure type; preferences and untyped corrections have none"
		return a, nil, true
	}
	if v.Reading() {
		switch k {
		case "j", "down":
			v.Move(1)
			return a, a.readContext(), true
		case "k", "up":
			v.Move(-1)
			return a, a.readContext(), true
		case "J", "pgdown", " ":
			v.ScrollDetail(5)
			return a, nil, true
		case "K", "pgup":
			v.ScrollDetail(-5)
			return a, nil, true
		case "enter", "w", "r", "g", "G", "home", "end":
			return a, nil, true // the reading page has no list to move in or reopen
		}
	}
	switch k {
	case "j", "down":
		v.Move(1)
	case "k", "up":
		v.Move(-1)
	case "pgdown":
		v.Move(10)
	case "pgup":
		v.Move(-10)
	case "g", "home":
		v.Top()
	case "G", "end":
		v.Bottom()
	case "J":
		v.ScrollDetail(3)
	case "K":
		v.ScrollDetail(-3)
	case "w":
		v.CycleWindow()
		return a, a.readEvals(), true
	case "r":
		v.OpenQueue()
		return a, a.readEvals(), true
	case "enter":
		if _, ok := v.OpenSelected(); ok {
			return a, a.readEvals(), true
		}
		if _, ok := v.StartReading(); ok {
			return a, a.readContext(), true
		}
	case " ":
		v.ToggleMark()
	case "y":
		return a, a.review(evals.VerdictKeep, nil, nil), true
	case "x":
		return a, a.review(evals.VerdictDrop, nil, nil), true
	case "t":
		if v.Level() == views.EvalsPatterns || len(v.Targets()) == 0 {
			return a, nil, true
		}
		r := *a.evalsReader
		return a, func() tea.Msg { types, err := r.Types(); return evalsTypesMsg{types, err} }, true
	case "s":
		if keys := v.Targets(); len(keys) > 0 {
			if session := v.SelectedSession(); session != "" {
				return a.openWaterfallFor(session)
			}
		}
	default:
		return a, nil, false
	}
	return a, nil, true
}

// openWaterfallFor opens the timeline of a session by id, as the System view's items do.
func (a App) openWaterfallFor(session string) (tea.Model, tea.Cmd, bool) {
	m, cmd := a.openWaterfall(&agent.Agent{Name: session[:min(8, len(session))], SessionID: session})
	return m, cmd, true
}

// The picker's two kind choices, above the failure types. A new type is named with aimux evals review (n), which
// reads a line; the TUI picker only chooses.
const (
	pickPreference = "make it a preference"
	pickError      = "make it an error"
)
