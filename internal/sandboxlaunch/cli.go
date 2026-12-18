package sandboxlaunch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/mcpproxy"
	"github.com/zanetworker/aimux/internal/profile"
)

// Runner runs argv with stdin. The ReadCloser streams stdout; Close waits for
// the command and returns its exit error with the tail of stderr.
type Runner func(ctx context.Context, stdin io.Reader, argv ...string) (io.ReadCloser, error)

const maxStderr = 4 << 10

// closeGrace is how long Close lets a command whose output was not read to
// the end finish on its own before it is killed.
var closeGrace = 3 * time.Second

// closeDrain bounds the waits after a kill: for the output to end and, as
// cmd.WaitDelay, for Wait's pipe copies. Close returns within
// closeGrace + 2*closeDrain.
var closeDrain = time.Second

// WorkWrapper runs inside the sandbox. Stdin line 1 is the MCP config JSON; line 2 is the model route
// ("<entrance address> <lease>", or empty): the command alone gets ANTHROPIC_BASE_URL and the lease as its own
// header through ANTHROPIC_CUSTOM_HEADERS, so neither is ever an argument or in the address OpenShell logs;
// what follows is the prompt. Line 1
// (it holds the bearer token), the rest is the prompt. The config goes to a
// 0600 temp file that replaces the placeholder argument, so the token is on no
// command line, and the file is removed when claude exits.
const WorkWrapper = `umask 077
f=$(mktemp) || exit 1
p=
trap 'rm -f "$f"' EXIT
trap 'kill $p 2>/dev/null; rm -f "$f"; exit 129' HUP
trap 'kill $p 2>/dev/null; rm -f "$f"; exit 130' INT
trap 'kill $p 2>/dev/null; rm -f "$f"; exit 143' TERM
IFS= read -r c || exit 1
IFS= read -r m || exit 1
printf '%s' "$c" > "$f"
for a; do shift; [ "$a" = ` + harnessconfig.MCPConfigPlaceholder + ` ] && a=$f; set -- "$@" "$a"; done
exec 3<&0
if [ -n "$m" ]; then ANTHROPIC_BASE_URL=${m%% *} ANTHROPIC_CUSTOM_HEADERS="X-Aimux-Lease: ${m#* }" "$@" <&3 3<&- & else "$@" <&3 3<&- & fi
p=$!
wait $p
exit $?`

var (
	// entranceAddr is the one model address a turn may pass: the entrance on the host, a plain address.
	entranceAddr = regexp.MustCompile(`^http://[a-z0-9.-]+:[0-9]{1,5}$`)
	leaseValue   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	envNameRE    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	envValueRE   = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)
)

// envArgs is the `env NAME=VALUE...` prefix (sorted by name) that sets env
// for the command alone: the wrapper shell never has it, so a value such as
// IFS cannot change how the wrapper runs. Names and values must match
// envNameRE and envValueRE. No env is no prefix.
func envArgs(env map[string]string) ([]string, error) {
	if len(env) == 0 {
		return nil, nil
	}
	pre := []string{"env"}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if !envNameRE.MatchString(k) {
			return nil, fmt.Errorf("invalid environment variable name %q", k)
		}
		if !envValueRE.MatchString(env[k]) {
			return nil, fmt.Errorf("invalid value for environment variable %s: only letters, digits, '.', '_' and '-' are allowed", k)
		}
		pre = append(pre, k+"="+env[k])
	}
	return pre, nil
}

// ExecRunner runs commands on the host with os/exec; children inherit this
// process's environment.
func ExecRunner() Runner { return execRunner(nil) }

// minimalEnvKeys is what a host openshell child of the tool gateway worker
// gets from the worker's environment: where to find binaries and config,
// and which gateway to use. Never a credential (OPENSHELL_OIDC_CLIENT_SECRET
// stays out).
var minimalEnvKeys = []string{"PATH", "HOME", "LANG", "TMPDIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
	"OPENSHELL_GATEWAY", "OPENSHELL_GATEWAY_INSECURE", "OPENSHELL_LOCAL_TLS_DIR"}

