package controller

import (
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/provider"
)

// WrapRun is what a transparent wrapper adds to a harness's own command line, and what to record for it.
type WrapRun struct {
	// Args go before the caller's own arguments, so anything the caller wrote wins.
	Args []string
	// Launch is the session to record once it has started; its Session is empty when there is nothing to
	// record, because the run carries on a session that already exists or the harness takes no session id.
	Launch HostLaunch
}

// WrapHarnessRun is what `aimux <harness> [arguments]` adds to the harness's own command line: the owner's
// default permission mode when the caller named none, and a session id so the launch can be recorded. A run
// that carries on a session gets neither: the session exists already, with the mode it was started under.
// The harness reads its own arguments (harnessconfig.ArgsReader), so no harness's flags are named here, and a
// harness that reads none gets nothing added rather than another harness's rules.
func WrapHarnessRun(host harnessconfig.Host, args []string, defaultMode string, newID func() string) (WrapRun, error) {
	reader, reads := host.(harnessconfig.ArgsReader)
	if !reads || !reader.StartsNewSession(args) {
		return WrapRun{}, nil
	}
	var run WrapRun
	if defaultMode != "" && !reader.SetsPermission(args) {
		modeArgs, err := provider.ModeArgsFor(host.Provider(), defaultMode)
		if err != nil {
			return WrapRun{}, err
		}
		run.Args = append(run.Args, modeArgs...)
	}
	launch := PlainHostLaunch(host.Provider())
	launch.Launcher = LaunchedBySpawn
	if newID != nil {
		launch = launch.WithSession(newID())
	}
	// WithSession adds the harness's session-id flags, which belong on the command line too.
	run.Args = append(run.Args, launch.Args...)
	run.Launch = launch
	return run, nil
}
