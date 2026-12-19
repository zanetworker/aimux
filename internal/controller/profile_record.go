package controller

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/profile"
)

// LaunchWriter is the ledger writer of what aimux itself started: one line per session launched from a profile.
const LaunchWriter = "launcher"

var sessionIDRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// WithSession is the launch started under a session id chosen beforehand (a lowercase UUID), so that RecordLaunch
// can say which profile the session came from before the harness has made a call. A harness that takes no id at
// start, and an id that is not one, leave the launch as it was: the harness picks its own and nothing is recorded.
func (l HostLaunch) WithSession(id string) HostLaunch {
	host, _ := harnessconfig.HostFor(l.Harness)
	starter, ok := host.(harnessconfig.SessionStarter)
	if !ok || !sessionIDRE.MatchString(id) {
		return l
	}
	l.Args = append(slices.Clone(l.Args), starter.SessionArgs(id)...)
	l.Session = id
	return l
}

// launchWriteWait is how long RecordLaunch waits for another launch that holds the writer.
const launchWriteWait = 2 * time.Second

// What of aimux started a session, as the ledger says it: the command, the TUI's launcher, the dashboard's.
const (
	LaunchedBySpawn     = "spawn"
	LaunchedByTUI       = "tui"
	LaunchedByDashboard = "dashboard"
)

// PlanHostSpawn is what a launch on this machine starts: from the profile named, or from none when the name is
// empty, under a session id from newID when the harness takes one. provider and model are what was asked for
// beside it. launcher says what of aimux is starting it. Every frontend plans a local launch through this, so
// each refuses the same things and records the same way (RecordLaunch).
func PlanHostSpawn(profileName, provider, model, launcher string, resolve func(name string) (profile.Manifest, error), newID func() string) (HostLaunch, error) {
	var l HostLaunch
	if profileName == "" {
		l = PlainHostLaunch(provider)
		l.Model = model
	} else {
		m, err := resolve(profileName)
		if err != nil {
			return HostLaunch{}, err
		}
		if l, err = HostProfileLaunch(m, provider, model); err != nil {
			return HostLaunch{}, err
		}
	}
	l.Launcher = launcher
	if newID != nil {
		l = l.WithSession(newID())
	}
	return l, nil
}

// PlainHostLaunch is a launch of provider's harness on the host from no profile: nothing is added to its
// command but, with WithSession, the id it is recorded under. A provider with no registered host gives a
// launch that records nothing.
func PlainHostLaunch(provider string) HostLaunch {
	l := HostLaunch{Provider: provider, OwnerDefaults: true}
	if host, ok := harnessconfig.HostForProvider(provider); ok {
		l.Harness = host.Name()
	}
	return l
}

// RecordLaunch writes the session's line to the ledger in dir: its harness, that it runs on the host, that
// aimux started it, and the profile and digest it was started from when there is one. A launch with no session
// id writes nothing. The ledger
// has one writer per file, so a launch at the same moment is waited for; the error is the caller's to report,
// never a reason to stop a session that has already started.
func RecordLaunch(dir string, l HostLaunch, now time.Time) error {
	if l.Session == "" {
		return nil
	}
	launcher := l.Launcher
	if launcher == "" {
		launcher = LaunchedBySpawn
	}
	var w *ledger.Writer
	var err error
	for deadline := time.Now().Add(launchWriteWait); ; time.Sleep(50 * time.Millisecond) {
		// Only a writer held by another launch clears by waiting; anything else is said at once.
		if w, err = ledger.OpenWriter(dir, LaunchWriter); err == nil || !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		return err
	}
	w.Write(ledger.Line{At: now, Kind: ledger.KindSession, Session: l.Session, Harness: l.Harness, Place: ledger.PlaceHost,
		Profile: l.Profile, ProfileDigest: l.Digest, Launcher: launcher, Learned: ledger.LearnedSeen})
	failed := w.Stats().Failed
	if err := w.Close(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("the line could not be written to %s", dir)
	}
	return nil
}

// RecordBeforeStart writes, before the session starts, the line of a launch from a profile that leaves out the
// owner's setup, and says recorded. The resume check (ResumeRefusal) knows such a session only by that line: one
// started without it would later be resumed with the owner's setup. So a line that cannot be written is the
// error, and the caller does not start the session. Any other launch is not written here (recorded false, no
// error): the caller records it after it starts, and a ledger that cannot be written never stops it.
func RecordBeforeStart(dir string, l HostLaunch, now time.Time) (recorded bool, err error) {
	if l.Profile == "" || l.OwnerDefaults || l.Session == "" {
		return false, nil
	}
	if !filepath.IsAbs(dir) {
		// No home known: a folder relative to wherever aimux runs, which no later resume would read.
		return false, fmt.Errorf("not started: profile %s leaves out your setup, and its launch cannot be recorded in the ledger (no home folder: %q); without that record a later resume would load your setup", l.Profile, dir)
	}
	if err := RecordLaunch(dir, l, now); err != nil {
		return false, fmt.Errorf("not started: profile %s leaves out your setup, and its launch could not be recorded in the ledger (%w); without that record a later resume would load your setup. Try again: it may succeed once the ledger is free", l.Profile, err)
	}
	return true, nil
}
