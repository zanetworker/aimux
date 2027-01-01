package jobs

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// logTail is how much of the end of a log is read.
const logTail = 256 << 10

// maxAsk is how many jobs launchd is asked about at once.
const maxAsk = 8

// Launchd reads the owner's launchd jobs. The job files say which there are and when they run, launchctl whether
// each runs now and how it last exited. An optional HealthCommand knows better than an exit code: a script can fail
// and still exit 0.
type Launchd struct {
	Dir           string   // the job files, ~/Library/LaunchAgents
	Prefixes      []string // list only labels that start with one of these; none lists every job
	HealthCommand []string // prints {"jobs": [...]}, see healthJob
	HealthDir     string   // where it runs; "" is where aimux was started, which can be a folder the owner does not trust
	HealthTimeout time.Duration
	LabelOnly     bool          // a job goes by its label alone, as a phone names it: a name can come to mean another job
	LockPath      string        // held while a job is changed, so that two aimux do not undo each other
	AskTimeout    time.Duration // for each call of launchctl and plutil; 0 is 10 seconds
	Launchctl     string        // the program; "" is launchctl
	Plutil        string        // the program; "" is plutil
}

// healthJob is one entry of the "jobs" list the health command prints.
type healthJob struct {
	Label       string `json:"label"`
	Status      string `json:"status"` // ok, error, waiting; anything else is unknown
	Overdue     bool   `json:"overdue"`
	Schedule    string `json:"schedule"`
	LastRun     string `json:"last_run"`
	ErrorLine   string `json:"error_line"`
	Description string `json:"description"`
	Log         string `json:"log"`
}

// state is what the health command says, "" when it does not know.
func (h healthJob) state() State {
	switch {
	case h.Status == "error":
		return Failed
	case h.Overdue:
		return Overdue
	case h.Status == "waiting":
		return Waiting
	case h.Status == "ok":
		return OK
	}
	return ""
}

// log is the log it names, "" when that is not there: not written yet, or rotated away.
func (h healthJob) log() string {
	if _, err := os.Stat(h.Log); errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return h.Log
}

// each calls do for 0 to n-1, a few at once, and waits for them all.
func each(n int, do func(i int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, maxAsk)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			do(i)
		}()
	}
	wg.Wait()
}

// List reads every job.
func (l *Launchd) List(ctx context.Context) (Listing, error) {
	files, err := l.files(ctx)
	if err != nil {
		return Listing{}, err
	}
	health, healthErr := l.health(ctx)
	paused, _ := l.disabled(ctx) // without it, a paused job shows as off
	out := Listing{Jobs: make([]Job, len(files))}
	if healthErr != nil {
		out.Warning = clean(healthErr.Error())
	}
	each(len(files), func(i int) {
		out.Jobs[i] = l.job(ctx, files[i], health[files[i].label], healthErr != nil, paused[files[i].label])
	})
	slices.SortStableFunc(out.Jobs, func(a, b Job) int {
		return slices.Index(States, a.State) - slices.Index(States, b.State)
	})
	return out, nil
}

// job puts together what launchd and the health command say. With the health command failing (healthDown), an exit
// code of 0 proves nothing: the owner set that command because exit codes do not tell.
func (l *Launchd) job(ctx context.Context, f jobFile, h healthJob, healthDown, disabled bool) Job {
	did := l.ask(ctx, f.label)
	j := Job{Name: f.name, Label: f.label, State: did.state, Running: did.running, Problem: did.problem,
		Schedule: cmp.Or(f.schedule, clean(h.Schedule)), LastRun: clean(h.LastRun),
		Description: clean(h.Description), LogPath: h.log()}
	if j.LogPath == "" {
		j.LogPath = newestLog(did.logsOr(f))
	}
	if j.LastRun == "" && !did.running { // a finished run wrote its log; a running job may write at any time
		if info, err := os.Stat(j.LogPath); err == nil {
			j.LastRun = info.ModTime().Format("2006-01-02 15:04")
		}
	}
	if disabled && did.state == Off { // what its last run did, or that it missed one, needs no look
		j.Paused = true
		return j
	}
	if healthDown && did.state == OK && did.exited && !strings.HasPrefix(f.label, OwnPrefix) {
		j.State = Unknown
	}
	s := h.state()
	if s == Overdue && did.state == Failed && h.Status != "ok" && h.Status != "waiting" {
		s = "" // it does not know how the last run went; launchd does
	}
	if s != "" && (did.state != Off || s != OK) {
		j.State = s
		j.Problem = strings.TrimLeft(clean(h.ErrorLine), "=->*# ")
		if s == Overdue && j.Problem == "" {
			j.Problem = "it has not run when it should have"
		}
	}
	if j.State == Failed && strings.HasPrefix(f.label, OwnPrefix) && strings.HasPrefix(did.problem, "exit code") { // not a crash
		j.Problem = cmp.Or(lastError(j.LogPath), j.Problem)
	}
	return j
}

