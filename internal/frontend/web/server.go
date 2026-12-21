package web

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	aimuxcompose "github.com/zanetworker/aimux/internal/compose"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/plugin"
	"github.com/zanetworker/aimux/internal/sandboxsync"
	"github.com/zanetworker/aimux/internal/search"
	"github.com/zanetworker/aimux/internal/spawn"
	"github.com/zanetworker/aimux/internal/tasks"
	"github.com/zanetworker/aimux/internal/trace"
)

type Server struct {
	port             int
	runMu            sync.Mutex // guards listener and srv: Start sets them on its own goroutine
	listener         net.Listener
	srv              *http.Server
	discoverFn       func() ([]agent.Agent, error)
	launchFn         func(opts spawn.LaunchOpts) (spawn.LaunchResult, error)
	providerLookupFn func(providerName string) interface {
		ParseTrace(string) ([]trace.Turn, error)
	}
	killFn       func(pid int, tmuxSession string) error
	focuser      controller.Focuser
	ctrl         *controller.Controller
	pluginExec   *plugin.Executor
	cfg          config.Config
	taskProvider tasks.Provider
	recentDirsFn func(int) []RecentDirInfo
	// machine reads this machine's services, proxy diagnosis and engines; see SetMachineReaders.
	machine MachineReaders
	// sandboxSync keeps local copies of sandbox transcripts, read through the gateway; made on first use.
	sandboxSync *sandboxsync.Syncer
	sandboxOnce sync.Once
	// ledgerDir is where /api/meter reads the ledger; empty: ~/.aimux/ledger.
	ledgerDir     string
	searchFn      func(query string, includeAutomated bool) ([]search.Result, error)
	composeEngine *aimuxcompose.Engine
	sessionStore  *controller.SessionStore
	otelStore     controller.OTELLookup
	sessionRoots  []string // nil means defaultSessionRoots()
	activity      *controller.LocalActivity
	profiles      *controller.SessionProfiles
	spend         *controller.SessionSpend
	profileDir    string // where the owner's profiles are; the builtins are always listed

	// Discovery cache to avoid redundant ps/tmux scans
	cacheMu     sync.Mutex
	cacheAgents []agent.Agent
	cacheTime   time.Time
}

func NewServer(port int) *Server {
	return &Server{port: port, focuser: controller.DefaultFocuser()}
}

// SetFocuser replaces how the server raises an agent's terminal pane.
// remoteTraces reads a sandbox session's trace: its own transcript through the gateway, then telemetry.
func (s *Server) remoteTraces() controller.RemoteTraces {
	s.sandboxOnce.Do(func() {
		dir := ".aimux"
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".aimux")
		}
		s.sandboxSync = controller.NewSandboxSync(dir)
	})
	traces := controller.RemoteTraces{Store: s.otelStore, Sync: s.sandboxSync}
	if s.providerLookupFn != nil {
		if p := s.providerLookupFn("claude"); p != nil {
			traces.Parse = p.ParseTrace
		}
	}
	return traces
}

// SetLedgerDir says where the ledger is read from, for /api/meter. Unset, it is ~/.aimux/ledger.
func (s *Server) SetLedgerDir(dir string) { s.ledgerDir = dir }

