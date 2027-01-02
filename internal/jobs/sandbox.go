package jobs

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// SandboxOut is where a job leaves its results in the sandbox; its command finds it in AIMUX_OUT.
const SandboxOut = "/sandbox/out"

// sandboxIn is where a job finds its inputs; its command finds it in AIMUX_IN.
const sandboxIn = "/sandbox/in"

// sandboxShell runs the job's command with its output in a file beside the results: OpenShell does not keep it. OpenShell
// takes files only once the sandbox runs, so the command waits for its inputs, an hour at most: the Mac can fall asleep.
const sandboxShell = `mkdir -p "$AIMUX_OUT" && exec >"$AIMUX_OUT/log" 2>&1 || exit 1
left=${AIMUX_IN_WAIT:-3600}
while [ -n "$AIMUX_READY" ] && [ ! -e "$AIMUX_READY" ]; do
  [ "$left" -gt 0 ] || { echo "aimux: the input files did not come"; exit 1; }
  left=$((left - 1)); sleep 1
done
exec "$@"`

// maxLogCopy is how much of the end of a run's log goes into the job's own log on the Mac.
const maxLogCopy = 1 << 20

// SandboxJob is a job whose runs happen in an OpenShell sandbox, one new sandbox each.
type SandboxJob struct {
	Name      string
	Gateway   string // an `openshell gateway list` name
	Workspace string // the gateway's "default" one when empty
	Image     string // needs /bin/sh and tar
	Command   []string
	Policy    string
	Providers []string
	Inputs    []string      // files and folders on the Mac that each run gets a copy of, by whole path
	After     []string      // runs on the Mac in the folder with the results, once the command ended with 0
	Timeout   time.Duration // how long to wait for a run, and then for After; 3 hours when 0
}

// SandboxRunner runs one job to its end: it starts the sandbox, waits, brings the results home and publishes them.
// It writes down each step, so when it is stopped halfway the next one picks the run up and does not repeat it.
type SandboxRunner struct {
	Dir       string // holds a folder for each job, and in it one for each run
	OpenShell string
	Poll      time.Duration
	Keep      int // finished runs to keep for each job; 10 when 0
	Out       io.Writer
}

// sandboxRun is what is written down about one run, in run.json in its folder.
type sandboxRun struct {
	Sandbox   string    `json:"sandbox"`         // its name, ours alone
	ID        string    `json:"id,omitempty"`    // the gateway's id for it, once known
	Token     string    `json:"token,omitempty"` // a label on the sandbox that says it is this run's, until ID is known
	Gateway   string    `json:"gateway"`
	Workspace string    `json:"workspace,omitempty"`
	Started   time.Time `json:"started"`
	Exit      *int      `json:"exit_code,omitempty"`
	Collected bool      `json:"collected"`          // the results are here
	Logged    bool      `json:"logged,omitempty"`   // its output is in the job's log
	Released  bool      `json:"released,omitempty"` // its sandbox is gone, or the owner was told to delete it
	Done      bool      `json:"done"`               // published too, or there is nothing to publish
	Problem   string    `json:"problem,omitempty"`
	Refused   bool      `json:"refused,omitempty"` // the results were not fit to publish
	After     []string  `json:"after,omitempty"`   // the command its results are for
	Inputs    []string  `json:"inputs,omitempty"`
	Sent      bool      `json:"sent,omitempty"`   // the inputs are in the sandbox
	Marked    bool      `json:"marked,omitempty"` // and so is the mark that says so, which the command waits for

	dir string
	own bool // this start made its sandbox, so it may send the inputs
}

// tokenLabel is the label with a run's token.
const tokenLabel = "aimux.run"

// errNoSandbox is a sandbox the gateway does not have.
var errNoSandbox = errors.New("the gateway has no such sandbox")