// lastError is why a run of an OpenShell job failed: aimux's own last words in its log, which end with "Error: …".
func lastError(log string) string {
	lines, err := readTail(log, 50)
	if err != nil {
		return ""
	}
	for _, line := range slices.Backward(lines) {
		if why, ok := strings.CutPrefix(line, "Error: "); ok {
			return clean(why)
		}
	}
	return ""
}

// Log reads the last lines of the log of the job with this name or label.
func (l *Launchd) Log(ctx context.Context, name string, lines int) (Log, error) {
	files, err := l.files(ctx)
	if err != nil {
		return Log{}, err
	}
	i := slices.IndexFunc(files, func(f jobFile) bool { return l.goesBy(f, name) })
	if i < 0 {
		return Log{}, fmt.Errorf("%w: %s", ErrNoJob, name)
	}
	health, _ := l.health(ctx) // without it, launchd names the log
	path := health[files[i].label].log()
	if path == "" {
		path = newestLog(l.ask(ctx, files[i].label).logsOr(files[i]))
	}
	if path == "" {
		return Log{}, fmt.Errorf("%s: %w", name, ErrNoLog)
	}
	tail, err := readTail(path, lines)
	if err != nil {
		return Log{}, fmt.Errorf("read the log of %s: %w", name, err)
	}
	return Log{Job: files[i].name, Path: path, Lines: tail}, nil
}

func (l *Launchd) goesBy(f jobFile, name string) bool {
	return f.label == name || (!l.LabelOnly && f.name == name)
}

// newestLog is the log written to last, of a job's output and its errors; "" when neither is a file with something
// in it.
func newestLog(paths []string) string {
	newest, at := "", time.Time{}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.ModTime().After(at) {
			newest, at = p, info.ModTime()
		}
	}
	return newest
}

// jobFile is one launchd job file, with the name the job goes by.
type jobFile struct {
	label, name, schedule, path string
	logs                        []string // where its output and errors go; launchd names them only while it has the job
	startsOnLoad                bool     // loading it starts it: RunAtLoad or KeepAlive
	sure                        bool     // the label is the one inside a regular file, not a guess from the file's name
}

// files are the jobs to list. A job's name is its label without the prefix, unless two would share it.
func (l *Launchd) files(ctx context.Context) ([]jobFile, error) {
	entries, err := os.ReadDir(l.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the launchd job files: %w", err)
	}
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !strings.HasSuffix(e.Name(), ".plist") })
	all := make([]jobFile, len(entries))
	each(len(entries), func(i int) { all[i] = l.read(ctx, filepath.Join(l.Dir, entries[i].Name())) })

	var files []jobFile
	named := map[string]int{}
	for _, f := range all {
		f.name = f.label
		if own := strings.TrimPrefix(f.label, OwnPrefix); own != f.label && own != "" {
			f.name = own // aimux's own jobs are always the owner's
		} else if len(l.Prefixes) > 0 {
			i := slices.IndexFunc(l.Prefixes, func(p string) bool { return strings.HasPrefix(f.label, p) })
			if i < 0 {
				continue
			}
			f.name = cmp.Or(strings.TrimPrefix(f.label, l.Prefixes[i]), f.label)
		}
		named[f.name]++
		files = append(files, f)
	}
	for _, f := range all { // a name is never another job's label either
		named[f.label]++
	}
	for i, f := range files {
		if named[f.name] > 1 {
			files[i].name = f.label
		}
	}
	return files, nil
}

// launchdFacts is what launchd says about a job.
type launchdFacts struct {
	state   State
	silent  bool // launchctl did not say
	running bool
	resting bool // launchctl said that it is not running; neither is a job about to start
	exited  bool // a run of it has ended with an exit code
	problem string
	logs    []string // where its output and errors go
	command []string // what it is started with
	program string   // the file it runs, which need not be the first word of command
	from    string   // the job file launchd read
}

// logsOr are the logs launchd writes, or those in the job file while launchd does not have the job.
func (d launchdFacts) logsOr(f jobFile) []string {
	if len(d.logs) > 0 {
		return d.logs
	}
	return f.logs
}

// run runs launchctl or plutil and gives its output and its errors apart. One that hangs is given up on, so it costs one job's facts
// and not the list.
func (l *Launchd) run(ctx context.Context, program string, args ...string) (out, errs []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(l.AskTimeout, 10*time.Second))
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)     // #nosec G204 -- launchctl or plutil on a listed job
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C in a terminal goes to aimux alone, which knows when to stop
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err = cmd.Output()
	return out, stderr.Bytes(), err
}

// stopSignals are how launchd, a restart or a person ends a job; any other signal is a crash.
var stopSignals = []string{"Hangup: 1", "Interrupt: 2", "Killed: 9", "Terminated: 15"}