// MachineReaders is how the server reads what `aimux status`, `aimux model proxy doctor` and `aimux engine list`
// print. The composition root supplies them, so the dashboard and the terminal answer from the same functions.
// One left nil makes its endpoint answer 503.
type MachineReaders struct {
	// Services is the document `aimux status --json` prints.
	Services func(context.Context) (any, error)
	// TaskList is the document `aimux tasks --json` prints; TaskScreen the one `aimux tasks get <id> --json` prints,
	// store.ErrNotFound for an unknown task.
	TaskList   func(context.Context) (any, error)
	TaskScreen func(context.Context, string) (any, error)
	// TaskDiff is a task's change with its findings (controller.ReadTaskDiff), or with round what its last fix
	// changed since the review before it (ReadTaskRoundDiff); with a file, one file of it with its findings placed
	// (ReadTaskFilePatch); store.ErrNotFound for an unknown task.
	TaskDiff func(ctx context.Context, id, file string, round bool) (any, error)
	// TaskAction does what aimux tasks retry (kind "retry", with abandoned --abandoned) or drop (kind "drop") does,
	// returning controller.TaskActionResult; a controller.TaskRefusal when the task's state does not allow it.
	TaskAction  func(ctx context.Context, id, kind string, abandoned bool) (any, error)
	ProxyDoctor func(context.Context) (controller.ProxyReport, error)
	// Engines is the document `aimux engine list --json` prints: engines, roles and subagent definitions.
	Engines func(context.Context) (any, error)
	// Models is the report `aimux models --json` prints: every model a session can name, with its engine, window,
	// price, the owner's names for it and how much it answered.
	Models func(context.Context) (any, error)
	// Budgets is each budgeted engine's spend this period, as aimux engine list shows it.
	Budgets func(context.Context) (any, error)
	// Findings is the report `aimux findings --json` prints: what is worth a look since a time, and what to do.
	Findings func(context.Context, time.Time) (controller.FindingsReport, error)
	// Corrections are the corrections detection recorded within a window (0 is every one): what `aimux evals
	// corrections --json` prints, and the System tab's Evals page.
	Corrections func(context.Context, time.Duration) (controller.CorrectionList, error)
	// Patterns is the Evals tab's front page within a window (0 is every correction): `aimux evals patterns --json`.
	Patterns func(context.Context, time.Duration) (controller.PatternReport, error)
	// FixPage is a failure type's fix page: `aimux evals fixes <type> --json`.
	FixPage func(context.Context, string) (controller.FixPage, error)
	// PatternCorrections is one pattern's corrections as reviewed, with the standing reviews by case key.
	PatternCorrections func(context.Context, string, time.Duration) (controller.CorrectionList, map[string]evals.Review, error)
	// System is one reading of the whole machine, the one the TUI's System view shows; the overview is made from it.
	System func(context.Context) controller.SystemSnapshot
	// Actions carry out what the overview's items offer (cmd.ActionRunners), and LedgerDir is where each
	// applied action is recorded; without them the System tab offers no actions.
	Actions   controller.ActionDeps
	LedgerDir string
}

func (s *Server) SetMachineReaders(m MachineReaders) { s.machine = m }

func (s *Server) SetFocuser(f controller.Focuser) {
	s.focuser = f
}

func (s *Server) SetDiscoverFunc(fn func() ([]agent.Agent, error)) {
	s.discoverFn = fn
}

// SetActivity makes every discovery carry the state service's activity
// (controller.LocalActivity), the words the TUI and the phone show.
func (s *Server) SetActivity(a *controller.LocalActivity) {
	s.activity = a
}

// SetProfileDir tells the server where the owner's profiles are, for GET /api/profiles.
func (s *Server) SetProfileDir(dir string) { s.profileDir = dir }

// SetProfiles makes every discovery carry the profile each session was started from
// (controller.SessionProfiles), as the TUI shows it.
func (s *Server) SetProfiles(p *controller.SessionProfiles) {
	s.profiles = p
}

// SetSpend makes every discovery carry each session's cost priced from the ledger (controller.SessionSpend), as
// the TUI shows it; the header, the cards and /api/costs sum it.
func (s *Server) SetSpend(sp *controller.SessionSpend) {
	s.spend = sp
}

func (s *Server) SetLaunchFunc(fn func(opts spawn.LaunchOpts) (spawn.LaunchResult, error)) {
	s.launchFn = fn
}

func (s *Server) SetProviderLookup(fn func(string) interface {
	ParseTrace(string) ([]trace.Turn, error)
}) {
	s.providerLookupFn = fn
}

func (s *Server) SetKillFunc(fn func(pid int, tmuxSession string) error) {
	s.killFn = fn
}

func (s *Server) cachedDiscover() ([]agent.Agent, error) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	if time.Since(s.cacheTime) < 2*time.Second && s.cacheAgents != nil {
		return s.cacheAgents, nil
	}

	agents, err := s.discoverFn()
	if err != nil {
		return nil, err
	}
	s.enrichRemoteAgents(agents)
	s.activity.Apply(agents)
	s.profiles.Apply(agents)
	s.spend.Apply(agents)
	s.cacheAgents = agents
	s.cacheTime = time.Now()
	return agents, nil
}

