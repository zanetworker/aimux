package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/jobs"
)

// sandboxJobName fits a launchd label, a folder and the start of a sandbox's name.
var sandboxJobName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,28}[a-z0-9])?$`)

// workspaceName is what OpenShell takes, with at most 19 characters.
var workspaceName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ApplyJobs gives the OpenShell jobs in the settings to launchd, takes back the ones no longer there, and says what
// it did. aimux is the program launchd starts, path the PATH it gets.
func ApplyJobs(ctx context.Context, cfg config.JobsConfig, home, aimux, path string) ([]string, error) {
	all, err := sandboxJobs(cfg, home)
	if err != nil {
		return nil, err
	}
	for i, j := range all { // not for a run: an earlier one can be finished without them
		if err := jobs.CheckInputs(j.Inputs); err != nil {
			return nil, fmt.Errorf("jobs.openshell[%d] (%s): %w", i, j.Name, err)
		}
	}
	if len(cfg.Openshell) > 0 {
		gateways, err := jobs.Gateways(ctx, "")
		if err != nil {
			return nil, err
		}
		for i, c := range cfg.Openshell {
			if err := gateways.Has(c.Gateway); err != nil {
				return nil, fmt.Errorf("jobs.openshell[%d] (%s): %w", i, c.Name, err)
			}
		}
	}
	want := make([]jobs.Scheduled, len(cfg.Openshell))
	for i, c := range cfg.Openshell {
		want[i] = jobs.Scheduled{Name: c.Name, When: c.Schedule}
	}
	in := jobs.Installer{Launchd: launchdJobs(cfg, home), LogDir: filepath.Join(home, ".aimux", "logs", "jobs"),
		Dir: filepath.Join(home, ".aimux", "jobs"), Aimux: aimux, Path: path}
	return in.Apply(ctx, want)
}

// ExecJob runs an OpenShell job once and waits for its end; out gets what happens and then the job's own output.
func ExecJob(ctx context.Context, cfg config.JobsConfig, home, name string, out io.Writer) error {
	cfg.Openshell = slices.DeleteFunc(slices.Clone(cfg.Openshell), func(c config.OpenshellJobConfig) bool { return c.Name != name })
	all, err := sandboxJobs(cfg, home) // only this one: a mistake in another job must not stop it
	if err != nil {
		return err
	}
	if len(all) == 0 {
		return fmt.Errorf("%w in jobs.openshell in ~/.aimux/config.yaml: %s", jobs.ErrNoJob, name)
	}
	r := jobs.SandboxRunner{Dir: filepath.Join(home, ".aimux", "jobs"), Out: out}
	return r.Run(ctx, all[0])
}

// sandboxJobs are the OpenShell jobs in the settings, or what is wrong with them.
func sandboxJobs(cfg config.JobsConfig, home string) ([]jobs.SandboxJob, error) {
	all := make([]jobs.SandboxJob, 0, len(cfg.Openshell))
	for i, c := range cfg.Openshell {
		bad := func(err error) error { return fmt.Errorf("jobs.openshell[%d] (%s): %w", i, c.Name, err) }
		switch {
		case !sandboxJobName.MatchString(c.Name):
			return nil, bad(errors.New("the name needs 1 to 30 small letters, digits and dashes"))
		case slices.ContainsFunc(all, func(j jobs.SandboxJob) bool { return j.Name == c.Name }):
			return nil, bad(errors.New("this name is there twice"))
		case c.Gateway == "":
			return nil, bad(errors.New("it needs a gateway, one that `openshell gateway list` names"))
		case c.Workspace != "" && (len(c.Workspace) > 19 || !workspaceName.MatchString(c.Workspace)):
			return nil, bad(errors.New("the workspace needs 1 to 19 small letters, digits and single dashes"))
		case c.Image == "":
			return nil, bad(errors.New("it needs an image"))
		case len(c.Command) == 0:
			return nil, bad(errors.New("it needs a command"))
		case c.Schedule == "":
			return nil, bad(errors.New("it needs a schedule"))
		}
		j := jobs.SandboxJob{Name: c.Name, Gateway: c.Gateway, Workspace: c.Workspace, Image: c.Image, Command: c.Command,
			Providers: c.Providers, After: atHome(home, c.After)}
		names := map[string]bool{}
		for _, path := range atHome(home, c.Inputs) {
			path = filepath.Clean(path)
			name := filepath.Base(path)
			switch {
			case !filepath.IsAbs(path) || path == "/":
				return nil, bad(errors.New("its inputs need whole paths, ones that start with / or ~/"))
			case names[name]:
				return nil, bad(fmt.Errorf("two of its inputs are called %s, and they go to one folder", name))
			}
			names[name] = true
			j.Inputs = append(j.Inputs, path)
		}
		if len(j.After) > 0 && !filepath.IsAbs(j.After[0]) {
			// A path would be looked for in the results, which come from the sandbox, and a bare name on a PATH that can change.
			return nil, bad(errors.New("the program in `after` needs a whole path, one that starts with / or ~/"))
		}
		if c.Policy != "" {
			j.Policy = atHome(home, []string{c.Policy})[0]
			if !filepath.IsAbs(j.Policy) { // launchd starts the job in another folder than you
				return nil, bad(errors.New("its policy needs a whole path, one that starts with / or ~/"))
			}
			if _, err := os.Stat(j.Policy); err != nil {
				return nil, bad(fmt.Errorf("its policy: %w", err))
			}
		}
		if c.Timeout != "" {
			var err error
			if j.Timeout, err = time.ParseDuration(c.Timeout); err != nil || j.Timeout <= 0 {
				return nil, bad(fmt.Errorf("the timeout %q is not a time like 90m or 3h", c.Timeout))
			}
		}
		all = append(all, j)
	}
	return all, nil
}