// MinimalEnvRunner is ExecRunner whose children get only minimalEnvKeys
// from environ (os.Environ()), so the tool gateway worker's runner sandbox
// calls never carry the shell's other variables, cloud credentials
// included.
func MinimalEnvRunner(environ []string) Runner {
	env := []string{}
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if slices.Contains(minimalEnvKeys, k) {
			env = append(env, kv)
		}
	}
	return execRunner(env)
}

// execRunner runs commands with env as their environment (nil: inherit).
func execRunner(env []string) Runner {
	return func(ctx context.Context, stdin io.Reader, argv ...string) (io.ReadCloser, error) {
		if len(argv) == 0 {
			return nil, errors.New("empty command")
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // G204: argv[0] is the fixed openshell binary from cliBackend; sandbox names are validated and no shell is involved
		cmd.Env = env
		cmd.Stdin = stdin
		setProcessGroup(cmd)
		cmd.Cancel = func() error { return killProcessGroup(cmd) }
		cmd.WaitDelay = closeDrain
		p := &proc{cmd: cmd, name: strings.Join(argv[:min(len(argv), 4)], " ")}
		cmd.Stderr = &p.stderr
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		p.out = out
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("%s: %w", p.name, err)
		}
		return p, nil
	}
}

type proc struct {
	cmd    *exec.Cmd
	name   string
	out    io.ReadCloser
	stderr tailBuffer
	once   sync.Once
	err    error
	mu     sync.Mutex
	eof    bool
}

func (p *proc) Read(b []byte) (int, error) {
	n, err := p.out.Read(b)
	if err == io.EOF {
		p.mu.Lock()
		p.eof = true
		p.mu.Unlock()
	}
	return n, err
}

// Close waits for the command. If its output was not read to the end, the
// rest is discarded for up to closeGrace, then the command's whole process
// group is killed.
func (p *proc) Close() error {
	p.once.Do(func() {
		p.mu.Lock()
		early := !p.eof
		p.mu.Unlock()
		killed := false
		if early {
			drained := make(chan struct{})
			go func() { _, _ = io.Copy(io.Discard, p.out); close(drained) }()
			select {
			case <-drained:
			case <-time.After(closeGrace):
				_ = killProcessGroup(p.cmd)
				_ = p.out.Close() // unblocks the drain even if a writer survived
				killed = true
				select {
				case <-drained:
				case <-time.After(closeDrain):
				}
			}
		}
		err := p.cmd.Wait()
		if err != nil && !killed { // a kill is the caller's choice, not a failure
			code := -1
			var x *exec.ExitError
			if errors.As(err, &x) {
				code = x.ExitCode() // -1 when a signal ended it
			}
			p.err = &CommandError{Name: p.name, Err: err, Code: code, Stderr: strings.TrimSpace(p.stderr.String())}
		}
	})
	return p.err
}

// CommandError is a command that failed, as a Runner's Close reports it.
type CommandError struct {
	Name   string // the first words of the command line
	Err    error  // what Wait returned
	Code   int    // the exit status; -1 when the command did not exit on its own
	Stderr string // the tail of stderr, trimmed
}

func (e *CommandError) Error() string { return fmt.Sprintf("%s: %v: %s", e.Name, e.Err, e.Stderr) }

func (e *CommandError) Unwrap() error { return e.Err }

// tailBuffer keeps the last maxStderr bytes written to it.
type tailBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tailBuffer) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b.Write(b)
	if extra := t.b.Len() - maxStderr; extra > 0 {
		t.b.Next(extra)
	}
	return len(b), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
}

type cliBackend struct {
	run        Runner
	dir        string
	gateway    string
	pollEvery  time.Duration
	readyPolls int
	// uploadChunk is the most stdin one Upload exec gets.
	uploadChunk int
}

var (
	// terminalPhases end the Ready wait: the sandbox will not become Ready.
	terminalPhases = map[string]bool{"Error": true, "Failed": true, "Stopped": true, "Completed": true}
	// deadPhases are terminal phases nobody chose (Stopped is someone's
	// choice): Ensure replaces such a sandbox once, since it holds nothing
	// to keep and would otherwise fail every turn until deleted by hand.
	deadPhases = map[string]bool{"Error": true, "Failed": true, "Completed": true}
)