func (s *Server) SetController(ctrl *controller.Controller) {
	s.ctrl = ctrl
}

// enrichRemoteAgents fills SessionID, ProviderName, WorkingDir, and Name for
// remote sandbox agents using metadata stored at launch time. It is called by
// both the SSE handler and any request handler that needs accurate agent state.
func (s *Server) enrichRemoteAgents(agents []agent.Agent) {
	if s.sessionStore == nil {
		return
	}
	for i := range agents {
		if agents[i].Location != "remote" || agents[i].SandboxName == "" {
			continue
		}
		meta := s.sessionStore.GetMeta(agents[i].SandboxName)
		if meta.SessionID != "" {
			agents[i].SessionID = meta.SessionID
		}
		if meta.Provider != "" {
			agents[i].ProviderName = meta.Provider
		}
		if meta.Dir != "" {
			agents[i].WorkingDir = meta.Dir
			agents[i].Name = filepath.Base(meta.Dir)
		}
	}
}

func (s *Server) SetPluginExecutor(exec *plugin.Executor) {
	s.pluginExec = exec
}

func (s *Server) SetConfig(cfg config.Config) {
	s.cfg = cfg
}

func (s *Server) SetTaskProvider(tp tasks.Provider) {
	s.taskProvider = tp
}

type RecentDirInfo struct {
	Path    string `json:"path"`
	Display string `json:"display"`
	Age     string `json:"age"`
}

// SetSearchFunc wires session search (the shared internal/search index);
// includeAutomated is the dashboard's Automated switch.
func (s *Server) SetSearchFunc(fn func(query string, includeAutomated bool) ([]search.Result, error)) {
	s.searchFn = fn
}

func (s *Server) SetRecentDirsFunc(fn func(int) []RecentDirInfo) {
	s.recentDirsFn = fn
}

func (s *Server) SetComposeEngine(engine *aimuxcompose.Engine) {
	s.composeEngine = engine
}

func (s *Server) SetSessionStore(store *controller.SessionStore) {
	s.sessionStore = store
}

func (s *Server) SetOTELStore(store controller.OTELLookup) {
	s.otelStore = store
}

