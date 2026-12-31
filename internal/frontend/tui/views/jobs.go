package views

import (
	"cmp"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/jobs"
)

var jobStateStyles = map[jobs.State]lipgloss.Style{
	jobs.Failed: taskFailedStyle, jobs.Overdue: taskFailedStyle, jobs.Waiting: taskActiveStyle,
	jobs.Unknown: taskPendingStyle, jobs.OK: taskCompletedStyle, jobs.Off: taskPendingStyle,
}

// JobsView is the recurring jobs in a list, what went wrong with the selected one under it, and a job's log.
type JobsView struct {
	listing       jobs.Listing
	read          bool
	err           string
	cursor        int
	logOf         string // the job whose log is open or on its way; "" on the list
	log           *jobs.Log
	logErr        string
	up            int // lines the open log is scrolled up from its end
	width, height int
}

func NewJobsView() *JobsView { return &JobsView{} }

func (v *JobsView) SetSize(w, h int) { v.width, v.height = w, h }

// SetListing shows a new reading, the cursor staying on its job.
func (v *JobsView) SetListing(l jobs.Listing, err error) {
	v.read, v.err = true, ""
	if err != nil { // what was read before would pass for current
		v.listing, v.err = jobs.Listing{}, plain(err.Error())
		return
	}
	was, _ := v.Selected()
	v.listing = l
	v.cursor = max(0, min(v.cursor, len(l.Jobs)-1))
	for i, j := range l.Jobs {
		if j.Label == was.Label {
			v.cursor = i
		}
	}
}

// Selected is the job under the cursor.
func (v *JobsView) Selected() (jobs.Job, bool) {
	if v.cursor < 0 || v.cursor >= len(v.listing.Jobs) {
		return jobs.Job{}, false
	}
	return v.listing.Jobs[v.cursor], true
}

// OpenLog goes to the log of the selected job, which SetLog brings; it returns the job's name, "" with none.
func (v *JobsView) OpenLog() string {
	j, _ := v.Selected()
	v.logOf, v.log, v.logErr, v.up = j.Name, nil, "", 0
	return v.logOf
}

// LogOf is the job whose log is open, "" on the list.
func (v *JobsView) LogOf() string { return v.logOf }

// SetLog shows a job's log, unless the owner went back or on to another job meanwhile.
func (v *JobsView) SetLog(name string, log jobs.Log, err error) {
	if name != v.logOf {
		return
	}
	v.log, v.logErr = &log, ""
	if err != nil {
		v.log, v.logErr = nil, plain(err.Error())
	}
}

// Back leaves an open log for the list; false when the list is showing.
func (v *JobsView) Back() bool {
	open := v.logOf != ""
	v.logOf, v.log = "", nil
	return open
}

// HandleKey moves in the list, or scrolls the open log.
func (v *JobsView) HandleKey(key string) {
	page := max(1, v.logRows()/2)
	all := len(v.listing.Jobs) + len(v.logLines()) // more than either can move
	by := map[string]int{"j": 1, "down": 1, "k": -1, "up": -1, "d": page, "u": -page, "G": all, "g": -all}[key]
	if v.logOf != "" {
		v.up = max(0, min(min(v.up, v.maxUp())-by, v.maxUp()))
		return
	}
	v.cursor = max(0, min(v.cursor+by, len(v.listing.Jobs)-1))
}

// logLines is the open log as it is drawn: long lines wrapped, since the end of one can be what went wrong.
func (v *JobsView) logLines() []string {
	if v.log == nil {
		return nil
	}
	return strings.Split(ansi.Wrap(strings.Join(v.log.Lines, "\n"), max(20, v.width-4), ""), "\n")
}

// maxUp is how far up the open log scrolls: less than before once it was rotated or the terminal grew.
func (v *JobsView) maxUp() int { return max(0, len(v.logLines())-v.logRows()) }

// logRows is the room an open log has under its title and a blank line.
func (v *JobsView) logRows() int { return max(1, v.height-2) }

func (v *JobsView) View() string {
	switch {
	case v.logOf != "":
		return v.logView()
	case !v.read:
		return profileDimStyle.Render("  Reading the jobs...")
	case v.err != "":
		return v.wrapped(v.err)
	}
	return v.listView()
}

func (v *JobsView) wrapped(text string) string {
	return "  " + strings.Join(wrapPlain(text, max(20, v.width-4)), "\n  ")
}

func (v *JobsView) logView() string {
	title := "  " + profileNameStyle.Render(v.logOf)
	switch {
	case v.logErr != "":
		return title + "\n\n" + v.wrapped(v.logErr)
	case v.log == nil:
		return title + "\n\n" + profileDimStyle.Render("  Reading the log...")
	case len(v.log.Lines) == 0:
		return title + "\n\n" + profileDimStyle.Render("  The log is empty.")
	}
	log := v.logLines()
	end := len(log) - min(v.up, v.maxUp())
	lines := []string{title + "  " + profileDimStyle.Render(fit(v.log.Path, max(0, v.width-lipgloss.Width(title)-2))), ""}
	for _, l := range log[max(0, end-v.logRows()):end] {
		lines = append(lines, "  "+l)
	}
	return strings.Join(lines, "\n")
}

func (v *JobsView) listView() string {
	if len(v.listing.Jobs) == 0 {
		return v.wrapped(controller.NoJobs)
	}
	total, tally := controller.JobTally(v.listing)
	head := []string{"  " + profileNameStyle.Render(total) + "  " + profileDimStyle.Render(strings.Join(tally, " · "))}
	if v.listing.Warning != "" {
		warning := strings.Split(v.wrapped(v.listing.Warning), "\n")
		if len(warning) > 3 { // the jobs keep their room
			warning = append(warning[:2], "  …")
		}
		head = append(head, warning...)
	}
	j, _ := v.Selected()
	foot := []string{""}
	for _, text := range []string{j.Problem, j.Description} {
		if text != "" {
			foot = append(foot, strings.Split(v.wrapped(text), "\n")...)
		}
	}
	if len(foot) > 5 { // the log has the rest
		foot = append(foot[:4], "  …")
	}
	name := len("JOB")
	for _, j := range v.listing.Jobs {
		name = max(name, lipgloss.Width(j.Name))
	}
	name = min(name, max(10, v.width-45))
	cols := func(state, job, last, when string) string {
		return state + "  " + fit(job, name) + "  " + fit(last, 8) + "  " + when
	}
	lines := append(head, "", profileDimStyle.Render("  "+cols(fit("STATE", 7), "JOB", "LAST RUN", "SCHEDULE")))
	now := time.Now()
	rows := max(1, v.height-len(lines)-len(foot))
	top := max(0, min(v.cursor-rows/2, len(v.listing.Jobs)-rows))
	for i, j := range v.listing.Jobs[top:min(top+rows, len(v.listing.Jobs))] {
		state, last, when := fit(controller.JobWord(j), 7), controller.JobLastRun(j, now), cmp.Or(j.Schedule, "-")
		if top+i == v.cursor {
			lines = append(lines, profileSelectedStyle.Render(fit("> "+cols(state, j.Name, last, when), max(20, v.width-1))))
			continue
		}
		lines = append(lines, "  "+cols(jobStateStyles[j.State].Render(state), j.Name, last, when))
	}
	return strings.Join(append(lines, foot...), "\n")
}
