package cmd

import (
	"github.com/zanetworker/aimux/internal/agent"
	aimuxcompose "github.com/zanetworker/aimux/internal/compose"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/search"
	"github.com/zanetworker/aimux/internal/spawn"
	"github.com/zanetworker/aimux/internal/trace"
)

// Deps holds all injectable dependencies for cobra subcommands.
type Deps struct {
	Discover         func() ([]agent.Agent, error)
	DiscoverSessions func(opts history.DiscoverOpts, dir string) ([]history.Session, error)
	PickSession      func(sessions []history.Session) (history.Session, error)
	ResumeBuilder    func(sessionID string, danger bool) (command, workDir string, err error)
	ResumeExec       func(sessionID string, danger bool)
	IndexSearch      func(query string, q sessionsIndexQuery) ([]search.Result, bool, error) // nil: legacy search
	FocusLive        func(sessionID string) (string, bool)                                   // nil: always resume
	LiveIDs          func() []string                                                         // nil: no live markers
	SpawnAgent       func(opts spawn.LaunchOpts) (pid int, tmuxSession string, err error)
	WebServer        func(port int) error
	Providers        []string
	Environments     map[string]config.EnvironmentConfig
	AgentConfigs     []config.AgentConfig
	ProfileStore     *profile.Store
	SkipPermissions  bool
	DefaultMode      string
	FeedbackPath     string
	TraceParsers     map[string]func(filePath string) ([]trace.Turn, error)
	ComposeEngine    *aimuxcompose.Engine
}

// RegisterAll wires all subcommands to rootCmd using the provided dependencies.
func RegisterAll(d Deps) {
	rootCmd.AddCommand(newVersionCmd())
	rootCmd.AddCommand(newAgentsCmd(d.Discover))
	sessionsSearch = sessionsSearchDeps{Index: d.IndexSearch, FocusLive: d.FocusLive, LiveIDs: d.LiveIDs}
	rootCmd.AddCommand(newSessionsCmd(d.DiscoverSessions, d.PickSession, d.ResumeExec))
	rootCmd.AddCommand(newResumeCmd(d.ResumeBuilder, d.ResumeExec, d.SkipPermissions))
	rootCmd.AddCommand(newSpawnCmd(d.Providers, d.SpawnAgent, d.DefaultMode, d.Environments, d.AgentConfigs))
	rootCmd.AddCommand(newEnvironmentsCmd(d.Environments))
	rootCmd.AddCommand(newConfigsCmd(d.AgentConfigs))
	rootCmd.AddCommand(newWebCmd(d.WebServer))
	rootCmd.AddCommand(newAgentContextCmd(d.Providers))
	if d.ProfileStore != nil {
		rootCmd.AddCommand(newProfileCmd(d.ProfileStore))
	}
	rootCmd.AddCommand(newFeedbackCmd(d.FeedbackPath))
	rootCmd.AddCommand(newKillCmd(d.Discover, d.ComposeEngine))
	rootCmd.AddCommand(newJumpCmd(d.Discover, controller.DefaultFocuser()))
	rootCmd.AddCommand(newCollectCmd())
	rootCmd.AddCommand(newMCPCmd())
	rootCmd.AddCommand(newModelCmd())
	for _, c := range newHarnessCmds(d.DefaultMode) {
		rootCmd.AddCommand(c)
	}
	rootCmd.AddCommand(newChatCmd())
	rootCmd.AddCommand(newRemoteCmd())
	rootCmd.AddCommand(newBrowserCmd())
	rootCmd.AddCommand(newToolsCmd())
	rootCmd.AddCommand(newServersCmd())
	rootCmd.AddCommand(newSandboxCmd())
	rootCmd.AddCommand(newRouterCmd())
	rootCmd.AddCommand(newSetupCmd())
	rootCmd.AddCommand(newEngineCmd(), newEnableCmd(), newDisableCmd())
	rootCmd.AddCommand(newDoctorCmd())

	// Build trace parser map for export command, converting function types.
	parsers := make(map[string]traceParserFn)
	for name, fn := range d.TraceParsers {
		parsers[name] = fn
	}
	rootCmd.AddCommand(newExportCmd(d.DiscoverSessions, parsers))
}
