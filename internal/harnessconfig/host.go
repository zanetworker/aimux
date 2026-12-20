package harnessconfig

import "strings"

// Host is a harness that can be started on the owner's machine. It is the one registration a harness needs for a
// profile to launch it there: its name as profiles and the ledger write it, and the provider that launches it.
// What more it can do is said by the optional interfaces below, each on its own: a harness without one is still
// launched, and the caller says what that costs.
type Host interface {
	Name() string     // "claude-code"
	Provider() string // the provider.Provider that launches it: "claude"
}

// CleanStarter is a Host that can start with nothing of the owner's: no settings, skills or hooks, and no MCP
// servers from any configuration. A profile with settings.inherit_user false needs it.
type CleanStarter interface {
	CleanArgs() []string
}

// SessionStarter is a Host that can start under a session id chosen beforehand (a UUID), which is how a launch
// is written to the ledger before the harness has made a call.
type SessionStarter interface {
	SessionArgs(id string) []string
}

// TerminalStarter is a harness that can start an interactive terminal session in a sandbox with exactly what a
// profile allows: its tools, its settings, its model, under a session id chosen beforehand. The arguments follow
// the harness's own command name.
type TerminalStarter interface {
	TerminalArgs(c Capabilities, sessionID string) ([]string, error)
	// TerminalPermission splits the caller's arguments into the harness's permission flags, which a sandbox
	// session passes on to the harness, and the rest, which it refuses. An error: a permission flag is malformed.
	TerminalPermission(args []string) (permission, rest []string, err error)
	// TerminalPrepare is POSIX sh, run in the sandbox's working folder before the harness starts: what a fresh
	// sandbox needs so the session opens at its prompt (first-run state). It never removes or replaces what is
	// already there.
	TerminalPrepare() string
}

// SetupRooter is a harness that says where its owner's setup lives (rules, skills, hooks, tools, knowledge): the
// folders a fix aimux proposes may land under.
type SetupRooter interface {
	SetupRoots(home string) []string
}

// hosts is every harness a profile can start on the host. Adding one is a type in this package and a line here,
// once the provider it names is one provider.NewRegistry builds: a host nothing can launch is not registered.
var hosts = []Host{claudeCode{}, codexCLI{}}

// Hosts lists the registered hosts, in order; the first is the default.
func Hosts() []Host { return append([]Host(nil), hosts...) }

// HostFor is the host named name ("claude-code").
func HostFor(name string) (Host, bool) {
	for _, h := range hosts {
		if h.Name() == name {
			return h, true
		}
	}
	return nil, false
}

// HostForProvider is the host a provider launches ("claude").
func HostForProvider(provider string) (Host, bool) {
	for _, h := range hosts {
		if h.Provider() == provider {
			return h, true
		}
	}
	return nil, false
}

// codexCLI starts on the host and nothing more yet: no clean start, no session id at start.
type codexCLI struct{}

func (codexCLI) Name() string     { return "codex" }
func (codexCLI) Provider() string { return "codex" }

// ArgsReader is a Host that can read its own command line: a launch asks it what the caller's arguments mean
// rather than knowing any harness's flags itself. A host without it is launched exactly as the caller wrote
// it, since another harness's flag vocabulary is not this one's.
type ArgsReader interface {
	// StartsNewSession: this command line starts a new session aimux may prepare. False when the run carries
	// on a session, names a session id of its own, or starts no session at all (a version or help request,
	// or one of the harness's own subcommands).
	StartsNewSession(args []string) bool
	// SetsPermission: the arguments already say how much the session may do, so a default must not be added.
	SetsPermission(args []string) bool
}

// PickerWriter is a Host whose model picker aimux can fill in, given a settings file it has written.
type PickerWriter interface {
	// PickerArgs go before the caller's own arguments, so a file of the caller's wins.
	PickerArgs(path string) []string
	// WithoutPickerArgs is args less every picker file ours says is one aimux wrote: a restart that reuses an
	// earlier command line carries the earlier launch's file, which would win over the new one as the later.
	WithoutPickerArgs(args []string, ours func(path string) bool) []string
}

// anyFlag is whether the arguments hold one of the flags: by itself, as the name of a --name=value pair, as
// one letter of a cluster of short flags (-cp is -c -p), or as a short flag with its value attached
// (-r<id>). Every argument is read, a bare -- included: a harness may take that token as an option's value
// and keep parsing, and missing a flag of the caller's would add one over their choice, while reading one
// that is only text adds nothing. The second is the safe way to be wrong.
func anyFlag(args []string, flags map[string]bool) bool {
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		if flags[name] {
			return true
		}
		for _, letter := range shortFlags(name) {
			if flags["-"+string(letter)] {
				return true
			}
		}
	}
	return false
}

// shortFlags is the short flags an argument may hold: the letters of a cluster (-cp), or the first letter
// alone when what follows is a value attached to it (-r<id>). Nothing for a long flag or a plain word.
func shortFlags(arg string) string {
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return ""
	}
	letters := arg[1:]
	for i, r := range letters {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return letters[:i]
		}
	}
	return letters
}

// anyWord is whether the arguments hold one of the words as an argument of its own. A flag's value counts:
// a harness's own subcommand may follow its global options, and without that harness's table of which option
// takes a value, a value that reads as one of the words is taken for it. Reading a word of a prompt as a
// subcommand only means a launch adds nothing, which is the safe way to be wrong.
func anyWord(args []string, words map[string]bool) bool {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") && words[arg] {
			return true
		}
	}
	return false
}