// Run runs the job once and waits for its end. A run an earlier one left unfinished comes first: one that still goes
// on is joined and nothing new starts. An error says that the job failed, in words for its log.
func (r *SandboxRunner) Run(ctx context.Context, job SandboxJob) error {
	dir := filepath.Join(r.Dir, job.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := lock(filepath.Join(dir, "lock"))
	if err != nil {
		return err
	}
	defer unlock()
	defer r.prune(dir) // also after a failure: a job that keeps failing keeps no more runs than another
	runs, err := sandboxRuns(dir)
	if err != nil {
		return err
	}
	gateways, err := Gateways(ctx, r.OpenShell)
	if err != nil {
		return err
	}
	if err := gateways.Has(job.Gateway); err != nil { // before anything is written down that could never be finished
		return err
	}
	var left error // what an earlier run still misses; the next run goes on regardless
	runs = slices.DeleteFunc(runs, func(run *sandboxRun) bool { return run.Done })
	for _, old := range runs {
		if old.Exit != nil && !old.Collected { // cut off between the download and its note: the gateway is not needed
			if _, err := os.Stat(old.results()); err == nil {
				if err := r.collect(ctx, old); err != nil {
					return err
				}
			}
		}
		if err := gateways.Has(old.Gateway); err != nil && !old.Collected {
			if err := r.giveUp(old, err.Error()); err != nil {
				return err
			}
			continue
		}
		if old.unsent() {
			r.say("the earlier run %s was stopped before its inputs were there, so its command never began", old.Sandbox)
			if err := r.drop(ctx, old, "it was stopped before its inputs were there"); err != nil {
				return err
			}
			if !old.Done {
				left = fmt.Errorf("the sandbox of the earlier run %s is still to be deleted", old.Sandbox)
			}
			continue
		}
		seen, err := r.look(ctx, old)
		switch {
		case errors.Is(err, errNoSandbox) && !old.Collected:
			r.say("the sandbox %s of an earlier run is gone, and its results with it", old.Sandbox)
			old.Problem, old.Done = "the sandbox is gone", true
			if err := old.save(); err != nil {
				return err
			}
			continue
		case err != nil && !old.Collected: // starting another now could mean two at once
			return fmt.Errorf("ask about the run %s that was not finished: %w", old.Sandbox, err)
		case !old.Collected && seen.ended() == "":
			r.say("joining the run %s, which still goes on", old.Sandbox)
			return r.finish(ctx, job, old)
		}
		if err := r.finish(ctx, job, old); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.say("the earlier run %s: %v", old.Sandbox, err)
			if !old.Done {
				left = fmt.Errorf("the earlier run %s: %w", old.Sandbox, err)
			}
		}
	}
	waiting := 0
	for _, old := range runs {
		if !old.Done {
			waiting++
		}
	}
	if waiting >= r.keep() { // else a job that can never finish its runs collects them, and their sandboxes, without end
		return fmt.Errorf("%d earlier runs are not finished, so no new one was started; %w", waiting, left)
	}
	run, err := r.start(ctx, job, dir)
	if err != nil {
		return err
	}
	if err := r.finish(ctx, job, run); err != nil {
		return err
	}
	return left
}

func (r *SandboxRunner) keep() int { return cmp.Or(r.Keep, 10) }

// giveUp ends a run that cannot be finished. What there is of it stays where it is.
func (r *SandboxRunner) giveUp(run *sandboxRun, why string) error {
	where := "its sandbox can still be there"
	if run.Collected {
		where = "its results are in " + run.results()
	}
	r.say("giving up on the earlier run %s, %s: %s", run.Sandbox, where, why)
	run.Problem, run.Done = why, true
	return run.save()
}

