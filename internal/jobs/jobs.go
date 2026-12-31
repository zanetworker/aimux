// Package jobs reads the recurring jobs on this machine: what there is, when each last ran, whether it worked and
// what it logged. It also starts, pauses and resumes one.
package jobs

import (
	"errors"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// State is how a job stands.
type State string

const (
	Failed  State = "failed"
	Overdue State = "overdue"
	Waiting State = "waiting" // for power, or for its turn
	Unknown State = "unknown" // nothing says how it went, or it has not run since login
	OK      State = "ok"
	Off     State = "off" // launchd does not have it, so it will not start
)

// States is every state, what to look at first on top.
var States = []State{Failed, Overdue, Waiting, Unknown, OK, Off}

// Job is a recurring command and how its last run went.
type Job struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	State       State  `json:"state"`
	Running     bool   `json:"running"` // a process of it runs now; its State is still the last run's
	Schedule    string `json:"schedule,omitempty"`
	LastRun     string `json:"last_run,omitempty"` // local time, 2006-01-02 15:04
	Paused      bool   `json:"paused,omitempty"`   // the owner turned it off; its State is Off
	Problem     string `json:"problem,omitempty"`
	Description string `json:"description,omitempty"`
	LogPath     string `json:"log,omitempty"`
}

// Listing is every job, the ones to look at first on top.
type Listing struct {
	Jobs    []Job  `json:"jobs"`
	Warning string `json:"warning,omitempty"` // why the health command said nothing
}

// Log is the end of a job's log, its lines safe to print on a terminal.
type Log struct {
	Job   string   `json:"job"`
	Path  string   `json:"path"`
	Lines []string `json:"lines"`
}

// ErrNoJob is a name no job has.
var ErrNoJob = errors.New("no such job")

// ErrNoLog is a job that writes no log anyone names.
var ErrNoLog = errors.New("it has written no log that aimux can find")

// clean is text from a log or a script made safe to show on one terminal line: jobs log model output and web text,
// which must not recolor, clear or retitle the terminal.
func clean(s string) string {
	return strings.TrimRight(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(ansi.Strip(s), "")), " ")
}
