package cmd

import (
	"context"
	"errors"
	"fmt"
	"github.com/zanetworker/aimux/internal/controller"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/modelproxy"
)

// How the proxy a shell points at answered.
const (
	routeProxyOK       = "ok"
	routeProxyDegraded = "degraded"
	routeProxyDown     = "down"      // nothing answers on the port
	routeProxyNotAimux = "not aimux" // something answers there, and it is not the model proxy
)

// routeProxy is what the proxy on the shell's port said of itself.
type routeProxy struct {
	State   string   `json:"state"`
	Build   string   `json:"build,omitempty"`
	Engines []string `json:"engines"`
	// EngineOn: whether the engine the session is on is one this proxy answers with. Absent when the proxy does
	// not answer, or is a build from before it listed its engines.
	EngineOn *bool `json:"engine_on,omitempty"`
}

type routeReport struct {
	SchemaVersion int `json:"schema_version"`
	modelproxy.Route
	Proxy *routeProxy `json:"proxy,omitempty"`
	// Last is the last answer of the session asked about, from the ledger: what it asked for and what answered.
	Last *controller.ServedLast `json:"last,omitempty"`
}

// routeAsk is what a route is asked about: the model the session is on, and, to learn what last answered it,
// the session and the ledger to look in.
type routeAsk struct {
	model, session, ledgerDir string
	// A status line's report of the session's context window: the tokens it takes and how many are used. Kept
	// in windowsPath when there is a session, a model and a window.
	window, used int
	windowsPath  string
	now          time.Time
}

// errRouteBroken: the shell's sessions go through a proxy that cannot answer them.
var errRouteBroken = errors.New("this shell's sessions go through the model proxy, and it cannot answer them as things are")