// start writes the run down first and then asks for its sandbox, so a sandbox is never one nobody knows of.
func (r *SandboxRunner) start(ctx context.Context, job SandboxJob, dir string) (*sandboxRun, error) {
	if err := CheckInputs(job.Inputs); err != nil {
		return nil, err
	}
	now := time.Now()
	run := &sandboxRun{Token: rand.Text(), Gateway: job.Gateway, Workspace: job.Workspace, After: job.After, Inputs: job.Inputs, Started: now, Sandbox: sandboxName(job.Name)}
	run.dir, run.own = filepath.Join(dir, now.Format("20060102-150405.000")), true
	if err := os.Mkdir(run.dir, 0o700); err != nil {
		return nil, err
	}
	if err := run.save(); err != nil {
		return nil, err
	}
	r.say("starting %s on %s", run.Sandbox, job.Gateway)
	args := []string{"sandbox", "create", "--detach", "--name", run.Sandbox, "--label", "aimux.job=" + job.Name,
		"--label", tokenLabel + "=" + run.Token,
		"--no-auto-providers", "--from", job.Image, "--env", "AIMUX_OUT=" + SandboxOut, "-o", "json"}
	if len(job.Inputs) > 0 {
		args = append(args, "--env", "AIMUX_IN="+sandboxIn, "--env", "AIMUX_READY="+filepath.Dir(sandboxIn)+"/"+run.mark())
	}
	if job.Policy != "" {
		args = append(args, "--policy", job.Policy)
	}
	for _, p := range job.Providers {
		args = append(args, "--provider", p)
	}
	args = append(append(args, "--", "/bin/sh", "-c", sandboxShell, "sh"), job.Command...)
	made, createErr := r.ask(ctx, 20*time.Minute, run, args...)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if createErr == nil {
		var seen sandboxFacts
		if json.Unmarshal(made, &seen) == nil {
			run.ID = seen.ID
		}
		return run, run.save()
	}
	// A name that is taken is not this run's sandbox, and who may not make one in a workspace may not look there either.
	if said := createErr.Error(); strings.Contains(said, "already exists") || strings.Contains(said, "not a member of") {
		run.Problem, run.Done = createErr.Error(), true
		return nil, errors.Join(fmt.Errorf("the sandbox was not made: %w", createErr), run.save())
	}
	// The gateway goes on without its client, so the sandbox can be there all the same.
	switch _, err := r.look(ctx, run); {
	case errors.Is(err, errNoSandbox):
		run.Problem, run.Done = createErr.Error(), true
		return nil, errors.Join(fmt.Errorf("the sandbox was not made: %w", createErr), run.save())
	case err != nil:
		return nil, fmt.Errorf("it is not known whether the sandbox %s was made: %w", run.Sandbox, createErr)
	}
	return run, nil
}

// sandboxName is a name no other sandbox has: OpenShell takes 19 characters, the job's first ones and ten by chance.
func sandboxName(job string) string {
	return strings.TrimRight(job[:min(len(job), 8)], "-") + "-" + strings.ToLower(rand.Text()[:10])
}

// finish takes a run from where it is to its end.
func (r *SandboxRunner) finish(ctx context.Context, job SandboxJob, run *sandboxRun) error {
	if !run.Collected {
		if err := r.wait(ctx, job, run); err != nil {
			return err
		}
		if err := r.collect(ctx, run); err != nil {
			return err
		}
	}
	// Each of these can have been cut off, or fail, after the results came. Neither keeps the run from its end.
	if !run.Logged {
		err := r.copyLog(run)
		if run.Logged = err == nil; err != nil {
			r.say("could not copy the run's own log, which is with the results: %v", err)
		}
	}
	if !run.Released {
		run.Released = r.release(ctx, run)
	}
	if err := errors.Join(run.save(), ctx.Err()); err != nil {
		return err
	}
	if *run.Exit != 0 {
		run.Done = true
		return errors.Join(fmt.Errorf("the job failed in its sandbox with exit code %d", *run.Exit), run.save())
	}
	if !slices.Equal(run.After, job.After) { // the owner has not said that these results may go there
		return r.giveUp(run, "the command in `after` has changed since, so they were not given to it")
	}
	if len(job.After) > 0 {
		if err := run.staysInside(); err != nil {
			run.Problem, run.Done, run.Refused = err.Error(), true, true
			return errors.Join(err, run.save())
		}
		if err := r.publish(ctx, job, run); err != nil {
			return err
		}
	}
	run.Done = true
	r.say("done; the results are in %s", run.results())
	return run.save()
}