// NewCLIBackend drives the openshell CLI. policyDir holds each sandbox's
// compiled policy file and the digest it was last created or updated with.
func NewCLIBackend(run Runner, policyDir string) Backend {
	return &cliBackend{run: run, dir: policyDir, gateway: "local", pollEvery: 2 * time.Second, readyPolls: 150}
}

func (b *cliBackend) openshell(args ...string) []string {
	return append([]string{"openshell", "-g", b.gateway}, args...)
}

// output runs an openshell command to completion and returns its stdout.
func (b *cliBackend) output(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	rc, err := b.run(ctx, stdin, b.openshell(args...)...)
	if err != nil {
		return "", err
	}
	out, rerr := io.ReadAll(rc)
	if cerr := rc.Close(); cerr != nil {
		return string(out), cerr
	}
	return string(out), rerr
}

// phase returns the sandbox's phase from `sandbox list`.
func (b *cliBackend) phase(ctx context.Context, name string) (string, bool, error) {
	out, err := b.output(ctx, nil, "sandbox", "list")
	if err != nil {
		return "", false, fmt.Errorf("list sandboxes: %w", err)
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == name {
			return f[len(f)-1], true, nil
		}
	}
	return "", false, nil
}

func (b *cliBackend) Ensure(ctx context.Context, c profile.Compiled) error {
	if !profile.ValidSandboxName(c.Sandbox) {
		return fmt.Errorf("invalid sandbox name %q", c.Sandbox)
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return err
	}
	policy := filepath.Join(b.dir, c.Sandbox+".policy.yaml")
	digestFile := filepath.Join(b.dir, c.Sandbox+".digest")
	if err := writeFile0600(policy, c.PolicyYAML); err != nil {
		return err
	}
	phase, exists, err := b.phase(ctx, c.Sandbox)
	if err != nil {
		return err
	}
	providersFile := filepath.Join(b.dir, c.Sandbox+".providers")
	idFile := filepath.Join(b.dir, c.Sandbox+".id")
	createdID := "" // the id `sandbox create` returned, when this call created it
	if exists {
		// Before anything else, even deleting a dead one: only aimux's own sandbox is touched.
		if err := b.checkOwned(ctx, c.Sandbox, idFile, digestFile, providersFile); err != nil {
			return err
		}
	}
	if exists && deadPhases[phase] {
		if err := b.replaceDead(ctx, c.Sandbox, phase, digestFile, providersFile, idFile); err != nil {
			return err
		}
		exists = false
	}
	if !exists {
		// The sandbox is gone: records of an earlier one must not vouch for whatever holds the name next
		// (a digest for its policy, the digest or providers file for its ownership).
		for _, f := range []string{digestFile, providersFile} {
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		args := []string{"sandbox", "create", "--name", c.Sandbox, "--from", c.Image, "--policy", policy}
		for _, p := range c.Providers {
			args = append(args, "--provider", p)
		}
		args = append(args, "--no-auto-providers", "--no-tty", "--detach", "-o", "json", "--", "sleep", "infinity")
		out, err := b.output(ctx, nil, args...)
		if err != nil {
			return fmt.Errorf("create sandbox %s: %w", c.Sandbox, err)
		}
		if createdID, err = idOf(out); err != nil {
			return fmt.Errorf("create sandbox %s: %w", c.Sandbox, err)
		}
		// Recorded before anything else can fail, so a retry still holds the sandbox to this id.
		if err := writeFile0600(idFile, []byte(createdID)); err != nil {
			return err
		}
		if err := writeProviders(providersFile, c.Providers); err != nil {
			return err
		}
	}
	if err := b.waitReady(ctx, c.Sandbox); err != nil {
		return err
	}
	if createdID != "" {
		if err := b.checkCreated(ctx, c.Sandbox, createdID); err != nil {
			return err
		}
	} else if err := b.CheckOwned(ctx, c.Sandbox); err != nil { // it may have been swapped while it got Ready
		return err
	}
	if exists {
		if recorded, err := os.ReadFile(digestFile); err == nil && string(recorded) == c.PolicyDigest { //nolint:gosec // G304: digestFile is under the backend's policyDir, named from a validated sandbox name
			return nil
		}
		set := func() error {
			_, err := b.output(ctx, nil, "policy", "set", "--policy", policy, "--yes", "--wait", c.Sandbox)
			if isConflict(err) { // another writer won the race; one retry on the new version
				_, err = b.output(ctx, nil, "policy", "set", "--policy", policy, "--yes", "--wait", c.Sandbox)
			}
			if err != nil {
				return fmt.Errorf("update policy of %s: %w", c.Sandbox, err)
			}
			return nil
		}
		// Dropped providers go before added ones: OpenShell will not attach two that carry the same credential
		// key. It also will not detach a provider the policy binds, nor bind one that is not attached, so a policy
		// that binds a provider (the sandbox entrance's) is set after the swap, and any other before it.
		swap := func() error {
			if err := b.syncProviders(ctx, c.Sandbox, providersFile, c.Providers, detachOnly); err != nil {
				return err
			}
			return b.syncProviders(ctx, c.Sandbox, providersFile, c.Providers, attachOnly)
		}
		steps := []func() error{set, swap}
		if slices.Contains(c.Providers, profile.EntranceProvider) {
			steps = []func() error{swap, set}
		}
		for _, step := range steps {
			if err := step(); err != nil {
				return err
			}
		}
	}
	return writeFile0600(digestFile, []byte(c.PolicyDigest))
}

// syncStep is which half of a provider sync to run.
type syncStep int

const (
	attachOnly syncStep = iota // attach what want adds
	detachOnly                 // detach what want drops
)

// syncProviders attaches the providers want adds to the ones recorded in
// file (attachOnly) or detaches the ones it drops (detachOnly), recording
// the list after each change. With no recorded list the sandbox is taken to
// have want (what Ensure created it with before lists were recorded).
func (b *cliBackend) syncProviders(ctx context.Context, sandbox, file string, want []string, step syncStep) error {
	data, err := os.ReadFile(file) //nolint:gosec // G304: file is under the backend's policyDir, named from a validated sandbox name
	if errors.Is(err, os.ErrNotExist) {
		return writeProviders(file, want)
	}
	if err != nil {
		return err
	}
	have := strings.Fields(string(data))
	if step == detachOnly {
		return b.detachDropped(ctx, sandbox, file, have, want)
	}
	for _, p := range want {
		if slices.Contains(have, p) {
			continue
		}
		attach := []string{"sandbox", "provider", "attach", "--wait", sandbox, p}
		if p == profile.EntranceProvider {
			// Its credential is withheld until a policy binds it, which a waited attach reports as a failure;
			// the policy that binds it is set, and waited for, right after.
			attach = []string{"sandbox", "provider", "attach", sandbox, p}
		}
		if _, err := b.output(ctx, nil, attach...); err != nil {
			return fmt.Errorf("attach provider %s to %s: %w", p, sandbox, err)
		}
		have = append(have, p)
		if err := writeProviders(file, have); err != nil {
			return err
		}
	}
	return nil
}

// detachDropped detaches the providers in have that want lacks, recording the list after each.
func (b *cliBackend) detachDropped(ctx context.Context, sandbox, file string, have, want []string) error {
	for _, p := range slices.Clone(have) {
		if slices.Contains(want, p) {
			continue
		}
		if _, err := b.output(ctx, nil, "sandbox", "provider", "detach", "--wait", sandbox, p); err != nil {
			return fmt.Errorf("detach provider %s from %s: %w", p, sandbox, err)
		}
		have = slices.DeleteFunc(have, func(h string) bool { return h == p })
		if err := writeProviders(file, have); err != nil {
			return err
		}
	}
	return nil
}

// writeProviders records a sandbox's providers, sorted, one per line.
func writeProviders(file string, providers []string) error {
	var sb strings.Builder
	for _, p := range slices.Sorted(slices.Values(providers)) {
		sb.WriteString(p + "\n")
	}
	return writeFile0600(file, []byte(sb.String()))
}

// isConflict reports the gateway's optimistic-concurrency refusal as the CLI
// prints it.
// ErrSandboxReplaced is a sandbox under a profile's name that aimux did not
// create (its id is not the one recorded when aimux created it): its policy
// and image were never checked, so no turn or transcript goes in.
var ErrSandboxReplaced = errors.New("was recreated outside aimux")

// replacedError is the refusal of a sandbox aimux did not create.
func (b *cliBackend) replacedError(name string) error {
	return errcode.Wrap(errcode.SandboxReplaced, fmt.Errorf("sandbox %s %w; delete it with `openshell -g %s sandbox delete %s` and aimux creates it again", name, ErrSandboxReplaced, b.gateway, name))
}

// checkOwned holds an existing sandbox to the id recorded when aimux
// created it. Without an id record, a sandbox aimux has other records of
// (its digest or providers file, from before ids were recorded) is adopted
// once; one aimux has no record of is refused.
func (b *cliBackend) checkOwned(ctx context.Context, name, idFile, digestFile, providersFile string) error {
	live, err := b.sandboxID(ctx, name)
	if err != nil {
		return err
	}
	recorded, err := os.ReadFile(idFile) //nolint:gosec // G304: idFile is under the backend's policyDir, named from a validated sandbox name
	switch {
	case err == nil:
		if string(recorded) != live {
			return b.replacedError(name)
		}
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("read the recorded identity of sandbox %s: %w", name, err)
	case fileExists(digestFile) || fileExists(providersFile):
		return writeFile0600(idFile, []byte(live))
	}
	return b.replacedError(name)
}

// CheckOwned holds the live sandbox to the id recorded for it. Ensure
// always leaves a record, so none is a refusal too.
func (b *cliBackend) CheckOwned(ctx context.Context, sandbox string) error {
	if !profile.ValidSandboxName(sandbox) {
		return fmt.Errorf("invalid sandbox name %q", sandbox)
	}
	live, err := b.sandboxID(ctx, sandbox)
	if err != nil {
		return err
	}
	recorded, err := os.ReadFile(filepath.Join(b.dir, sandbox+".id")) //nolint:gosec // G304: under the backend's policyDir, named from a validated sandbox name
	switch {
	case errors.Is(err, os.ErrNotExist):
		return b.replacedError(sandbox)
	case err != nil:
		return fmt.Errorf("read the recorded identity of sandbox %s: %w", sandbox, err)
	case string(recorded) != live:
		return b.replacedError(sandbox)
	}
	return nil
}

// checkCreated holds a sandbox this Ensure created to the id `sandbox
// create` returned (recorded then).
func (b *cliBackend) checkCreated(ctx context.Context, name, createdID string) error {
	live, err := b.sandboxID(ctx, name)
	if err != nil {
		return err
	}
	if live != createdID {
		return b.replacedError(name)
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// sandboxID is the id the gateway gives the sandbox, from `sandbox get`.
func (b *cliBackend) sandboxID(ctx context.Context, name string) (string, error) {
	out, err := b.output(ctx, nil, "sandbox", "get", "-o", "json", name)
	if err != nil {
		return "", fmt.Errorf("read the identity of sandbox %s: %w", name, err)
	}
	id, err := idOf(out)
	if err != nil {
		return "", fmt.Errorf("read the identity of sandbox %s: %w", name, err)
	}
	return id, nil
}

// idOf is the id in a gateway's JSON answer about one sandbox.
func idOf(out string) (string, error) {
	var got struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.ID == "" {
		return "", errors.New("no sandbox id in the gateway's answer")
	}
	return got.ID, nil
}

func isConflict(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "Conflict:") || strings.Contains(err.Error(), "concurrent modification"))
}

// replaceDead deletes a sandbox in a dead phase and its recorded digest and
// providers, and waits until the gateway no longer lists it.
func (b *cliBackend) replaceDead(ctx context.Context, name, phase, digestFile, providersFile, idFile string) error {
	if _, err := b.output(ctx, nil, "sandbox", "delete", name); err != nil {
		return fmt.Errorf("delete sandbox %s (phase %s): %w", name, phase, err)
	}
	for _, f := range []string{digestFile, providersFile, idFile} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	last := phase
	for i := 0; i < b.readyPolls; i++ {
		p, ok, err := b.phase(ctx, name)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		last = p
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(b.pollEvery):
		}
	}
	return fmt.Errorf("sandbox %s still %s after delete (it was in phase %s); see `openshell -g %s sandbox get %s`", name, last, phase, b.gateway, name)
}

