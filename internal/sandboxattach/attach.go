// Package sandboxattach starts an interactive Claude Code session in a sandbox of its own, reaching the model only
// through the model proxy's sandbox entrance (stage 4d, phase 2, slice 4; docs/superpowers/specs/
// 2026-12-03-interactive-sandboxes.md and 2026-12-04-interactive-sandbox-step0.md).
//
// The session's pass (a lease) is what the entrance identifies it by. The attaching process puts it, renews it
// while the session is attached, and ends it on detach. It reaches Claude Code in the X-Aimux-Lease header
// (ANTHROPIC_CUSTOM_HEADERS), never in an address, where OpenShell's request log would keep it, and never on a
// command line: it is written over stdin into a file the launch command reads and deletes before Claude Code
// starts. Claude Code's own login is an OpenShell placeholder, bound by the profile's policy to the entrance.
//
// This package names no frontend: the command line and the TUI attach through it.
package sandboxattach

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/sandboxlaunch"
)

// What a plan can be refused for.
var (
	ErrNotSandbox  = errors.New("the profile does not run in a sandbox")
	ErrEntranceOff = errors.New("the model proxy's sandbox entrance is off: set parts.inference-proxy.sandbox_entrance: true in ~/.aimux/config.yaml (with the Anthropic engine on), run aimux sandbox setup once, then aimux setup --apply")
	ErrBadSession  = errors.New("a session id must be a lowercase UUID")
)

// RenewEvery is how often an attach renews its pass: well inside the pass's lifetime, and soon after a proxy
// restart, which forgets every pass, since Claude Code retries a refused call for only 10 to 20 seconds.
const RenewEvery = 10 * time.Second

var sessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Attach is one planned session: its profile, a sandbox of its own and the policy compiled for it, the session id
// Claude Code starts under, and the entrance as the sandbox reaches it.
type Attach struct {
	Profile  string
	Sandbox  string
	Session  string
	BaseURL  string
	Compiled profile.Compiled
	// ClaudeArgs are the harness's arguments for the session: the profile's tools, settings and model, and the
	// session id (harnessconfig.TerminalStarter).
	ClaudeArgs []string
	// Prepare is the harness's own preparation of a fresh sandbox (harnessconfig.TerminalStarter.TerminalPrepare),
	// run before it starts.
	Prepare string
}

// Plan is a fresh attach for m, compiled as c with the entrance on entrancePort. It refuses a profile that does not
// run in a sandbox, and the entrance off: a sandbox started otherwise would reach the model without the record.
func Plan(m profile.Manifest, c profile.Compiled, entrancePort int, newSession func() string, callerArgs ...string) (Attach, error) {
	if m.Runs != "sandbox" {
		return Attach{}, fmt.Errorf("%w: %s runs %q", ErrNotSandbox, m.Name, m.Runs)
	}
	if entrancePort <= 0 || !slices.Contains(c.Providers, profile.EntranceProvider) {
		return Attach{}, ErrEntranceOff
	}
	session := newSession()
	if !sessionID.MatchString(session) {
		return Attach{}, fmt.Errorf("%w: %q", ErrBadSession, session)
	}
	harness := c.Harness
	if harness == "" {
		// A profile that pins no agent runs, in a sandbox, the one the sandbox's image carries: the first host.
		harness = harnessconfig.Hosts()[0].Name()
	}
	adapter, err := harnessconfig.For(harness)
	starter, ok := adapter.(harnessconfig.TerminalStarter)
	if err != nil || !ok {
		return Attach{}, fmt.Errorf("%w: %s cannot start a terminal session in a sandbox", harnessconfig.ErrHarnessNotSupported, harness)
	}
	// The caller's permission flags go on to the harness; nothing else the caller gives is taken.
	permission, other, err := starter.TerminalPermission(callerArgs)
	if err != nil {
		return Attach{}, err
	}
	if len(other) > 0 {
		return Attach{}, RefuseArgs(harness, other)
	}
	args, err := starter.TerminalArgs(c.Capabilities(), session)
	if err != nil {
		return Attach{}, fmt.Errorf("profile %s: %w", m.Name, err)
	}
	args = append(args, permission...)
	name, err := sandboxName(m.Name)
	if err != nil {
		return Attach{}, err
	}
	c.Sandbox = name
	return Attach{Profile: m.Name, Sandbox: name, Session: session, Compiled: c, ClaudeArgs: args, Prepare: starter.TerminalPrepare(),
		BaseURL: fmt.Sprintf("http://%s:%d", profile.SandboxHost, entrancePort)}, nil
}