// publish runs the job's own command on the Mac. It can run twice for one run, when it failed or was cut off, so it
// gets the run's name to recognize it by.
func (r *SandboxRunner) publish(ctx context.Context, job SandboxJob, run *sandboxRun) error {
	limit := job.limit()
	timed, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(timed, job.After[0], job.After[1:]...) // #nosec G204 -- the owner's own setting
	cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = run.results(), r.Out, r.Out, time.Second
	cmd.Env = append(os.Environ(), "AIMUX_RUN="+run.Sandbox)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) } // with what it started
	err := cmd.Run()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case timed.Err() != nil:
		err = fmt.Errorf("it was stopped after %s", limit)
	}
	return fmt.Errorf("the run worked and its results are in %s, but the command in `after` failed: %w", run.results(), err)
}

// staysInside is an error when the results hold a link that leads out of them, or something that is no file. The sandbox
// made them, and a command that only reads or uploads them would follow such a link to the owner's own files.
func (run *sandboxRun) staysInside() error {
	root, err := filepath.EvalSymlinks(run.results())
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type().IsRegular() {
			return err
		}
		name, _ := filepath.Rel(root, path)
		if d.Type() == fs.ModeSymlink {
			if to, err := filepath.EvalSymlinks(path); err == nil && (to == root || strings.HasPrefix(to, root+string(filepath.Separator))) {
				return nil
			}
		}
		return fmt.Errorf("the results in %s were not published: %q is a link that leads out of them, or no file at all", run.results(), name)
	})
}

// limit is how long to wait for the job's sandbox, and then for its command on the Mac.
func (j SandboxJob) limit() time.Duration { return cmp.Or(j.Timeout, 3*time.Hour) }

// wait waits for the command's end. The Mac may sleep or be offline meanwhile: the gateway keeps the exit code.
func (r *SandboxRunner) wait(ctx context.Context, job SandboxJob, run *sandboxRun) error {
	limit := job.limit()
	deadline, lastErr, broken, tries := time.Now().Add(limit), "", 0, 0
	timed, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for {
		seen, err := r.look(ctx, run)
		if err == nil && seen.ended() == "" && len(run.Inputs) > 0 && !run.Marked && (run.own || run.Sent) {
			tries++
			err = r.send(timed, run)
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, errNoSandbox):
			return run.gone()
		case err != nil:
			if err.Error() != lastErr { // once for each kind, not at every poll
				lastErr = err.Error()
				r.say("no answer from the gateway, trying on: %v", err)
			}
		case seen.ended() == "broken" && broken < 4: // the exit code can come a moment later
			broken++
		case seen.ended() == "broken":
			run.Problem, run.Done = seen.why(), true
			return errors.Join(fmt.Errorf("the sandbox %s broke before the job ended: %s", run.Sandbox, seen.why()), run.save())
		case seen.ended() != "":
			run.Exit = seen.ExitCode
			return run.save()
		}
		if run.unsent() && (tries >= 20 || time.Now().After(deadline)) {
			return errors.Join(fmt.Errorf("its inputs did not get to the sandbox: %s", lastErr), r.drop(ctx, run, "its inputs did not get there"))
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the sandbox %s still runs after %s; the next run joins it, or delete it: %s", run.Sandbox, limit, run.deleteLine())
		}
		if !sleep(ctx, cmp.Or(r.Poll, 15*time.Second)) {
			return ctx.Err()
		}
	}
}

// send gives the sandbox its inputs, and then the mark that they are all there. Only the start that made the sandbox
// sends them, and never after the mark: then the command may be at work on them.
func (r *SandboxRunner) send(ctx context.Context, run *sandboxRun) error {
	if !run.Sent {
		for _, path := range run.Inputs {
			if err := r.upload(ctx, run, sandboxIn+"/", path); err != nil {
				return err
			}
		}
		run.Sent = true
		if err := run.save(); err != nil {
			run.Sent = false
			return err
		}
	}
	mark := filepath.Join(run.dir, run.mark())
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		return err
	}
	if err := r.upload(ctx, run, filepath.Dir(sandboxIn)+"/", mark, "--no-git-ignore"); err != nil { // ~/.aimux can be ignored

		return err
	}
	run.Marked = true
	return run.save()
}