func (b *cliBackend) waitReady(ctx context.Context, name string) error {
	last := ""
	for i := 0; i < b.readyPolls; i++ {
		p, ok, err := b.phase(ctx, name)
		if err != nil {
			return err
		}
		last = p
		if ok && p == "Ready" {
			return nil
		}
		if ok && terminalPhases[p] {
			return fmt.Errorf("sandbox %s is in phase %s; see `openshell -g %s sandbox get %s`", name, p, b.gateway, name)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(b.pollEvery):
		}
	}
	return fmt.Errorf("sandbox %s not Ready (last phase %q)", name, last)
}

// writeFile0600 replaces path atomically with a 0600 file.
func writeFile0600(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close() // the earlier error is the one to report
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close() // the earlier error is the one to report
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Exec passes mcpConfig on stdin line 1 to WorkWrapper, which writes it to a
// 0600 file in the sandbox, swaps it in for the placeholder and removes it
// when the command exits. The rest of stdin is the prompt (plain text, or for
// a turn with an image one stream-json user message line), which the
// wrapper hands to the command as its stdin unchanged. env goes to the command alone, through
// an `env` prefix (envArgs).
func (b *cliBackend) Exec(ctx context.Context, c profile.Compiled, mcpConfig string, route ModelRoute, prompt string, env map[string]string, args []string) (io.ReadCloser, error) {
	line, err := route.line()
	if err != nil {
		return nil, err
	}
	if !profile.ValidSandboxName(c.Sandbox) {
		return nil, fmt.Errorf("invalid sandbox name %q", c.Sandbox)
	}
	if strings.ContainsAny(mcpConfig, "\r\n") {
		return nil, errors.New("MCP config must be one line")
	}
	if !slices.Contains(args, harnessconfig.MCPConfigPlaceholder) {
		return nil, fmt.Errorf("args have no %s placeholder for the MCP config", harnessconfig.MCPConfigPlaceholder)
	}
	pre, err := envArgs(env)
	if err != nil {
		return nil, err
	}
	argv := b.openshell("sandbox", "exec", "--no-login-shell", "--no-tty", c.Sandbox, "--", "sh", "-c", WorkWrapper, "sh")
	argv = append(append(argv, pre...), args...)
	return b.run(ctx, strings.NewReader(mcpConfig+"\n"+line+"\n"+prompt), argv...)
}

const (
	// runToolTimeout bounds a tool command whose context has no deadline.
	runToolTimeout = 30 * time.Second
	// maxToolOutput is how much of a tool's stdout RunTool keeps; the
	// caller cuts it shorter.
	maxToolOutput = 1 << 20
)

// toolEnv is set for every tool command: the runner's filesystem is
// read-only except /tmp, and gh writes its config and cache. It holds no
// secrets: credentials reach the sandbox only through its providers.
var toolEnv = []string{"GH_CONFIG_DIR=/tmp/gh", "XDG_CACHE_HOME=/tmp/cache"}

// RunTool runs argv (an absolute binary and its arguments, never a shell)
// in sandbox with `sandbox exec --no-login-shell --timeout`, the timeout
// taken from ctx's deadline (runToolTimeout without one). A command that
// exits returns its stdout (at most maxToolOutput), the tail of its stderr
// and its exit status with a nil error; err is for a command that could
// not run or did not exit on its own.
func (b *cliBackend) RunTool(ctx context.Context, sandbox string, argv []string) (stdout, stderr []byte, exit int, err error) {
	if !profile.ValidSandboxName(sandbox) {
		return nil, nil, 0, fmt.Errorf("invalid sandbox name %q", sandbox)
	}
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return nil, nil, 0, errors.New("a tool command starts with an absolute binary path")
	}
	timeout := runToolTimeout
	if d, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(d), time.Second)
	}
	secs := int64((timeout + time.Second - 1) / time.Second)
	args := []string{"sandbox", "exec", "--no-login-shell", "--no-tty", "--timeout", strconv.FormatInt(secs, 10)}
	for _, e := range toolEnv {
		args = append(args, "--env", e)
	}
	args = append(append(args, sandbox, "--"), argv...)
	rc, err := b.run(ctx, nil, b.openshell(args...)...)
	if err != nil {
		return nil, nil, 0, err
	}
	out, rerr := io.ReadAll(io.LimitReader(rc, maxToolOutput))
	if rerr == nil {
		// Drain the rest so the command exits on its own and keeps its exit
		// status; --timeout bounds one that never stops writing.
		_, rerr = io.Copy(io.Discard, rc)
	}
	cerr := rc.Close()
	if ctx.Err() != nil {
		return nil, nil, 0, ctx.Err()
	}
	if cerr == nil && rerr == nil {
		return out, nil, 0, nil
	}
	// openshell exits 1 for a sandbox that is gone or not Ready, as a tool
	// may: a failure on a runner that is not Ready is the runner's.
	if phase, ok, perr := b.phase(ctx, sandbox); perr == nil && (!ok || phase != "Ready") {
		return nil, nil, 0, fmt.Errorf("%s (phase %q): %w", sandbox, phase, mcpproxy.ErrRunnerNotReady)
	}
	var ce *CommandError
	if errors.As(cerr, &ce) && ce.Code >= 0 {
		return out, []byte(ce.Stderr), ce.Code, nil
	}
	if cerr != nil {
		return nil, nil, 0, cerr
	}
	return nil, nil, 0, rerr
}