// namePrefix begins the name of every sandbox an attach makes.
const namePrefix = "ax-"

// Made reports whether sandbox is one an attach made: its session can be carried on only by that attach, which
// holds its pass, so a frontend must not open a plain shell or a resume in it.
func Made(sandbox string) bool {
	return strings.HasPrefix(sandbox, namePrefix) && len(sandbox) > len(namePrefix)
}

// sandboxName is "ax-" with up to six letters of the profile and eight random hex digits: apart from the profile
// engine's "aimux-<profile>" sandboxes, and within OpenShell's 19 characters. Start still checks it is unused.
func sandboxName(profileName string) (string, error) {
	short := strings.Trim(profileName[:min(len(profileName), 6)], "-")
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	name := namePrefix + short + "-" + hex.EncodeToString(b)
	if !profile.ValidSandboxName(name) {
		return "", fmt.Errorf("no valid sandbox name for profile %q", profileName)
	}
	return name, nil
}

// Leases is the model proxy's lease control (modelproxy.LeaseClient).
type Leases interface {
	Put(ctx context.Context, l modelproxy.Lease, token string) error
	PutAgain(ctx context.Context, l modelproxy.Lease, token string) error
	Renew(ctx context.Context, token string) error
	Delete(ctx context.Context, token string) error
}

// Deps is what an attach uses.
type Deps struct {
	Run    sandboxlaunch.Runner // runs openshell
	Leases Leases
	// RenewEvery: 0 is RenewEvery.
	RenewEvery time.Duration
	// OnRenewError hears a renewal that failed; the attach keeps trying. Nil: ignored.
	OnRenewError func(error)
	// PolicyDir is where the sandbox's policy file is written for its create (sandboxlaunch's policy folder); Close
	// removes it.
	PolicyDir string
	// PollEvery is how often a new sandbox is checked for Ready; 0: 2 s.
	PollEvery time.Duration
}

// Held is a started attach: its sandbox exists and its pass is live and renewed until Close.
type Held struct {
	Attach
	d      Deps
	token  string
	stop   chan struct{}
	done   chan struct{}
	closed sync.Once
}

// nameTries is how many fresh names Start tries when OpenShell says one is taken.
const nameTries = 3

// readyPolls bounds the wait for a new sandbox to be Ready: 150 polls, five minutes at 2 s.
const readyPolls = 150

// undoLimit bounds undoing a start that failed or was cancelled.
const undoLimit = 30 * time.Second

// Start makes the attach's sandbox, puts its pass, hands the pass to the sandbox and starts renewing it. The sandbox
// is always one this attach created: OpenShell refuses a create over a name in use, and Start then picks another,
// so no one else's sandbox is updated or deleted. Any step that fails undoes the ones before it, within undoLimit:
// nothing is left behind, and nothing reaches the model.
func Start(ctx context.Context, a Attach, d Deps) (*Held, error) {
	if d.RenewEvery == 0 {
		d.RenewEvery = RenewEvery
	}
	if d.PollEvery == 0 {
		d.PollEvery = 2 * time.Second
	}
	a, err := create(ctx, a, d)
	if err != nil {
		return nil, err
	}
	undo := func(err error) error {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoLimit)
		defer cancel()
		return errors.Join(err, removeSandbox(uctx, d, a.Sandbox))
	}
	if err := waitReady(ctx, d, a.Sandbox); err != nil {
		return nil, undo(err)
	}
	token, err := modelproxy.NewLeaseToken()
	if err != nil {
		return nil, undo(err)
	}
	if err := d.Leases.Put(ctx, a.lease(), token); err != nil {
		// The put may have landed before the error (a timeout after the write): end it either way.
		return nil, undo(errors.Join(err, d.Leases.Delete(context.WithoutCancel(ctx), token)))
	}
	if err := deliver(ctx, d.Run, a.Sandbox, token); err != nil {
		return nil, undo(errors.Join(err, d.Leases.Delete(context.WithoutCancel(ctx), token)))
	}
	h := &Held{Attach: a, d: d, token: token, stop: make(chan struct{}), done: make(chan struct{})}
	// Renewing outlives this call (it runs until Close) but keeps the caller's values.
	go h.renew(context.WithoutCancel(ctx))
	return h, nil
}