// upload copies one file or folder. In a git repository OpenShell leaves out what .gitignore names, unless a flag says
// otherwise. It takes the sandbox's name only, so look comes first. Another sandbox can still get the name in between,
// but only from someone in the workspace, and those can open this one and read its inputs there.
func (r *SandboxRunner) upload(ctx context.Context, run *sandboxRun, to, path string, flags ...string) error {
	if _, err := r.look(ctx, run); err != nil {
		return err
	}
	args := append([]string{"sandbox", "upload", run.Sandbox, path, to}, flags...)
	if _, err := r.ask(ctx, 10*time.Minute, run, args...); err != nil {
		return fmt.Errorf("send %s: %w", path, err)
	}
	return nil
}

// mark is the name of the file that tells the command its inputs are there, one that no image has.
func (run *sandboxRun) mark() string { return filepath.Base(sandboxIn) + "." + run.Token }

// unsent is a run whose command cannot have begun, since not all its inputs are there.
func (run *sandboxRun) unsent() bool { return len(run.Inputs) > 0 && !run.Sent && run.Exit == nil }

// drop ends a run whose command never began. While its sandbox cannot be deleted it stays unfinished, for the next start.
func (r *SandboxRunner) drop(ctx context.Context, run *sandboxRun, why string) error {
	if run.Released = r.release(ctx, run); run.Released {
		run.Problem, run.Done = why, true
	}
	return errors.Join(run.save(), ctx.Err())
}

// CheckInputs is an error when one of these cannot be copied into a sandbox. A link would arrive as a link to nowhere.
func CheckInputs(paths []string) error {
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("its inputs: %w", err)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("its inputs: %s is no file or folder; of a link, give the place it leads to", path)
		}
	}
	return nil
}

// collect copies the results home.
func (r *SandboxRunner) collect(ctx context.Context, run *sandboxRun) error {
	if _, err := os.Stat(run.results()); err != nil { // else an earlier start got this far: they are there whole, or not at all
		if err := r.download(ctx, run); err != nil {
			return err
		}
	}
	run.Collected = true
	return run.save()
}

// download fetches the results. OpenShell finds the sandbox by its name, so afterwards it must still be the job's own.
func (r *SandboxRunner) download(ctx context.Context, run *sandboxRun) error {
	part := filepath.Join(run.dir, "part")
	var err error
	for try := range 3 {
		if try > 0 && !sleep(ctx, cmp.Or(r.Poll, 15*time.Second)) {
			return ctx.Err()
		}
		if err = os.RemoveAll(part); err != nil {
			return err
		}
		if _, err = r.ask(ctx, 10*time.Minute, run, "sandbox", "download", run.Sandbox, SandboxOut, part); err == nil {
			_, err = r.look(ctx, run)
		}
		if err == nil {
			return os.Rename(part, run.results())
		}
		if errors.Is(err, errNoSandbox) {
			return errors.Join(run.gone(), os.RemoveAll(part))
		}
	}
	return fmt.Errorf("the results are still in the sandbox %s and the next run fetches them: %w", run.Sandbox, err)
}

// gone notes that the run's sandbox is no longer there.
func (run *sandboxRun) gone() error {
	run.Problem, run.Done = "the sandbox is gone", true
	return errors.Join(fmt.Errorf("the sandbox %s is gone, and its results with it", run.Sandbox), run.save())
}

// copyLog puts the end of the run's output into the job's log. The sandbox wrote these files, so a link in them is
// not followed out of the results.
func (r *SandboxRunner) copyLog(run *sandboxRun) error {
	root, err := os.OpenRoot(run.results())
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat("log")
	if err != nil || !info.Mode().IsRegular() {
		r.say("the job left no log")
		return nil
	}
	f, err := root.Open("log")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if skip := info.Size() - maxLogCopy; skip > 0 {
		if _, err := f.Seek(skip, io.SeekStart); err != nil {
			return err
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLogCopy))
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(raw)) { // clean, since Out can be a terminal
		if _, err := fmt.Fprintln(r.Out, clean(line)); err != nil {
			return err
		}
	}
	return nil
}