// Download reads remotePath with `cat` in the sandbox; localPath is written
// only when the whole read succeeded.
func (b *cliBackend) Download(ctx context.Context, sandbox, remotePath, localPath string) error {
	if !profile.ValidSandboxName(sandbox) {
		return fmt.Errorf("invalid sandbox name %q", sandbox)
	}
	if !filepath.IsAbs(remotePath) || strings.ContainsAny(remotePath, "\r\n") {
		return fmt.Errorf("remote path %q must be absolute", remotePath)
	}
	out, err := b.output(ctx, nil, "sandbox", "exec", "--no-login-shell", "--no-tty", sandbox, "--", "cat", "--", remotePath)
	if err != nil {
		return fmt.Errorf("download %s from %s: %w", remotePath, sandbox, err)
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o700); err != nil {
		return err
	}
	return writeFile0600(localPath, []byte(out))
}

// existsScript prints whether $1 is there. openshell exits 1 for a sandbox
// that is gone or not Ready, so the answer is what it prints, never the
// exit code.
const existsScript = `if [ -e "$1" ]; then echo present; else echo absent; fi`

// Exists asks the sandbox whether remotePath is there; a failed or garbled
// check is an error.
func (b *cliBackend) Exists(ctx context.Context, sandbox, remotePath string) (bool, error) {
	if err := checkRemote(sandbox, remotePath); err != nil {
		return false, err
	}
	out, err := b.output(ctx, nil, "sandbox", "exec", "--no-login-shell", "--no-tty", sandbox, "--", "sh", "-c", existsScript, "sh", remotePath)
	if err != nil {
		return false, fmt.Errorf("check %s in %s: %w", remotePath, sandbox, err)
	}
	switch strings.TrimSpace(out) {
	case "present":
		return true, nil
	case "absent":
		return false, nil
	}
	return false, fmt.Errorf("check %s in %s: unexpected answer %q", remotePath, sandbox, out)
}

