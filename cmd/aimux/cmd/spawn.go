package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/deliver"
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/profile"
	agents "github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/spawn"
	"golang.org/x/term"
)

type spawnFn func(opts spawn.LaunchOpts) (pid int, tmuxSession string, err error)

func newSpawnCmd(validProviders []string, spawnAgent spawnFn, defaultMode string, environments map[string]config.EnvironmentConfig, agentConfigs ...[]config.AgentConfig) *cobra.Command {
	var dir, model, mode, prompt string
	var runtime, execution, shell, sessionMgr string
	var envFlag string
	var otel bool
	var dryRun bool
	var wait bool
	var profileName string
	var inSandbox bool
	var profileTimes int
	var deliverTarget string

	var configs []config.AgentConfig
	if len(agentConfigs) > 0 {
		configs = agentConfigs[0]
	}

	cmd := &cobra.Command{
		Use:   "spawn [provider|config-name]",
		Short: "Start a new AI agent session",
		Long: fmt.Sprintf("Launch a new AI agent session. Argument is a provider (%s) or a named config from agents.yaml.\n\n"+
			"With --profile the session starts from a profile that runs on the host (aimux profile list). A profile\n"+
			"that pins no agent (coding, base) runs under the provider you name, or Claude Code when you name none;\n"+
			"one that pins an agent refuses another. An agent that cannot do what the profile asks is refused. The profile's\n"+
			"settings become the agent's own flags. Limits only a sandbox can hold (network, files) are not enforced on\n"+
			"the host, and the command says so.\n\n"+
			"A profile that runs in a sandbox (research) starts a session in a fresh sandbox of its own, with this terminal\n"+
			"attached; aimux stays its parent and deletes the sandbox when the session ends. It needs the model proxy's\n"+
			"sandbox entrance on and a terminal, takes --mode (else the profile's own mode) and --dry-run (--json only with\n"+
			"--dry-run), and refuses the flags it cannot honour yet.",
			strings.Join(validProviders, ", ")),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			provider := ""
			if len(args) == 1 {
				provider = args[0]
			}
			if profileTimes > 1 { // the last one must not choose where the session runs
				return fmt.Errorf("--profile given more than once: name one profile")
			}
			if inSandbox && profileName == "" {
				return fmt.Errorf("--in-sandbox needs --profile <a profile that runs in a sandbox>")
			}
			var fromProfile controller.HostLaunch
			if profileName != "" {
				user, err := loadUserProfiles(cmd)
				if err != nil {
					return err
				}
				m, err := profile.Resolve(profileName, user)
				if err != nil {
					return err
				}
				if inSandbox && m.Runs != "sandbox" { // the TUI's sandbox pane: never a session on this machine
					return fmt.Errorf("profile %s does not run in a sandbox (it runs %s)", m.Name, m.Runs)
				}
				if m.Runs == "sandbox" { // the same command starts it, in a sandbox of its own
					return spawnSandbox(cmd, m, provider, mode, dryRun)
				}
				if fromProfile, err = controller.HostProfileLaunch(m, provider, model); err != nil {
					return err
				}
				// The session gets an id now, so the ledger can say which profile it came from.
				fromProfile = fromProfile.WithSession(uuid.NewString())
				provider, model = fromProfile.Provider, fromProfile.Model
				if dir == "" {
					dir = fromProfile.Dir
				}
				for _, note := range fromProfile.NotEnforced {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "profile %s, not enforced on the host: %s\n", fromProfile.Profile, note)
				}
			}
			if provider == "" {
				return fmt.Errorf("name a provider (%s), a config from agents.yaml, or a profile with --profile", strings.Join(validProviders, ", "))
			}

			// Check if it's a named agent config
			var matchedConfig *config.AgentConfig
			for i := range configs {
				// A profile has already named the agent: a config of the same name must not replace it.
				if fromProfile.Profile == "" && configs[i].Name == provider {
					matchedConfig = &configs[i]
					break
				}
			}

			if matchedConfig != nil {
				provider = matchedConfig.Runtime
				if model == "" && matchedConfig.Model != "" {
					model = matchedConfig.Model
				}
				if prompt == "" && matchedConfig.Prompt != "" {
					prompt = matchedConfig.Prompt
				}
			} else {
				valid := false
				for _, vp := range validProviders {
					if provider == vp {
						valid = true
						break
					}
				}
				if !valid {
					return fmt.Errorf("unknown provider or config %q (providers: %s; run 'aimux configs' to see named configs)",
						provider, strings.Join(validProviders, ", "))
				}
			}

			if dir == "" {
				dir, _ = os.Getwd()
			}
			// The owner's default mode (default_mode) is for sessions that start with the owner's own setup. A
			// profile that starts clean does not take it: a global "bypass" must not reach a restricted profile.
			modeDefault := defaultMode
			if fromProfile.Profile != "" && !fromProfile.OwnerDefaults {
				modeDefault = ""
			}
			mode = controller.ResolveMode(mode, modeDefault)
			// Before anything is planned, printed or recorded: a mode the agent does not have is refused.
			if err := agents.CheckMode(provider, mode); err != nil {
				return err
			}

			if envFlag != "" {
				envCfg, ok := environments[envFlag]
				if !ok {
					return fmt.Errorf("unknown environment %q (available: %s)",
						envFlag, strings.Join(controller.EnvironmentNames(environments), ", "))
				}
				runtime = controller.ResolveLaunchRuntime(envCfg)
			}
			// A runtime this command cannot carry out is refused before anything is planned, printed or
			// recorded. It used to run on this machine instead, which is not what a sandbox was asked for.
			if runtime != "" && runtime != controller.RuntimeLocal && runtime != controller.RuntimeContainer {
				where := "the " + runtime + " runtime"
				if envFlag != "" {
					where = "the " + envFlag + " environment"
				}
				return fmt.Errorf("%s runs a session away from this machine, which aimux spawn cannot start; use the TUI launcher (:new) or the dashboard", where)
			}
			if sessionMgr == "direct" {
				return fmt.Errorf("--session direct is gone: it started the agent with nothing to type to it or read its answer. Use here, tmux or iterm")
			}
			scripted := jsonOutput || wait || deliverTarget != ""
			if sessionMgr == "" && (runtime == "" || runtime == "local") {
				// Typed at a terminal, the session starts where it was typed, as the agent itself would.
				sessionMgr = controller.DefaultSessionManager(spawnOnTerminal(), scripted)
			}
			if sessionMgr == "here" && !spawnOnTerminal() && !dryRun {
				return fmt.Errorf("--session here needs a terminal to hand over, and this command has none; use --session tmux")
			}
			if sessionMgr == "here" && scripted {
				return fmt.Errorf("--session here runs the session in this terminal, so it has no answer to print, wait on or deliver; use --session tmux")
			}
			if err := controller.CheckSessionManager(sessionMgr, runtime, wait); err != nil {
				return err
			}
			// A launch from no profile is recorded too, so a session aimux started is told from one typed by hand.
			if fromProfile.Profile == "" && (runtime == "" || runtime == "local") {
				fromProfile = controller.PlainHostLaunch(provider).WithSession(uuid.NewString())
			}
			if fromProfile.Profile != "" && runtime != "" && runtime != "local" {
				return fmt.Errorf("profile %s runs on the host, and the runtime asked for is %s", fromProfile.Profile, runtime)
			}

			if dryRun {
				if jsonOutput {
					result := map[string]any{
						"provider":        provider,
						"dir":             dir,
						"model":           model,
						"mode":            mode,
						"prompt":          prompt,
						"runtime":         runtime,
						"execution":       execution,
						"shell":           shell,
						"session_manager": sessionMgr,
						"otel":            otel,
						"dry_run":         true,
						"wait":            wait,
					}
					if fromProfile.Session != "" {
						result["session_id"] = fromProfile.Session
					}
					if fromProfile.Profile != "" {
						result["profile"], result["profile_digest"], result["harness"] = fromProfile.Profile, fromProfile.Digest, fromProfile.Harness
						result["extra_args"], result["not_enforced"] = append([]string{}, fromProfile.Args...), append([]string{}, fromProfile.NotEnforced...)
					}
					b, _ := json.MarshalIndent(result, "", "  ")
					if deliverTarget != "" && deliverTarget != "stdout" {
						if err := deliver.Deliver(b, deliverTarget); err != nil {
							return err
						}
						_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Delivered to %s\n", deliverTarget)
					} else {
						_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
					}
				} else {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Would spawn %s in %s\n", provider, dir)
					if model != "" {
						_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Model: %s\n", model)
					}
				}
				return nil
			}

			if spawnAgent == nil {
				return fmt.Errorf("spawn not configured")
			}

			opts := spawn.LaunchOpts{
				Provider:       provider,
				Dir:            dir,
				Model:          model,
				Mode:           mode,
				Prompt:         prompt,
				Runtime:        runtime,
				Execution:      execution,
				Shell:          shell,
				SessionManager: sessionMgr,
				OTELEnabled:    otel,
				Profile:        fromProfile.Profile,
				ExtraArgs:      fromProfile.Args,
			}
			// Let the destination shell's route choose the picker, after its startup files run.
			ownerSetup := fromProfile.Profile == "" || fromProfile.OwnerDefaults
			if host, known := harnessconfig.HostForProvider(provider); known && ownerSetup && (runtime == "" || runtime == controller.RuntimeLocal) {
				if _, prepares := host.(harnessconfig.PickerWriter); prepares {
					wrapper, err := os.Executable()
					if err != nil {
						return fmt.Errorf("locate aimux for the destination shell: %w", err)
					}
					opts.HarnessWrapper = wrapper
				}
			}
			// A profile that leaves out the owner's setup is recorded before it starts, or not started: the
			// resume check knows it by that line alone.
			home, herr := os.UserHomeDir() // none known: RecordBeforeStart refuses a clean launch
			recordedFirst, rerr := controller.RecordBeforeStart(filepath.Join(home, ".aimux", "ledger"), fromProfile, time.Now())
			if rerr != nil {
				return rerr
			}
			record := func() {
				if recordedFirst {
					return
				}
				if fromProfile.Profile != "" && fromProfile.Session == "" {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "profile %s not recorded in the ledger: %s takes no session id at start\n", fromProfile.Profile, fromProfile.Harness)
				}
				if fromProfile.Session == "" {
					return
				}
				// A ledger that cannot be written is said, never a reason to fail this launch (it loads the owner's setup).
				if herr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "not recorded in the ledger: %v\n", herr)
				} else if rerr := controller.RecordLaunch(filepath.Join(home, ".aimux", "ledger"), fromProfile, time.Now()); rerr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "not recorded in the ledger: %v\n", rerr)
				}
			}
			// A launch in this terminal replaces aimux with the agent, so what it records is written first.
			if sessionMgr == "here" {
				record()
			}
			pid, tmuxSession, err := spawnAgent(opts)
			if err != nil {
				return fmt.Errorf("spawn failed: %w", err)
			}
			if sessionMgr != "here" {
				record()
			}

			if jsonOutput {
				result := map[string]any{
					"provider":     provider,
					"pid":          pid,
					"tmux_session": tmuxSession,
					"dir":          dir,
				}
				if fromProfile.Session != "" {
					result["session_id"] = fromProfile.Session
				}
				if fromProfile.Profile != "" {
					result["profile"] = fromProfile.Profile
				}
				b, _ := json.MarshalIndent(result, "", "  ")
				if deliverTarget != "" && deliverTarget != "stdout" {
					if err := deliver.Deliver(b, deliverTarget); err != nil {
						return err
					}
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Delivered to %s\n", deliverTarget)
				} else {
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
				}
			} else {
				if tmuxSession != "" {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Spawned %s (tmux: %s)\n", provider, tmuxSession)
				} else {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Spawned %s in a pane of this window\n", provider)
				}
			}

			if wait && tmuxSession != "" {
				start := time.Now()
				for {
					time.Sleep(5 * time.Second)
					// #nosec G204
					checkCmd := exec.Command("tmux", "has-session", "-t", tmuxSession)
					if err := checkCmd.Run(); err != nil {
						break
					}
				}
				duration := time.Since(start)
				if jsonOutput {
					waitResult := map[string]any{
						"provider":     provider,
						"tmux_session": tmuxSession,
						"waited":       true,
						"duration_s":   int(duration.Seconds()),
					}
					b, _ := json.MarshalIndent(waitResult, "", "  ")
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
				} else {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Session %s exited after %s\n", tmuxSession, duration.Round(time.Second))
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVar(&dir, "dir", "", "Working directory (default: current)")
	cmd.Flags().StringVar(&model, "model", "", "Model override")
	cmd.Flags().Var(&countedString{value: &profileName, times: &profileTimes}, "profile", "Start from a profile: on the host, or in a fresh sandbox of its own as the profile says (aimux profile list)")
	cmd.Flags().StringVar(&mode, "mode", "", "Permission mode, the same words for every agent: plan, acceptEdits, dontAsk, bypass (default: default_mode in the config, else the agent's own)")
	cmd.Flags().StringVar(&prompt, "prompt", "", "Initial prompt")
	cmd.Flags().StringVar(&runtime, "runtime", "", "Runtime: local (default) or container")
	cmd.Flags().StringVar(&envFlag, "environment", "", "Named environment (from config.yaml environments section)")
	cmd.Flags().StringVar(&execution, "execution", "", "Execution: local (default) or hybrid")
	cmd.Flags().StringVar(&shell, "shell", "", "Login shell (default: $SHELL)")
	cmd.Flags().StringVar(&sessionMgr, "session", "", "Where it starts: here (this terminal, the default when typed at one), tmux (the default for scripts: --json, --wait, --deliver), or iterm (a new pane of this iTerm2 window)")
	cmd.Flags().BoolVar(&otel, "otel", false, "Enable OTEL telemetry")
	cmd.Flags().BoolVar(&inSandbox, "in-sandbox", false, "Refuse unless the profile runs in a sandbox (the TUI's sandbox pane)")
	_ = cmd.Flags().MarkHidden("in-sandbox")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show spawn command without executing")
	cmd.Flags().BoolVar(&wait, "wait", false, "Block until the spawned session exits")
	cmd.Flags().StringVar(&deliverTarget, "deliver", "", "Delivery target: stdout (default), file:<path>, webhook:<url>")
	return cmd
}

// spawnOnTerminal says whether a person is at a terminal: both the input and the output of the command are one.
var spawnOnTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) // #nosec G115 -- file descriptors
}

// countedString is a string flag that counts how often it is given, so a command can refuse a repeat instead of
// letting the last one win.
type countedString struct {
	value *string
	times *int
}

func (c *countedString) String() string {
	if c.value == nil {
		return ""
	}
	return *c.value
}

func (c *countedString) Set(v string) error { *c.value = v; *c.times++; return nil }

func (c *countedString) Type() string { return "string" }