// release deletes a collected sandbox on this computer. OpenShell deletes by name and cannot be told an id, so on a
// gateway others use too the owner does it. It
// reports whether there is nothing left to do about it.
func (r *SandboxRunner) release(ctx context.Context, run *sandboxRun) (settled bool) {
	local := r.isLocal(ctx, run.Gateway)
	switch _, err := r.look(ctx, run); { // last, since the name can go to another at any time
	case errors.Is(err, errNoSandbox):
		return true
	case err != nil:
		r.say("the sandbox %s may still be on the gateway %s, which did not say: %v", run.Sandbox, run.Gateway, err)
		return false
	case !local:
		r.say("the sandbox stays on the gateway until you delete it: %s", run.deleteLine())
		return true
	}
	if _, err := r.ask(ctx, time.Minute, run, "sandbox", "delete", run.Sandbox); err != nil {
		r.say("could not delete the finished sandbox: %v", err)
		return false
	}
	return true
}

func (r *SandboxRunner) isLocal(ctx context.Context, gateway string) bool {
	all, err := Gateways(ctx, r.OpenShell)
	return err == nil && all[gateway]
}

// GatewayList has the gateways OpenShell knows on this computer, and whether each is surely on this computer itself.
type GatewayList map[string]bool

// Has is an error when there is no such gateway.
func (g GatewayList) Has(name string) error {
	if _, ok := g[name]; !ok {
		return fmt.Errorf("there is no gateway %q; `openshell gateway list` shows yours", name)
	}
	return nil
}

// Gateways asks OpenShell, the program at this path or "" for the one on the PATH.
func Gateways(ctx context.Context, openshell string) (GatewayList, error) {
	r := SandboxRunner{OpenShell: openshell}
	out, err := r.openshell(ctx, time.Minute, "", "gateway", "list", "-o", "json")
	if err != nil {
		return nil, fmt.Errorf("ask which gateways there are: %w", err)
	}
	var all []struct {
		Name   string `json:"name"`
		Remote *bool  `json:"is_remote"`
	}
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("ask which gateways there are: %w", err)
	}
	list := GatewayList{}
	for _, g := range all {
		list[g.Name] = g.Remote != nil && !*g.Remote
	}
	return list, nil
}

// sandboxFacts is what a gateway says about a sandbox.
type sandboxFacts struct {
	ID         string            `json:"id"`
	Phase      string            `json:"phase"`
	ExitCode   *int              `json:"exit_code"`
	Labels     map[string]string `json:"labels"`
	Conditions []struct {
		Message string `json:"message"`
	} `json:"conditions"`
}

// ended is "" while the command can still end, "exited" once it has, and "broken" when the sandbox failed around it.
func (s sandboxFacts) ended() string {
	switch {
	case s.ExitCode != nil:
		return "exited"
	case s.Phase == "Error", s.Phase == "Stopped":
		return "broken"
	}
	return ""
}

func (s sandboxFacts) why() string {
	if s.Phase == "Stopped" {
		return "it was stopped"
	}
	for _, c := range s.Conditions {
		if m := clean(c.Message); m != "" {
			return m
		}
	}
	return "the gateway does not say why"
}

// gone is errNoSandbox once it is sure: the gateway says "sandbox not found" also to who may not look into the workspace,
// while the run may still go on there.
func (r *SandboxRunner) gone(ctx context.Context, run *sandboxRun) error {
	names, err := r.ask(ctx, time.Minute, run, "sandbox", "list", "--names")
	if err == nil && slices.Contains(strings.Fields(string(names)), run.Sandbox) {
		return errors.New("the gateway both has the sandbox and does not find it")
	}
	in := cmp.Or(run.Workspace, "default")
	if err == nil || strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(err.Error(), "│", "")), ""), "workspace'"+in+"'notfound") {
		return errNoSandbox
	}
	return fmt.Errorf("cannot look into the workspace %s, where it may still run: %w", in, err)
}

