package harnessconfig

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

// hosts is every harness a profile can start on the host. Adding one is a type in this package and a line here.
var hosts = []Host{claudeCode{}, codexCLI{}, geminiCLI{}}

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

// codexCLI and geminiCLI start on the host and nothing more yet: no clean start, no session id at start.
type codexCLI struct{}

func (codexCLI) Name() string     { return "codex" }
func (codexCLI) Provider() string { return "codex" }

type geminiCLI struct{}

func (geminiCLI) Name() string     { return "gemini-cli" }
func (geminiCLI) Provider() string { return "gemini" }
