package jobs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ErrRunning is a job that runs now, so it is neither started again nor paused: launchd would stop the run.
var ErrRunning = errors.New("it is running now")

// ErrOff is a job launchd does not have, so it cannot start.
var ErrOff = errors.New("it is paused or not loaded; resume it first")

// ErrNotRemote is a job the owner has not let the phone act on.
var ErrNotRemote = errors.New("jobs.remote_run in ~/.aimux/config.yaml on your Mac does not list this job")

// Named is the name and the label of the job that goes by either.
func (l *Launchd) Named(ctx context.Context, name string) (short, label string, err error) {
	files, err := l.files(ctx)
	if err != nil {
		return "", "", err
	}
	i := slices.IndexFunc(files, func(f jobFile) bool { return l.goesBy(f, name) })
	if i < 0 {
		return "", "", fmt.Errorf("%w: %s", ErrNoJob, name)
	}
	return files[i].name, files[i].label, nil
}

// Run starts a job now, as launchd does at its time, and does not wait for it to end.
func (l *Launchd) Run(ctx context.Context, name string) error {
	return l.act(ctx, name, func(j standing) error {
		switch {
		case j.did.state == Off:
			return fmt.Errorf("%s: %w", j.file.name, ErrOff)
		case j.did.running: // launchctl would do nothing and say it worked
			return fmt.Errorf("%s: %w", j.file.name, ErrRunning)
		}
		return l.launchctl(ctx, "kickstart", target(j.file.label))
	})
}

// Pause keeps a job from starting, also after the next login, until Resume. It never stops a run in progress.
func (l *Launchd) Pause(ctx context.Context, name string) error {
	return l.act(ctx, name, func(j standing) error {
		label := j.file.label
		if err := j.rests(); err != nil {
			return err
		}
		if !j.disabled {
			if err := l.launchctl(ctx, "disable", target(label)); err != nil {
				return err
			}
		}
		if j.did.state == Off {
			return nil
		}
		asItWas := func(err error) error {
			if j.disabled {
				return err
			}
			return errors.Join(err, l.launchctl(ctx, "enable", target(label)))
		}
		j.did = l.ask(ctx, label) // its time can have come meanwhile
		if err := j.rests(); err != nil {
			return asItWas(err)
		}
		if err := l.unload(ctx, label); err != nil {
			return asItWas(err)
		}
		return nil
	})
}

// Resume lets a paused job start at its times again. starts says that loading it also starts it now, as its file asks.
func (l *Launchd) Resume(ctx context.Context, name string) (starts bool, err error) {
	err = l.act(ctx, name, func(j standing) error {
		if j.disabled {
			if err := l.launchctl(ctx, "enable", target(j.file.label)); err != nil {
				return err
			}
		}
		if j.did.state != Off {
			return nil
		}
		if err := l.load(ctx, j.file); err != nil {
			if j.disabled {
				err = errors.Join(err, l.launchctl(ctx, "disable", target(j.file.label))) // as it was
			}
			return err
		}
		starts = j.file.startsOnLoad
		return nil
	})
	return starts, err
}

// standing is a job and how it stands.
type standing struct {
	file     jobFile
	did      launchdFacts
	disabled bool
}

// rests is nil when unloading the job stops nothing: launchd does not have it, or says that it is not running.
func (j standing) rests() error {
	switch {
	case j.did.silent:
		return fmt.Errorf("%s: %s", j.file.name, j.did.problem)
	case j.did.running:
		return fmt.Errorf("%s: %w, and this would stop it", j.file.name, ErrRunning)
	case j.did.state != Off && !j.did.resting:
		return fmt.Errorf("%s: launchd does not say that it is at rest; try again in a moment", j.file.name)
	}
	return nil
}