// create makes a new sandbox from the attach's compiled policy, under a fresh name when the planned one is taken.
// Only a sandbox it created is ever returned.
func create(ctx context.Context, a Attach, d Deps) (Attach, error) {
	if err := os.MkdirAll(d.PolicyDir, 0o700); err != nil {
		return a, err
	}
	for try := 0; try < nameTries; try++ {
		if try > 0 {
			name, err := sandboxName(a.Profile)
			if err != nil {
				return a, err
			}
			a.Sandbox, a.Compiled.Sandbox = name, name
		}
		policy := filepath.Join(d.PolicyDir, a.Sandbox+".policy.yaml")
		if err := os.WriteFile(policy, a.Compiled.PolicyYAML, 0o600); err != nil {
			return a, err
		}
		args := []string{"openshell", "-g", "local", "sandbox", "create", "--name", a.Sandbox, "--from", a.Compiled.Image, "--policy", policy}
		for _, p := range a.Compiled.Providers {
			args = append(args, "--provider", p)
		}
		args = append(args, "--no-auto-providers", "--no-tty", "--detach", "--", "sleep", "infinity")
		err := runToEnd(ctx, d.Run, nil, args...)
		if err == nil {
			return a, nil
		}
		_ = os.Remove(policy)
		if !strings.Contains(err.Error(), "already exists") {
			return a, fmt.Errorf("create sandbox %s: %w", a.Sandbox, err)
		}
	}
	return a, fmt.Errorf("no unused sandbox name after %d tries", nameTries)
}

// waitReady waits until OpenShell lists the sandbox Ready.
func waitReady(ctx context.Context, d Deps, name string) error {
	last := ""
	for i := 0; i < readyPolls; i++ {
		out, err := d.Run(ctx, nil, "openshell", "-g", "local", "sandbox", "list")
		if err != nil {
			return fmt.Errorf("list sandboxes: %w", err)
		}
		b, readErr := io.ReadAll(out)
		if err := errors.Join(readErr, out.Close()); err != nil {
			return fmt.Errorf("list sandboxes: %w", err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) >= 2 && f[0] == name {
				last = f[len(f)-1]
			}
		}
		if last == "Ready" {
			return nil
		}
		if last == "Error" || last == "Failed" {
			return fmt.Errorf("sandbox %s is in phase %s; see openshell sandbox get %s", name, last, name)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.PollEvery):
		}
	}
	return fmt.Errorf("sandbox %s not Ready (last phase %q)", name, last)
}

// runToEnd runs an openshell command, reading its output, and returns its error.
func runToEnd(ctx context.Context, run sandboxlaunch.Runner, stdin io.Reader, args ...string) error {
	out, err := run(ctx, stdin, args...)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, out)
	return out.Close()
}

func (a Attach) lease() modelproxy.Lease {
	return modelproxy.Lease{Session: a.Session, Sandbox: a.Sandbox, Profile: a.Profile}
}

// renew keeps the pass live: a pass the proxy no longer knows (it restarted) is put back; one replaced by a
// newer holder of the session is left alone, and renewing stops.
func (h *Held) renew(base context.Context) {
	defer close(h.done)
	t := time.NewTicker(h.d.RenewEvery)
	defer t.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(base, h.d.RenewEvery)
		err := h.d.Leases.Renew(ctx, h.token)
		if errors.Is(err, modelproxy.ErrUnknownLease) {
			err = h.d.Leases.PutAgain(ctx, h.lease(), h.token)
		}
		cancel()
		if errors.Is(err, modelproxy.ErrLeaseReplaced) {
			h.report(err)
			return
		}
		if err != nil {
			h.report(err)
		}
	}
}

func (h *Held) report(err error) {
	if h.d.OnRenewError != nil {
		h.d.OnRenewError(err)
	}
}

// Argv is the openshell command that attaches a terminal to the session: Claude Code itself, held to the profile,
// under the session id, in a terminal of its own inside the sandbox.
func (h *Held) Argv() []string {
	return []string{"openshell", "-g", "local", "sandbox", "exec", "--name", h.Sandbox, "--tty", "--",
		"sh", "-c", launchScript(h.BaseURL, h.Prepare, h.ClaudeArgs)}
}

