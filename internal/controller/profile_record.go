package controller

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/ledger"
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

// LaunchedBySpawn is the ledger's word for a session `aimux spawn` started.
const LaunchedBySpawn = "spawn"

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
		Profile: l.Profile, ProfileDigest: l.Digest, Launcher: LaunchedBySpawn, Learned: ledger.LearnedSeen})
	failed := w.Stats().Failed
	if err := w.Close(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("the line could not be written to %s", dir)
	}
	return nil
}
