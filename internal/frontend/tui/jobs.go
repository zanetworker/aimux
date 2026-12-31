package tui

import (
	"context"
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
	a.jobsReadAt = time.Now()
	seq, cfg, home := a.jobsSeq, a.cfg.Jobs, a.taskHome
	return a, func() tea.Msg {
		l, err := controller.ListJobs(context.Background(), cfg, home)
		return jobsMsg{listing: l, seq: seq, err: err}
	}
}

// jobsDue reports whether to read the jobs again for the header, which happens while no one asks for them.
func (a App) jobsDue(now time.Time) bool { return now.Sub(a.jobsReadAt) >= 5*time.Minute }

// showJobs puts a reading on the Jobs view when that is open, and its problems in the header. A reading that fell short
// does not say a job recovered, so the header's counts only go up on it.
func (a *App) showJobs(msg jobsMsg) {
	if a.currentView == viewJobs {
		a.jobsView.SetListing(msg.listing, msg.err)
	}
	failed, overdue := 0, 0
	for _, j := range msg.listing.Jobs {
		switch j.State {
		case jobs.Failed:
			failed++
		case jobs.Overdue:
			overdue++
		}
	}
	if msg.err != nil || msg.listing.Warning != "" {
		failed, overdue = max(failed, a.jobsFailed), max(overdue, a.jobsOverdue)
	}
	a.jobsFailed, a.jobsOverdue = failed, overdue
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
	}
	a.jobsView.HandleKey(key)
	return a, nil
}