// Close ends the attach: renewing stops, the pass is ended, and the sandbox is deleted. It is safe to call twice.
func (h *Held) Close(ctx context.Context) error {
	var err error
	h.closed.Do(func() {
		close(h.stop)
		<-h.done
		err = errors.Join(h.d.Leases.Delete(ctx, h.token), removeSandbox(ctx, h.d, h.Sandbox))
	})
	return err
}

// leaseFile is where the pass waits inside the sandbox until the launch command takes it.
const leaseFile = "$HOME/.aimux/lease"

// deliver writes the pass into the sandbox over stdin, readable by the sandbox's user only.
func deliver(ctx context.Context, run sandboxlaunch.Runner, sandbox, token string) error {
	if err := runToEnd(ctx, run, strings.NewReader(token+"\n"), "openshell", "-g", "local", "sandbox", "exec", "--name", sandbox, "--no-tty", "--",
		"sh", "-c", `umask 077 && mkdir -p "$HOME/.aimux" && cat > "`+leaseFile+`"`); err != nil {
		return fmt.Errorf("hand the pass to sandbox %s: %w", sandbox, err)
	}
	return nil
}

// removeSandbox deletes a sandbox this attach made, and the policy files kept for it.
func removeSandbox(ctx context.Context, d Deps, sandbox string) error {
	err := deleteSandbox(ctx, d.Run, sandbox)
	if d.PolicyDir != "" {
		for _, ext := range []string{".policy.yaml", ".providers", ".digest"} {
			if rmErr := os.Remove(filepath.Join(d.PolicyDir, sandbox+ext)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				err = errors.Join(err, rmErr)
			}
		}
	}
	return err
}

func deleteSandbox(ctx context.Context, run sandboxlaunch.Runner, sandbox string) error {
	if err := runToEnd(ctx, run, nil, "openshell", "-g", "local", "sandbox", "delete", sandbox); err != nil {
		return fmt.Errorf("delete sandbox %s: %w", sandbox, err)
	}
	return nil
}

// launchScript takes the pass from its file, deletes the file, and starts Claude Code with the entrance and the
// pass in its own environment only. With no pass it says how to get one and does not start Claude Code.
func launchScript(baseURL, prepare string, claudeArgs []string) string {
	quoted := make([]string, len(claudeArgs))
	for i, a := range claudeArgs {
		quoted[i] = shellQuote(a)
	}
	return `f="` + leaseFile + `"; l=$(cat "$f" 2>/dev/null); rm -f "$f"; ` +
		`if [ -z "$l" ]; then echo "aimux: this session has no pass; start a new session from aimux" >&2; exit 1; fi; ` +
		prepare + `; ` +
		`ANTHROPIC_BASE_URL=` + shellQuote(baseURL) + ` ANTHROPIC_CUSTOM_HEADERS="X-Aimux-Lease: $l" exec claude ` + strings.Join(quoted, " ")
}

// shellQuote is s as one word for sh: an empty one stays an argument.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// longFlag is the shape of a long option's name, the only part of a refused argument a refusal shows.
var longFlag = regexp.MustCompile(`^--[a-z][a-z0-9-]*$`)

// RefuseArgs is the refusal of arguments a sandbox session does not take, beside the harness's permission flags.
// It names the flags only, never a value or a prompt: an inline settings document may hold secrets.
func RefuseArgs(harness string, other []string) error {
	var flags []string
	unnamed := 0
	for i, a := range other {
		if a == "--" { // what follows is the harness's own (a prompt, perhaps): counted, never shown
			unnamed += len(other) - i
			break
		}
		if name, _, _ := strings.Cut(a, "="); longFlag.MatchString(name) {
			flags = append(flags, name)
		} else {
			unnamed++ // a value, a prompt, or a short option that may carry one (-r<id>)
		}
	}
	what := strings.Join(flags, " ")
	if unnamed > 0 {
		if what != "" {
			what += " and "
		}
		what += fmt.Sprintf("%d other argument(s)", unnamed)
	}
	return fmt.Errorf("a sandbox session takes only permission flags for %s beside --profile, not %s", harness, what)
}