// The upload scripts take the target as $1 and the temporary file beside it
// as $2; paths are arguments, never script text. openshell refuses more
// than 4 MiB of stdin per exec, so a file goes in pieces of uploadChunk.
const (
	uploadFirst = `umask 077 && mkdir -p -- "$(dirname -- "$1")" && cat > "$2"`
	// A later piece only extends a staging file that is there.
	uploadAppend = `[ -f "$2" ] && cat >> "$2"`
	// $3 is the file's size: a staging file that is missing or not whole is
	// never moved into place.
	uploadFinish = `[ -f "$2" ] && [ "$(($(wc -c < "$2")))" -eq "$3" ] && mv -n -- "$2" "$1"; s=$?; rm -f -- "$2"; exit $s`
	uploadAbort  = `rm -f -- "$2"`
)

// defaultUploadChunk stays under the 1 MiB request cap of older OpenShell
// gateways (OpenShell #3685), well inside the CLI's 4 MiB stdin limit.
const defaultUploadChunk = 768 << 10

// uploadCleanupTimeout bounds removing a failed upload's staging file.
const uploadCleanupTimeout = 10 * time.Second

// Upload copies localPath into the sandbox at remotePath through a
// temporary file beside it, in pieces, then moves it into place unless a
// file is there already. A failed or stopped upload removes the temporary
// file.
func (b *cliBackend) Upload(ctx context.Context, sandbox, localPath, remotePath string) (err error) {
	if err := checkRemote(sandbox, remotePath); err != nil {
		return err
	}
	f, err := os.Open(localPath) //nolint:gosec // G304: the caller's archive path
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := remotePath + ".restore." + hex.EncodeToString(nonce[:])
	run := func(ctx context.Context, script string, in []byte, extra ...string) error {
		var stdin io.Reader
		if in != nil {
			stdin = bytes.NewReader(in)
		}
		args := append([]string{"sandbox", "exec", "--no-login-shell", "--no-tty", sandbox, "--", "sh", "-c", script, "sh", remotePath, tmp}, extra...)
		_, err := b.output(ctx, stdin, args...)
		return err
	}
	staged := false
	defer func() {
		if err != nil && staged {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadCleanupTimeout)
			defer cancel()
			_ = run(cctx, uploadAbort, nil)
		}
	}()
	chunk := b.uploadChunk
	if chunk <= 0 {
		chunk = defaultUploadChunk
	}
	buf := make([]byte, chunk)
	size := 0
	for script := uploadFirst; ; script = uploadAppend {
		n, rerr := io.ReadFull(f, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return rerr
		}
		if n == 0 && script == uploadAppend {
			break // the file ended on a whole piece
		}
		staged = true
		if err := run(ctx, script, buf[:n]); err != nil {
			return fmt.Errorf("upload %s to %s: %w", remotePath, sandbox, err)
		}
		size += n
		if n < chunk {
			break
		}
	}
	if err := run(ctx, uploadFinish, nil, strconv.Itoa(size)); err != nil {
		return fmt.Errorf("upload %s to %s: %w", remotePath, sandbox, err)
	}
	return nil
}

func checkRemote(sandbox, remotePath string) error {
	if !profile.ValidSandboxName(sandbox) {
		return fmt.Errorf("invalid sandbox name %q", sandbox)
	}
	if !filepath.IsAbs(remotePath) || strings.ContainsAny(remotePath, "\r\n") {
		return fmt.Errorf("remote path %q must be absolute", remotePath)
	}
	return nil
}

// ModelRoute is how a turn reaches its model through the sandbox entrance: its plain address and the session's
// lease. The zero value is the provider's own route.
type ModelRoute struct {
	BaseURL, Lease string
}

// line is the route as the wrapper's stdin line 2, checked: both or neither, a plain host address and a lease.
func (r ModelRoute) line() (string, error) {
	switch {
	case r.BaseURL == "" && r.Lease == "":
		return "", nil
	case !entranceAddr.MatchString(r.BaseURL):
		return "", errors.New("the model route's address is not a sandbox entrance address")
	case !leaseValue.MatchString(r.Lease):
		return "", errors.New("the model route's lease is not a lease token")
	}
	return r.BaseURL + " " + r.Lease, nil
}