func (l *Launchd) ask(ctx context.Context, label string) launchdFacts {
	out, errs, err := l.run(ctx, cmp.Or(l.Launchctl, "launchctl"), "print", target(label))
	if err != nil {
		if strings.Contains(string(out)+string(errs), "Could not find service") {
			return launchdFacts{state: Off}
		}
		return launchdFacts{state: Unknown, silent: true, problem: "launchctl did not answer"}
	}
	facts := launchdFacts{state: Unknown}
	exit, signal := "", ""
	command := false
	for line := range strings.Lines(string(out)) {
		if line = strings.TrimRight(line, "\r\n"); command && strings.HasPrefix(line, "\t\t") {
			facts.command = append(facts.command, line[2:])
			continue
		}
		command = line == "\targuments = {"
		// The job's own facts are indented once; deeper ones belong to its parts.
		key, value, ok := strings.Cut(line, " = ")
		if !ok || !strings.HasPrefix(key, "\t") || strings.HasPrefix(key, "\t\t") {
			continue
		}
		switch key[1:] {
		case "state":
			facts.running, facts.resting = value == "running", value == "not running"
		case "program":
			facts.program = value
		case "path":
			facts.from = value
		case "last exit code":
			exit = clean(value)
		case "last terminating signal": // in place of an exit code
			signal = clean(value)
		case "stdout path", "stderr path":
			facts.logs = append(facts.logs, value)
		}
	}
	facts.exited = exit != "" && exit != "(never exited)"
	switch {
	case signal != "" && !slices.Contains(stopSignals, signal):
		facts.state, facts.problem = Failed, "stopped by "+signal
	case facts.exited && exit != "0": // also while it runs again: that proves nothing yet
		facts.state, facts.problem = Failed, "exit code "+exit
	case facts.running || exit == "0":
		facts.state = OK
	case exit == "(never exited)":
		facts.problem = "it has not run since you logged in"
	}
	return facts
}

// read reads a job file. launchd goes by the label inside; the file's name stands in when that cannot be read.
func (l *Launchd) read(ctx context.Context, path string) jobFile {
	f := jobFile{label: strings.TrimSuffix(filepath.Base(path), ".plist"), path: path}
	raw, _, err := l.run(ctx, cmp.Or(l.Plutil, "plutil"), "-convert", "json", "-o", "-", path)
	if err != nil {
		return f
	}
	var inside struct {
		Label     string
		RunAtLoad bool
		KeepAlive any // true, or the conditions to keep it up

		StandardOutPath, StandardErrorPath string
	}
	if json.Unmarshal(raw, &inside) == nil {
		info, err := os.Stat(path)
		f.sure = err == nil && info.Mode().IsRegular() && inside.Label != "" && clean(inside.Label) == inside.Label
		f.label = cmp.Or(clean(inside.Label), f.label)
		for _, p := range []string{inside.StandardOutPath, inside.StandardErrorPath} {
			if filepath.IsAbs(p) { // a relative one starts at a folder aimux does not know
				f.logs = append(f.logs, p)
			}
		}
		f.startsOnLoad = inside.RunAtLoad || (inside.KeepAlive != nil && inside.KeepAlive != false)
	}
	f.schedule = schedule(raw)
	return f
}

func (l *Launchd) health(ctx context.Context) (map[string]healthJob, error) {
	if len(l.HealthCommand) == 0 {
		return nil, nil
	}
	limit := l.HealthTimeout
	if limit == 0 {
		limit = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, l.HealthCommand[0], l.HealthCommand[1:]...) // #nosec G204 -- the owner's own setting
	cmd.WaitDelay = time.Second                                                 // a child of it that holds the pipe open is not waited for
	cmd.Dir = l.HealthDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) } // with what it started
	raw, err := cmd.Output()
	if err != nil && cmd.Process != nil { // it can have left something running that holds its output open
		_ = cmd.Cancel()
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("the health command took longer than %s", limit)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, exit.Stderr)
		}
		return nil, fmt.Errorf("the health command failed: %w", err)
	}
	var doc struct {
		Jobs []healthJob `json:"jobs"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Jobs == nil {
		return nil, errors.New(`the health command did not print the JSON aimux reads, {"jobs": [...]}`)
	}
	byLabel := make(map[string]healthJob, len(doc.Jobs))
	for _, j := range doc.Jobs {
		if j.Log != "" && !filepath.IsAbs(j.Log) {
			j.Log = filepath.Join(l.HealthDir, j.Log)
		}
		byLabel[j.Label] = j
	}
	return byLabel, nil
}

// readTail is the last n lines of the file at path, read from its last logTail bytes.
func readTail(path string, n int) ([]string, error) {
	before, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() { // opening a pipe waits for its writer
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path) // #nosec G304 -- the path comes from the owner's health command or job file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat() // of the file opened: the log can have been rotated since
	if err != nil {
		return nil, err
	}
	from := max(0, info.Size()-logTail)
	raw, err := io.ReadAll(io.NewSectionReader(f, from, logTail))
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(raw), "\r\n")
	if from > 0 { // the first line is cut
		if _, rest, ok := strings.Cut(text, "\n"); ok {
			text = rest
		} else {
			text = "…" + strings.ToValidUTF8(text, "")
		}
	}
	if text == "" {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	lines = lines[max(0, len(lines)-max(0, n)):]
	for i := range lines {
		lines[i] = clean(lines[i])
	}
	return lines, nil
}
