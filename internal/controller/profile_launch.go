package controller

import (
	"errors"
	"fmt"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/profile"
)

// What a launch from a profile can be refused for. A frontend says each in its own words.
var (
	// ErrProfileNotHost: the profile does not run on this machine, so this launcher is not the one that starts it.
	ErrProfileNotHost = errors.New("the profile does not run on the host")
	// ErrProfileConflict: something asked for beside the profile contradicts it.
	ErrProfileConflict = errors.New("conflicts with the profile")
	// ErrProfileUnsupported: the profile asks for something a host launch cannot give.
	ErrProfileUnsupported = errors.New("not supported for a profile that runs on the host")
)

// HostLaunch is a profile that runs on the host, turned into what the launcher needs.
type HostLaunch struct {
	Profile  string // the profile's name
	Digest   string // the manifest's digest, what a record of the session carries
	Provider string // the provider that launches its harness: "claude", "codex"
	Harness  string // the profile's harness, as the ledger names it: "claude-code"
	// OwnerDefaults says the profile starts with the owner's own setup (settings.inherit_user), so the owner's
	// default permission mode applies to it too. A profile that starts clean takes no default from the owner: it
	// starts in the harness's own mode unless the launch names one.
	OwnerDefaults bool
	// Launcher is what of aimux starts the session, as the ledger records it: "spawn" (the command, and the
	// word when none is set), "tui", "dashboard".
	Launcher string
	// Session is the session id the harness is started under, set by WithSession; empty when it chose its own.
	Session string
	Model   string // the model to start with; empty: the harness's own default
	Dir     string // the profile's working directory, empty when it names none; not a permission
	// Args are the harness's flags the profile adds to its command.
	Args []string
	// NotEnforced says, a sentence each, what the profile asks for that nothing holds on the host. A session on
	// the owner's machine is limited by the harness's own flags and by nothing else: only a sandbox holds network
	// and file limits. A frontend shows these at launch; it never starts such a profile in silence.
	NotEnforced []string
}

// HostProfileLaunch resolves a launch from a profile that runs on the host. provider and model are what the
// owner asked for beside the profile, empty when nothing: each must agree with the profile where the profile
// says something, and the provider chooses the harness when the profile pins none (hostOf). It refuses a profile that runs elsewhere, a harness nothing launches, and what a host launch
// cannot give (tool sets, which reach a session through the tool gateway of a sandbox; a clean slate for a
// harness with no adapter for it; a provider that is not its harness's). It is the one place every frontend resolves a host profile.
func HostProfileLaunch(m profile.Manifest, provider, model string) (HostLaunch, error) {
	if m.Runs != "host" {
		return HostLaunch{}, fmt.Errorf("%w: %q runs in %q, which starts through aimux remote serve", ErrProfileNotHost, m.Name, m.Runs)
	}
	host, err := hostOf(m, provider)
	if err != nil {
		return HostLaunch{}, err
	}
	want := host.Provider()
	if m.Model.Name != "" && model != "" && model != m.Model.Name {
		return HostLaunch{}, fmt.Errorf("%w: profile %q pins the model %s, and %s was asked for", ErrProfileConflict, m.Name, m.Model.Name, model)
	}
	if len(m.Tools) > 0 {
		return HostLaunch{}, fmt.Errorf("%w: profile %q lists tool sets, which reach a session through the tool gateway of a sandbox", ErrProfileUnsupported, m.Name)
	}
	launch := HostLaunch{Profile: m.Name, Digest: m.Digest(), Provider: want, Harness: host.Name(), Model: model, Dir: m.Dir, OwnerDefaults: m.Settings.InheritUser}
	if m.Model.Name != "" {
		launch.Model = m.Model.Name
	}
	if !m.Settings.InheritUser {
		// How a harness starts with nothing of the owner's is the harness's own knowledge.
		clean, ok := host.(harnessconfig.CleanStarter)
		if !ok {
			return HostLaunch{}, fmt.Errorf("%w: profile %q starts without the owner's settings, and %s has no way to do that here", ErrProfileUnsupported, m.Name, host.Name())
		}
		launch.Args = append(launch.Args, clean.CleanArgs()...)
	}
	if m.Network.Default == "deny" {
		launch.NotEnforced = append(launch.NotEnforced,
			"network: the profile allows only what it lists, and on the host nothing limits what a session reaches; a sandbox profile holds this")
	}
	if len(m.Files.Read) > 0 || len(m.Files.Write) > 0 {
		launch.NotEnforced = append(launch.NotEnforced,
			"files: the profile lists what may be read and written, and on the host a session reaches whatever you can; a sandbox profile holds this")
	}
	return launch, nil
}

// hostOf is the harness a launch from m runs under. A profile that pins one gets it, and a provider asked for
// beside it must be that harness's. A profile that pins none takes what was asked for: the provider named at the
// launch, else the one a migrated v1 profile carries (model.provider), else the first registered host. Two
// wishes that disagree are a conflict; one nothing registered can start is unsupported.
func hostOf(m profile.Manifest, provider string) (harnessconfig.Host, error) {
	if m.Harness != "" {
		host, ok := harnessconfig.HostFor(m.Harness)
		if !ok {
			return nil, fmt.Errorf("%w: profile %q names the harness %q, which nothing here launches", ErrProfileUnsupported, m.Name, m.Harness)
		}
		if provider != "" && provider != host.Provider() {
			return nil, fmt.Errorf("%w: profile %q runs %s, and %s was asked for", ErrProfileConflict, m.Name, host.Provider(), provider)
		}
		if m.Model.Provider != "" && m.Model.Provider != host.Provider() {
			return nil, fmt.Errorf("%w: profile %q names the provider %s, and its harness %s runs %s", ErrProfileUnsupported, m.Name, m.Model.Provider, m.Harness, host.Provider())
		}
		return host, nil
	}
	wanted := provider
	if m.Model.Provider != "" {
		if wanted != "" && wanted != m.Model.Provider {
			return nil, fmt.Errorf("%w: profile %q names the provider %s, and %s was asked for", ErrProfileConflict, m.Name, m.Model.Provider, wanted)
		}
		wanted = m.Model.Provider
	}
	if wanted == "" {
		return harnessconfig.Hosts()[0], nil
	}
	host, ok := harnessconfig.HostForProvider(wanted)
	if !ok {
		return nil, fmt.Errorf("%w: profile %q was asked to run %s, which nothing here starts from a profile", ErrProfileUnsupported, m.Name, wanted)
	}
	return host, nil
}