// act does something to the job with this name or label, one at a time over every aimux. It is an error when launchd
// does not say how the job stands, since acting on a guess could stop a run.
func (l *Launchd) act(ctx context.Context, name string, do func(standing) error) error {
	unlock, err := lockWait(ctx, l.LockPath)
	if err != nil {
		return err
	}
	defer unlock()
	files, err := l.files(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(files, func(f jobFile) bool { return l.goesBy(f, name) })
	if i < 0 {
		return fmt.Errorf("%w: %s", ErrNoJob, name)
	}
	f := files[i]
	if !f.sure {
		return fmt.Errorf("%s: its job file does not say which job it is", f.name)
	}
	did := l.ask(ctx, f.label)
	if did.silent {
		return fmt.Errorf("%s: %s", f.name, did.problem)
	}
	off, err := l.disabled(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	return do(standing{f, did, off[f.label]})
}

// unload takes a job from launchd. bootout returns before launchd has let go of it, and loading it before that fails.
func (l *Launchd) unload(ctx context.Context, label string) error {
	if err := l.launchctl(ctx, "bootout", target(label)); err != nil {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for limited.Err() == nil {
		if l.ask(limited, label).state == Off {
			return nil
		}
		sleep(limited, 100*time.Millisecond)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("launchd still has the job after it was told to unload it")
}

// copies is the folder job files are loaded from. Only aimux writes there, so a job launchd has from it is one that
// aimux loaded.
func (l *Launchd) copies() string { return filepath.Join(filepath.Dir(l.LockPath), "loading") }

// errUnsure is a job that launchd may or may not have taken.
var errUnsure = errors.New("launchd did not say whether it took the job; run this again")

func (l *Launchd) load(ctx context.Context, f jobFile) error {
	raw, err := readRegular(f.path)
	if err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	return l.loadFile(ctx, f, raw)
}

// loadFile gives launchd a private copy of a job's file, once the copy says it is that job. launchctl takes only a path,
// and the file behind the job's own path can be replaced at any moment, by another job or a folder of them.
func (l *Launchd) loadFile(ctx context.Context, f jobFile, raw []byte) error {
	if err := os.MkdirAll(l.copies(), 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(l.copies(), "")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	private := filepath.Join(dir, filepath.Base(f.path))
	if err := os.WriteFile(private, raw, 0o600); err != nil {
		return err
	}
	if now := l.read(ctx, private); !now.sure || now.label != f.label {
		return fmt.Errorf("%s: its job file changed meanwhile", f.name)
	}
	limited, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for range 10 { // just after an unload launchd can refuse for a moment, with exit status 5
		err = l.launchctl(limited, "bootstrap", domain(), private)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 5 || !sleep(limited, 200*time.Millisecond) {
			break
		}
	}
	if err == nil {
		return nil
	}
	// It can have taken the job all the same. Only this copy's path shows that it is this one.
	switch has := l.ask(ctx, f.label); {
	case has.silent:
		return fmt.Errorf("%s: %w: %w", f.name, errUnsure, err)
	case has.from == private:
		return nil
	}
	return err
}

const maxJobFile = 1 << 20

// readRegular reads a job file as strictly as launchctl does, which sees only the copy: a regular file that belongs to
// this user or root and that nobody else can write to. With the error for a file it refuses comes what is in it, which
// only serves to tell whose file it is.
func readRegular(path string) ([]byte, error) {
	in, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- a job file launchd reads too
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("its job file is not a file")
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxJobFile+1))
	if err != nil {
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !ok || !trusted(owner.Uid, os.Getuid()):
		return raw, errors.New("its job file belongs to another user")
	case info.Mode().Perm()&0o022 != 0:
		return raw, errors.New("other users can write to its job file")
	case len(raw) > maxJobFile:
		return raw, errors.New("its job file is too big")
	}
	return raw, nil
}

// trusted says whether a job file of this owner may be loaded by user me.
func trusted(owner uint32, me int) bool { return owner == 0 || int(owner) == me }

func domain() string             { return fmt.Sprintf("gui/%d", os.Getuid()) }
func target(label string) string { return domain() + "/" + label }

func (l *Launchd) launchctl(ctx context.Context, args ...string) error {
	_, errs, err := l.run(ctx, cmp.Or(l.Launchctl, "launchctl"), args...)
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, clean(strings.TrimSpace(string(errs))))
	}
	return nil
}

// disabled are the labels that are turned off.
func (l *Launchd) disabled(ctx context.Context) (map[string]bool, error) {
	out, _, err := l.run(ctx, cmp.Or(l.Launchctl, "launchctl"), "print-disabled", domain())
	if err != nil {
		return nil, errors.New("launchctl does not say which jobs are turned off")
	}
	off := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		if label, state, ok := strings.Cut(strings.TrimSpace(line), " => "); ok && (state == "disabled" || state == "true") {
			off[strings.Trim(label, `"`)] = true
		}
	}
	return off, nil
}