func (s *Server) Start() error {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Remote backend health — checks whether the configured gateway is reachable.
	// Used by the web dashboard header and launch dialog to surface gateway issues.
	mux.HandleFunc("GET /api/health/remote", s.handleRemoteHealth)

	mux.HandleFunc("GET /api/events", s.handleSSE)

	mux.HandleFunc("POST /api/agents/launch", s.handleLaunch)
	mux.HandleFunc("POST /api/agents/{id}/annotate", s.handleAnnotateTurn)
	mux.HandleFunc("POST /api/agents/{id}/archive", s.handleArchive)
	mux.HandleFunc("POST /api/sessions/{id}/annotate", s.handleAnnotateTurn)
	mux.HandleFunc("GET /api/sessions/{id}/annotations", s.handleGetAnnotations)
	mux.HandleFunc("POST /api/sessions/meta", s.handleUpdateSessionMeta)
	mux.HandleFunc("GET /api/sessions/meta", s.handleGetSessionMeta)
	mux.HandleFunc("GET /api/agents/{id}/diff", s.handleDiff)
	mux.HandleFunc("GET /api/agents/{id}/trace", s.handleGetTrace)
	mux.HandleFunc("GET /api/trace", s.handleFastTrace)
	mux.HandleFunc("GET /api/history", s.handleHistory)
	mux.HandleFunc("POST /api/trace/subscribe/{sessionId}", s.handleTraceSubscribe)
	mux.HandleFunc("POST /api/trace/unsubscribe/{sessionId}", s.handleTraceUnsubscribe)
	mux.HandleFunc("/api/terminal/{session}", s.handleTerminal)
	mux.HandleFunc("GET /api/terminal/sandbox/{sandbox}", s.handleTerminalSandbox)
	mux.HandleFunc("/api/terminal-resume/{id}", s.handleTerminalResume)
	mux.HandleFunc("POST /api/sessions/generate-titles", s.handleGenerateTitles)
	mux.HandleFunc("GET /api/sessions/diffs", s.handleSessionDiffs)
	mux.HandleFunc("GET /api/search", s.handleSearch)
	mux.HandleFunc("GET /api/config/roi", s.handleGetROIConfig)
	mux.HandleFunc("POST /api/sessions/{id}/export/jsonl", s.handleExportJSONL)
	mux.HandleFunc("POST /api/sessions/{id}/export/otel", s.handleExportOTEL)

	mux.HandleFunc("GET /api/plugins", s.handlePlugins)
	mux.HandleFunc("GET /api/plugins/{name}/data", s.handlePluginData)
	mux.HandleFunc("POST /api/insight", s.handleInsight)

	mux.HandleFunc("GET /api/costs", s.handleCosts)
	mux.HandleFunc("GET /api/meter", s.handleMeter)
	mux.HandleFunc("GET /api/timeline", s.handleTimeline)
	mux.HandleFunc("GET /api/findings", s.handleFindings)
	mux.HandleFunc("GET /api/evals/corrections", s.handleCorrections)
	mux.HandleFunc("GET /api/evals/patterns", s.handleEvalsPatterns)
	mux.HandleFunc("GET /api/evals/fixes", s.handleEvalsFixes)
	mux.HandleFunc("GET /api/system/overview", s.handleSystemOverview)
	mux.HandleFunc("GET /api/actions", s.handleActions)
	mux.HandleFunc("POST /api/actions/{id...}", s.handleAction)
	mux.HandleFunc("GET /api/profiles", s.handleProfiles)
	mux.HandleFunc("GET /api/services", s.handleServices)
	mux.HandleFunc("GET /api/proxy/doctor", s.handleProxyDoctor)
	mux.HandleFunc("GET /api/engines", s.handleEngines)
	mux.HandleFunc("GET /api/queue/tasks", s.handleQueueTasks)
	mux.HandleFunc("GET /api/queue/tasks/{id}", s.handleQueueTask)
	mux.HandleFunc("GET /api/queue/tasks/{id}/diff", s.handleQueueTaskDiff)
	mux.HandleFunc("POST /api/queue/tasks/{id}/retry", s.handleQueueTaskRetry)
	mux.HandleFunc("POST /api/queue/tasks/{id}/drop", s.handleQueueTaskDrop)
	mux.HandleFunc("GET /api/budgets", s.handleBudgets)
	mux.HandleFunc("GET /api/models", s.handleModels)
	mux.HandleFunc("GET /api/agents", s.handleAgents)
	mux.HandleFunc("GET /api/agent-configs", s.handleAgentConfigs)
	mux.HandleFunc("GET /api/environments", s.handleEnvironments)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	mux.HandleFunc("POST /api/agents/{id}/kill", s.handleKill)
	mux.HandleFunc("POST /api/agents/{id}/focus", s.handleFocus)

	mux.HandleFunc("GET /api/directories/browse", s.handleBrowseDir)
	mux.HandleFunc("GET /api/directories/recent", s.handleRecentDirs)

	mux.HandleFunc("GET /api/quick-launch", s.handleQuickLaunchDirs)

	mux.HandleFunc("GET /api/teams", s.handleTeams)
	mux.HandleFunc("GET /api/health/providers", s.handleProviderHealth)

	mux.HandleFunc("GET /api/tasks/lists", s.handleTaskLists)
	mux.HandleFunc("GET /api/tasks", s.handleTasks)
	mux.HandleFunc("POST /api/tasks/{id}/complete", s.handleTaskComplete)
	mux.HandleFunc("POST /api/tasks/{id}/reopen", s.handleTaskReopen)

	sub, err := fs.Sub(staticFiles, "dist")
	if err != nil {
		return fmt.Errorf("embed sub: %w", err)
	}
	mux.Handle("/", http.FileServerFS(sub))

	addr := fmt.Sprintf("127.0.0.1:%d", s.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	srv := &http.Server{
		Handler:           localOnly(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.runMu.Lock()
	s.listener, s.srv = ln, srv
	s.runMu.Unlock()

	return srv.Serve(ln)
}

func (s *Server) Stop() {
	s.runMu.Lock()
	srv := s.srv
	s.runMu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

func (s *Server) URL() string {
	s.runMu.Lock()
	ln := s.listener
	s.runMu.Unlock()
	if ln == nil {
		return ""
	}
	return fmt.Sprintf("http://%s", ln.Addr().String())
}
