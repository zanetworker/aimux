package controller

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/jobs"
)

func sandboxedJobs() config.JobsConfig {
	return config.JobsConfig{Openshell: []config.OpenshellJobConfig{{Name: "research", Gateway: "box", Image: "img:1",
		Schedule: "Sun 01:00", Command: []string{"/jobs/run"}, Policy: "~/p.yaml", After: []string{"~/bin/publish", "now"}, Workspace: "nightly-builds-team", Inputs: []string{"~/in/", "~/p.yaml"}, Timeout: "90m"}}}
}

func TestApplyJobs_SaysWhichInputIsNotThere(t *testing.T) {
	cfg, home := sandboxedJobs(), t.TempDir()
	cfg.Openshell[0].Policy, cfg.Openshell[0].Inputs = "", []string{"/no/such/file"}
	if _, err := ApplyJobs(t.Context(), cfg, home, "/bin/aimux", ""); err == nil || !strings.Contains(err.Error(), "research") || !strings.Contains(err.Error(), "/no/such/file") {
		t.Errorf("err = %v", err)
	}
	if _, err := sandboxJobs(cfg, home); err != nil { // an earlier run can still be finished without it
		t.Errorf("err = %v", err)
	}
}

func TestSandboxJob_ReadsTheSettings(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "p.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "in", "p.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	all, err := sandboxJobs(sandboxedJobs(), home)
	if err != nil {
		t.Fatal(err)
	}
	j := all[0]
	if j.Policy != filepath.Join(home, "p.yaml") || j.After[0] != filepath.Join(home, "bin", "publish") || j.Timeout.Minutes() != 90 || j.Workspace != "nightly-builds-team" {
		t.Errorf("%+v", j)
	}
	if !slices.Equal(j.Inputs, []string{filepath.Join(home, "in"), filepath.Join(home, "p.yaml")}) {
		t.Errorf("inputs %q", j.Inputs)
	}
	for wrong, change := range map[string]func(*config.OpenshellJobConfig){
		"workspace":   func(c *config.OpenshellJobConfig) { c.Workspace = "a b; rm" },
		"19":          func(c *config.OpenshellJobConfig) { c.Workspace = "twenty-letters-long-" + "x" },
		"dashes":      func(c *config.OpenshellJobConfig) { c.Workspace = "a--b" },
		"name":        func(c *config.OpenshellJobConfig) { c.Name = "../up" },
		"gateway":     func(c *config.OpenshellJobConfig) { c.Gateway = "" },
		"image":       func(c *config.OpenshellJobConfig) { c.Image = "" },
		"command":     func(c *config.OpenshellJobConfig) { c.Command = nil },
		"schedule":    func(c *config.OpenshellJobConfig) { c.Schedule = "" },
		"timeout":     func(c *config.OpenshellJobConfig) { c.Timeout = "-5m" },
		"policy":      func(c *config.OpenshellJobConfig) { c.Policy = "/no/such/file" },
		"~/":          func(c *config.OpenshellJobConfig) { c.Policy = "policies/p.yaml" },
		"whole paths": func(c *config.OpenshellJobConfig) { c.Inputs = []string{"notes"} },
		"two of":      func(c *config.OpenshellJobConfig) { c.Inputs = []string{"~/p.yaml", "~/in/p.yaml"} },
		"after":       func(c *config.OpenshellJobConfig) { c.After = []string{"./publish"} },
		"in `after`":  func(c *config.OpenshellJobConfig) { c.After = []string{"publish"} },
	} {
		cfg := sandboxedJobs()
		change(&cfg.Openshell[0])
		if _, err := sandboxJobs(cfg, home); err == nil || !strings.Contains(err.Error(), wrong) {
			t.Errorf("a wrong %s: %v", wrong, err)
		}
	}
	none := sandboxedJobs()
	none.Openshell[0].Timeout = "0s"
	if _, err := sandboxJobs(none, home); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Errorf("no time at all: %v", err)
	}
	twice := sandboxedJobs()
	twice.Openshell = append(twice.Openshell, twice.Openshell[0])
	if _, err := sandboxJobs(twice, home); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("one name twice: %v", err)
	}
}

func TestExecJob_NoSuchJob(t *testing.T) {
	if err := ExecJob(context.Background(), config.JobsConfig{}, t.TempDir(), "nope", &bytes.Buffer{}); !errors.Is(err, jobs.ErrNoJob) {
		t.Errorf("err = %v", err)
	}
}

func TestListJobs_SaysWhereASandboxedJobRuns(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "com.aimux.job.research.plist"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir()) // no launchctl
	l, err := ListJobs(context.Background(), sandboxedJobs(), home)
	if err != nil || len(l.Jobs) != 1 || l.Jobs[0].Description != "Runs in an OpenShell sandbox on the gateway box." {
		t.Errorf("%+v, %v", l.Jobs, err)
	}
}

func TestExecJob_AnotherJobsMistakeIsNotInTheWay(t *testing.T) {
	cfg := config.JobsConfig{Openshell: []config.OpenshellJobConfig{
		{Name: "broken"},
		{Name: "research", Gateway: "typo", Image: "img:1", Schedule: "Sun 01:00", Command: []string{"/run"}},
	}}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "openshell"), []byte("#!/bin/sh\necho '[{\"name\":\"box\",\"is_remote\":false}]'\n"), 0o700); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	home := t.TempDir()
	if err := ExecJob(context.Background(), cfg, home, "research", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), `no gateway "typo"`) {
		t.Errorf("err = %v", err)
	}
	cfg.Openshell = cfg.Openshell[1:]
	if _, err := ApplyJobs(context.Background(), cfg, home, "/bin/aimux", ""); err == nil || !strings.Contains(err.Error(), `(research): there is no gateway "typo"`) {
		t.Errorf("apply took a gateway that is not there: %v", err)
	}
}

func TestJobActsRemotely_AnOwnJobGoesByItsLabel(t *testing.T) {
	cfg := config.JobsConfig{RemoteRun: []string{"backup"}} // meant for com.me.backup
	if !JobActsRemotely(cfg, "backup", "com.me.backup") || JobActsRemotely(cfg, "backup", "com.aimux.job.backup") {
		t.Error("a name given for one job lets the phone act on another")
	}
	cfg.RemoteRun = []string{"com.aimux.job.backup"}
	if !JobActsRemotely(cfg, "backup", "com.aimux.job.backup") {
		t.Error("its label does not count")
	}
}

func TestApplyJobs_TakingBackTheLastJobNeedsNoOpenShell(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte("#!/bin/sh\n"), 0o700); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin) // no openshell
	if did, err := ApplyJobs(context.Background(), config.JobsConfig{}, t.TempDir(), "/bin/aimux", bin); err != nil || len(did) != 0 {
		t.Errorf("%q, %v", did, err)
	}
}
