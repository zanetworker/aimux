package tui

import (
	"context"
	"maps"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/jobs"
)

// jobLogLines is how much of a log the Jobs view reads.
const jobLogLines = 2000

// jobsMsg is a reading of the recurring jobs; seq orders the readings, so an older one never replaces a newer one.
type jobsMsg struct {
	listing jobs.Listing
	seq     int
	err     error
}

// jobLogMsg is a reading of one job's log, ordered by seq as jobsMsg is.
type jobLogMsg struct {
	name string
	seq  int
	log  jobs.Log
	err  error
}

func (a App) openJobs() (tea.Model, tea.Cmd) {
	m, _ := a.navigateTo(viewJobs, "Jobs")
	a = m.(App)
	a.jobsView.Back() // the list, not a log left open
	return a.readJobs()
}

// readJobs reads the jobs off the UI thread: the health command takes a moment.
func (a App) readJobs() (tea.Model, tea.Cmd) {
	a.jobsSeq++
	a.jobsReadAt, a.jobsReading = time.Now(), true
	seq, cfg, home := a.jobsSeq, a.cfg.Jobs, a.taskHome
	return a, func() tea.Msg {
		l, err := controller.ListJobs(context.Background(), cfg, home)
		return jobsMsg{listing: l, seq: seq, err: err}
	}
}

// jobsDue reports whether to read the jobs again for the header, which happens while no one asks for them.
// One the owner just started is followed closely while they look at the list.
func (a App) jobsDue(now time.Time) bool {
	wait := 5 * time.Minute
	if a.jobFollowed != "" && a.currentView == viewJobs {
		wait = 3 * time.Second
	}
	return !a.jobsReading && now.Sub(a.jobsReadAt) >= wait
}

// showJobs puts a reading on the Jobs view when that is open, and its problems in the header. A reading that fell short
// does not say that a job recovered, so the header keeps counting it.
func (a *App) showJobs(msg jobsMsg) {
	if a.currentView == viewJobs {
		a.jobsView.SetListing(msg.listing, msg.err)
	}
	bad := map[string]jobs.State{}
	if msg.err != nil || msg.listing.Warning != "" {
		maps.Copy(bad, a.jobsBad)
	}
	for _, j := range msg.listing.Jobs {
		if controller.JobNeedsALook(j) {
			bad[j.Label] = j.State
		} else if j.Paused {
			delete(bad, j.Label)
		}
		if j.Name == a.jobFollowed && !j.Running {
			a.jobFollowed = ""
		}
	}
	a.jobsBad = bad
	failed, overdue := 0, 0
	for _, state := range bad {
		if state == jobs.Failed {
			failed++
		} else {
			overdue++
		}
	}
	a.headerView.SetJobs(failed, overdue)
}

func (a App) readJobLog(name string) (tea.Model, tea.Cmd) {
	if name == "" {
		return a, nil
	}
	a.jobLogSeq++
	seq, cfg, home := a.jobLogSeq, a.cfg.Jobs, a.taskHome
	return a, func() tea.Msg {
		log, err := controller.JobLog(context.Background(), cfg, home, name, jobLogLines)
		return jobLogMsg{name: name, seq: seq, log: log, err: err}
	}
}

// jobsKey is a key on the Jobs view.
func (a App) jobsKey(key string) (tea.Model, tea.Cmd) {
	switch open := a.jobsView.LogOf(); {
	case key == "enter" && open == "":
		return a.readJobLog(a.jobsView.OpenLog())
	case key == "r" && open != "":
		return a.readJobLog(open)
	case key == "r":
		return a.readJobs()
	case (key == "R" || key == "p") && open == "":
		j, ok := a.jobsView.Selected()
		switch {
		case !ok:
			return a, nil
		case key == "R":
			a.jobAsked, a.statusHint, a.stickyHint = j.Name, "Run "+j.Name+" now? y:run  n:cancel", true
			return a, nil
		case j.Paused:
			return a.actOnJob(j.Name, controller.JobResume)
		}
		return a.actOnJob(j.Name, controller.JobPause)
	}
	a.jobsView.HandleKey(key)
	return a, nil
}

// jobActedMsg is what came of running, pausing or resuming a job.
type jobActedMsg struct {
	name string
	act  controller.JobAction
	said string
	err  error
}

// answerJobRun takes the owner's answer to "Run it now?": y runs it, any other key cancels.
func (a App) answerJobRun(key string) (tea.Model, tea.Cmd) {
	name := a.jobAsked
	a.jobAsked = ""
	if key != "y" || a.currentView != viewJobs {
		a.statusHint = "Cancelled"
		return a, nil
	}
	return a.actOnJob(name, controller.JobRun)
}

func (a App) actOnJob(name string, act controller.JobAction) (tea.Model, tea.Cmd) {
	a.statusHint = "Working on it…"
	a.actionBusy++
	cfg, home := a.cfg.Jobs, a.taskHome
	return a, func() tea.Msg {
		said, err := controller.ActOnJob(context.Background(), cfg, home, name, act)
		return jobActedMsg{name, act, said, err}
	}
}

// jobActed says what an action did, and reads the jobs again.
func (a App) jobActed(msg jobActedMsg) (tea.Model, tea.Cmd) {
	a.actionBusy = max(0, a.actionBusy-1)
	a.statusHint, a.stickyHint = msg.said, true // until the next key
	if msg.act == controller.JobRun && msg.err == nil {
		a.jobFollowed = msg.name
	}
	if msg.err != nil {
		a.statusHint = msg.err.Error()
	}
	return a.readJobs()
}