func newModelProxyRouteCmd() *cobra.Command {
	var model, session string
	var window, used int
	cmd := &cobra.Command{
		Use:   "route",
		Short: "Say where this shell's Claude Code sessions go: direct or through the model proxy, on which engine, and whether the proxy answers",
		Long: "Reads the shell's environment and, when its sessions go through a model proxy on this machine, that\n" +
			"proxy's keyless health answer. It prints one line, for a status line or a prompt:\n\n" +
			"  direct · anthropic claude-opus-5-5\n" +
			"  proxy :7385 ok · codex gpt-6.2-sol\n" +
			"  proxy :7385 DOWN · codex gpt-6.2-sol\n\n" +
			"--model names the model the session is on now, which follows /model; without it the model the shell pins\n" +
			"is used, if it pins one. --json gives the same as an object: through_proxy, port, mode (direct, engines,\n" +
			"codex, unmarked, elsewhere), engine, model, and proxy with its state (ok, degraded, down, not aimux),\n" +
			"build, engines and engine_on; refused, when the plain model named will be refused in this shell (it carries\n" +
			"only the proxy key, so Codex and engines named as <name>:<model>, Vertex included, can be reached, a plain Claude model cannot); and, with --session, last: what that session's main\n" +
			"conversation last asked for and what answered it, from the ledger, with same false when they differ.\n" +
			"--window and --used, with --session and --model, are a status line handing on what Claude Code told it of the\n" +
			"session's context window; it is kept in ~/.aimux/windows.json, where aimux models reads it. It never prints the proxy key and sends it nowhere.\n" +
			"Exits 1 when the sessions go through a proxy that does not answer, whose engine for that model is off, or\n" +
			"that will refuse the model.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			ask := routeAsk{model: model, session: session, window: window, used: used, now: time.Now()}
			if home, err := os.UserHomeDir(); err == nil {
				ask.ledgerDir = filepath.Join(home, ".aimux", "ledger")
				ask.windowsPath = filepath.Join(home, ".aimux", "windows.json")
			}
			return runProxyRouteFor(cmd.Context(), os.Getenv, ask, jsonOutput, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&session, "session", "", "A session's id or the start of it: adds what last answered its main conversation, from the ledger")
	cmd.Flags().IntVar(&window, "window", 0, "The session's context window in tokens, as Claude Code tells its status line; with --session and --model it is kept for aimux models")
	cmd.Flags().IntVar(&used, "used", 0, "With --window: the tokens of that window in use")
	cmd.Flags().StringVar(&model, "model", "", "The model the session is on now, as Claude Code names it (codex:gpt-6.2-sol, claude-opus-5-5)")
	return cmd
}

func runProxyRoute(ctx context.Context, getenv func(string) string, model string, asJSON bool, out io.Writer) error {
	return runProxyRouteFor(ctx, getenv, routeAsk{model: model}, asJSON, out)
}

func runProxyRouteFor(ctx context.Context, getenv func(string) string, ask routeAsk, asJSON bool, out io.Writer) error {
	report := routeReport{SchemaVersion: 1, Route: modelproxy.RouteOf(getenv, ask.model)}
	// What last answered the session: the one thing here that is a record, where the rest is what the shell says.
	// A ledger that cannot be read leaves it out; the route is still said.
	if ask.session != "" && ask.ledgerDir != "" {
		if last, ok, err := controller.LastAnswer(ask.ledgerDir, ask.session); err == nil && ok {
			report.Last = &last
		}
	}
	// What the status line says of the session's window is kept for `aimux models`. It is a note on the side: one
	// that cannot be kept changes nothing here.
	if ask.window > 0 && ask.session != "" && ask.model != "" && ask.windowsPath != "" {
		_, _ = controller.RecordWindow(ask.windowsPath, controller.WindowSeen{Session: ask.session, Model: ask.model, Window: ask.window, Used: ask.used, At: ask.now})
	}
	var broken error
	if report.Refused {
		broken = errRouteBroken
	}
	if report.Through {
		report.Proxy = askRouteProxy(ctx, report.Route)
		p := report.Proxy
		if (p.State != routeProxyOK && p.State != routeProxyDegraded) || (p.EngineOn != nil && !*p.EngineOn) {
			broken = errRouteBroken
		}
	}
	if asJSON {
		if err := writeJSON(out, report); err != nil {
			return err
		}
		return broken
	}
	_, _ = fmt.Fprintln(out, routeLine(report))
	return broken
}

// askRouteProxy reads the keyless health answer of the proxy the route names. It waits half a second at most: a
// status line calls this on every refresh.
func askRouteProxy(ctx context.Context, route modelproxy.Route) *routeProxy {
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	p := &routeProxy{State: routeProxyDown, Engines: []string{}}
	live, err := readModelLiveness(ctx, fmt.Sprintf("127.0.0.1:%d", route.Port))
	switch {
	case errors.Is(err, errStatusWrongProcess) || errors.Is(err, errStatusNoHealth):
		p.State = routeProxyNotAimux
		return p
	case err != nil:
		// An answer that is not the proxy's (a page, an empty body) is something else listening; no answer at
		// all is nothing there.
		var opErr *net.OpError
		noAnswer := errors.As(err, &opErr) || errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err)
		if !noAnswer {
			p.State = routeProxyNotAimux
		}
		return p
	case live.Service != modelproxy.LivenessService || (live.Status != routeProxyOK && live.Status != routeProxyDegraded):
		p.State = routeProxyNotAimux
		return p
	}
	p.State, p.Build = live.Status, live.Version
	if len(live.Engines) > 0 {
		p.Engines = live.Engines
		on := slices.Contains(live.Engines, route.Engine)
		p.EngineOn = &on
	}
	return p
}

func routeLine(r routeReport) string {
	what := r.Engine
	if r.Model != "" {
		what += " " + r.Model
	}
	switch {
	case r.Mode == modelproxy.RouteElsewhere:
		return "another gateway"
	case !r.Through:
		return "direct · " + what
	}
	state := r.Proxy.State
	if state == routeProxyDown || state == routeProxyNotAimux {
		state = map[string]string{routeProxyDown: "DOWN", routeProxyNotAimux: "NOT AIMUX"}[state]
	}
	line := fmt.Sprintf("proxy :%d %s · %s", r.Port, state, what)
	if r.Refused {
		line = fmt.Sprintf("proxy :%d %s · REFUSED %s: this shell reaches Codex and named engines (<name>:<model>), not a plain model", r.Port, state, r.Model)
	}
	if r.Proxy.EngineOn != nil && !*r.Proxy.EngineOn {
		line += fmt.Sprintf(" (the %s engine is off)", r.Engine)
	}
	// Said only when another model answered than the one asked for: the case nothing else on a screen shows.
	if r.Last != nil && !r.Last.Same {
		line += fmt.Sprintf(" · last answer: %s, asked %s", r.Last.Answered, r.Last.Asked)
	}
	return line
}
