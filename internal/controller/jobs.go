package controller

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/jobs"
	"github.com/zanetworker/aimux/internal/mcpproxy"
)

// ListJobs reads the launchd jobs on this machine, the ones to look at first on top. It changes nothing.
func ListJobs(ctx context.Context, cfg config.JobsConfig, home string) (jobs.Listing, error) {
	l, err := launchdJobs(cfg, home).List(ctx)
	for i, j := range l.Jobs {
		at := slices.IndexFunc(cfg.Openshell, func(c config.OpenshellJobConfig) bool { return jobs.OwnPrefix+c.Name == j.Label })
		if at >= 0 && j.Description == "" {
			l.Jobs[i].Description = "Runs in an OpenShell sandbox on the gateway " + cfg.Openshell[at].Gateway + "."
		}
	}
	return l, err
}

// JobLog reads the last lines of a job's log, safe to print on a terminal.
func JobLog(ctx context.Context, cfg config.JobsConfig, home, name string, lines int) (jobs.Log, error) {
	return launchdJobs(cfg, home).Log(ctx, name, lines)
}

// JobAction is what a frontend can do to a job.
type JobAction string

const (
	JobRun    JobAction = "run"
	JobPause  JobAction = "pause"
	JobResume JobAction = "resume"
)

// JobActsRemotely reports whether a paired phone may act on this job. An OpenShell job goes by its label only: aimux
// gives it the short name that another job may have had when the owner listed that name.
func JobActsRemotely(cfg config.JobsConfig, name, label string) bool {
	return slices.Contains(cfg.RemoteRun, label) || (slices.Contains(cfg.RemoteRun, name) && !strings.HasPrefix(label, jobs.OwnPrefix))
}

// ActOnJobRemotely is ActOnJob for a phone: only on a job the owner listed, and by its label, which is what the audit
// log gets and what cannot come to mean another job.
func ActOnJobRemotely(ctx context.Context, cfg config.JobsConfig, home, label string, act JobAction) (string, error) {
	l := launchdJobs(cfg, home)
	l.LabelOnly = true
	name, _, err := l.Named(ctx, label)
	if err != nil {
		return "", err
	}
	if !JobActsRemotely(cfg, name, label) {
		return "", jobs.ErrNotRemote
	}
	return actOnJob(ctx, l, label, name, act)
}

// ActOnJob starts, pauses or resumes the job with this name or label and says what happened, in a sentence.
func ActOnJob(ctx context.Context, cfg config.JobsConfig, home, name string, act JobAction) (string, error) {
	return actOnJob(ctx, launchdJobs(cfg, home), name, name, act)
}

// ActOnListedJob is ActOnJob for a job picked from a list, which can be old by now: the name may mean another job.
func ActOnListedJob(ctx context.Context, cfg config.JobsConfig, home string, j jobs.Job, act JobAction) (string, error) {
	l := launchdJobs(cfg, home)
	l.LabelOnly = true
	return actOnJob(ctx, l, j.Label, j.Name, act)
}

// actOnJob acts on job and calls it name in what it says.
func actOnJob(ctx context.Context, l *jobs.Launchd, job, name string, act JobAction) (said string, err error) {
	switch act {
	case JobRun:
		said, err = name+" started.", l.Run(ctx, job)
	case JobPause:
		said, err = name+" is paused. It will not start until you resume it.", l.Pause(ctx, job)
	case JobResume:
		var starts bool
		starts, err = l.Resume(ctx, job)
		said = name + " is on again. It starts at its next time."
		if starts {
			said = name + " is on again. It also started now, as its job file asks."
		}
	default:
		err = fmt.Errorf("unknown action %q", act)
	}
	if err != nil {
		return "", err
	}
	return said, nil
}

func launchdJobs(cfg config.JobsConfig, home string) *jobs.Launchd {
	return &jobs.Launchd{Dir: filepath.Join(home, "Library", "LaunchAgents"), Prefixes: cfg.Launchd.LabelPrefixes,
		HealthCommand: atHome(home, cfg.Launchd.HealthCommand), HealthDir: home,
		LockPath: filepath.Join(home, ".aimux", "jobs.lock")}
}

// atHome puts the home folder in place of ~/ at the start of each word.
func atHome(home string, words []string) []string {
	out := make([]string, len(words))
	for i, word := range words {
		if rest, ok := strings.CutPrefix(word, "~/"); ok {
			word = filepath.Join(home, rest)
		}
		out[i] = word
	}
	return out
}

// NoJobs is what a frontend says when there is nothing to list.
const NoJobs = "No launchd jobs in ~/Library/LaunchAgents. aimux lists launchd jobs, which are macOS only."

// JobTally is how many jobs there are and how many of each kind, problems first: ["7 failed", "36 ok", "5 running"].
func JobTally(l jobs.Listing) (total string, parts []string) {
	count, running, paused := map[jobs.State]int{}, 0, 0
	for _, j := range l.Jobs {
		if j.Paused {
			paused++
		} else {
			count[j.State]++
		}
		if j.Running {
			running++
		}
	}
	for _, s := range jobs.States {
		if count[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count[s], s))
		}
	}
	if paused > 0 {
		parts = append(parts, fmt.Sprintf("%d paused", paused))
	}
	if running > 0 {
		parts = append(parts, fmt.Sprintf("%d running", running))
	}
	if len(l.Jobs) == 1 {
		return "1 job", parts
	}
	return fmt.Sprintf("%d jobs", len(l.Jobs)), parts
}

// JobNeedsALook reports whether a job is one the owner should read about.
func JobNeedsALook(j jobs.Job) bool { return j.State == jobs.Failed || j.State == jobs.Overdue }

// JobWord is a job's state in one word: a job that is fine and runs now is "running".
func JobWord(j jobs.Job) string {
	if j.State == jobs.OK && j.Running {
		return "running"
	}
	if j.Paused {
		return "paused"
	}
	return string(j.State)
}

// JobLastRun is how long ago a job last ran: "now" while it runs, "-" when nothing says.
func JobLastRun(j jobs.Job, now time.Time) string {
	if j.Running {
		return "now"
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", j.LastRun, time.Local)
	if err != nil {
		return cmp.Or(j.LastRun, "-")
	}
	if now.Sub(at) < time.Minute { // the time is in whole minutes
		return "just now"
	}
	return mcpproxy.Ago(now, at)
}