// look asks how a run's sandbox is, and learns its id the first time. Another sandbox under its name is not its own.
func (r *SandboxRunner) look(ctx context.Context, run *sandboxRun) (sandboxFacts, error) {
	var seen sandboxFacts
	out, err := r.ask(ctx, time.Minute, run, "sandbox", "get", run.Sandbox, "-o", "json")
	if err != nil {
		if strings.Contains(err.Error(), "sandbox not found") {
			return seen, r.gone(ctx, run)
		}
		return seen, err
	}
	if err := json.Unmarshal(out, &seen); err != nil || seen.ID == "" {
		return seen, errors.New("openshell answered in a form aimux does not know")
	}
	if run.ID == "" {
		if run.Token == "" || seen.Labels[tokenLabel] != run.Token {
			return seen, errNoSandbox
		}
		run.ID = seen.ID
		return seen, run.save()
	}
	if seen.ID != run.ID {
		return seen, errNoSandbox
	}
	return seen, nil
}

// ask runs openshell on a run's gateway, in its workspace.
func (r *SandboxRunner) ask(ctx context.Context, limit time.Duration, run *sandboxRun, args ...string) ([]byte, error) {
	return r.openshell(ctx, limit, run.Workspace, append([]string{"-g", run.Gateway}, args...)...)
}

func (r *SandboxRunner) openshell(ctx context.Context, limit time.Duration, workspace string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmp.Or(r.OpenShell, "openshell"), args...) // #nosec G204 -- openshell, with the owner's own settings
	cmd.WaitDelay = time.Second
	// The job names its gateway and its workspace, whoever starts it from wherever.
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "OPENSHELL_GATEWAY") || strings.HasPrefix(v, "OPENSHELL_WORKSPACE=")
	}), "OPENSHELL_WORKSPACE="+cmp.Or(workspace, "default"))
	var errs strings.Builder
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		said := []rune(clean(strings.TrimSpace(errs.String())))
		return nil, fmt.Errorf("openshell: %w: %s", err, string(said[max(0, len(said)-600):]))
	}
	return out, nil
}

func (r *SandboxRunner) say(format string, args ...any) {
	_, _ = fmt.Fprintf(r.Out, time.Now().Format("2006-01-02 15:04:05")+" "+format+"\n", args...)
}

// prune deletes the oldest finished runs.
func (r *SandboxRunner) prune(dir string) {
	runs, err := sandboxRuns(dir)
	if err != nil {
		return
	}
	runs = slices.DeleteFunc(runs, func(run *sandboxRun) bool {
		unpublished := run.Collected && !run.Refused && run.Problem != "" && (run.Exit == nil || *run.Exit == 0) // the owner was told where they are, so they stay
		return !run.Done || unpublished
	})
	for _, run := range runs[:max(0, len(runs)-r.keep())] {
		_ = os.RemoveAll(run.dir)
	}
}

func (run *sandboxRun) results() string { return filepath.Join(run.dir, "out") }

func (run *sandboxRun) deleteLine() string {
	return "openshell -g " + run.Gateway + " --workspace " + cmp.Or(run.Workspace, "default") + " sandbox delete " + run.Sandbox
}

// save writes the run down, whole or not at all.
func (run *sandboxRun) save() error {
	raw, err := json.MarshalIndent(run, "", "  ")
	if err != nil {
		return err
	}
	return writeWhole(filepath.Join(run.dir, "run.json"), append(raw, '\n'))
}

// writeWhole replaces a file in one step, so nobody reads half of it.
func writeWhole(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".aimux-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// sandboxRuns are a job's runs, the oldest first.
func sandboxRuns(dir string) ([]*sandboxRun, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var runs []*sandboxRun
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		run := &sandboxRun{dir: filepath.Join(dir, e.Name())}
		raw, err := os.ReadFile(filepath.Join(run.dir, "run.json"))
		if errors.Is(err, os.ErrNotExist) { // stopped before it wrote anything down, so before it asked for a sandbox
			continue
		}
		if err == nil {
			err = json.Unmarshal(raw, run)
		}
		if err != nil {
			return nil, fmt.Errorf("read what is written down about a run: %w", err)
		}
		runs = append(runs, run)
	}
	return runs, nil
}
