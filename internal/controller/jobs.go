package controller

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/jobs"
	"github.com/zanetworker/aimux/internal/mcpproxy"
)

// ListJobs reads the launchd jobs on this machine, the ones to look at first on top. It changes nothing.
func ListJobs(ctx context.Context, cfg config.JobsConfig, home string) (jobs.Listing, error) {
	return launchdJobs(cfg, home).List(ctx)
}

// JobLog reads the last lines of a job's log, safe to print on a terminal.
func JobLog(ctx context.Context, cfg config.JobsConfig, home, name string, lines int) (jobs.Log, error) {
	return launchdJobs(cfg, home).Log(ctx, name, lines)
}

func launchdJobs(cfg config.JobsConfig, home string) *jobs.Launchd {
	health := make([]string, len(cfg.Launchd.HealthCommand))
	for i, word := range cfg.Launchd.HealthCommand {
		if rest, ok := strings.CutPrefix(word, "~/"); ok {
			word = filepath.Join(home, rest)
		}
		health[i] = word
	}
	return &jobs.Launchd{Dir: filepath.Join(home, "Library", "LaunchAgents"), Prefixes: cfg.Launchd.LabelPrefixes, HealthCommand: health, HealthDir: home}
}

// NoJobs is what a frontend says when there is nothing to list.
const NoJobs = "No launchd jobs in ~/Library/LaunchAgents. aimux lists launchd jobs, which are macOS only."

// JobTally is how many jobs there are and how many of each kind, problems first: ["7 failed", "36 ok", "5 running"].
func JobTally(l jobs.Listing) (total string, parts []string) {
	count, running := map[jobs.State]int{}, 0
	for _, j := range l.Jobs {
		count[j.State]++
		if j.Running {
			running++
		}
	}
	for _, s := range jobs.States {
		if count[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count[s], s))
		}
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
