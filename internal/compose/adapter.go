package compose

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zanetworker/aimux/internal/debuglog"
	pkgcompose "github.com/zanetworker/agent-compose/pkg/compose"
)

// Options configures the compose Engine adapter.
type Options struct {
	Binary   string // openshell binary path (default: "openshell")
	Gateway  string // gateway endpoint
	Insecure bool   // skip TLS verification
	Image    string // default sandbox image
	Executor pkgcompose.Executor // optional: inject for testing
}

// Engine wraps agent-compose's Engine with aimux-specific defaults.
type Engine struct {
	inner    *pkgcompose.Engine
	cfg      *pkgcompose.Config
	image    string
	executor pkgcompose.Executor
}

// New creates an Engine from aimux config.
func New(opts Options) (*Engine, error) {
	binary := opts.Binary
	if binary == "" {
		binary = "openshell"
	}

	cfg := pkgcompose.DefaultConfig()

	var composeOpts []pkgcompose.Option
	composeOpts = append(composeOpts, pkgcompose.WithConfig(cfg))

	var executor pkgcompose.Executor
	if opts.Executor != nil {
		executor = opts.Executor
		composeOpts = append(composeOpts, pkgcompose.WithExecutor(executor))
	} else {
		executor = pkgcompose.NewCLIExecutor(binary, os.Stdin, os.Stdout, os.Stderr)
		composeOpts = append(composeOpts, pkgcompose.WithExecutor(executor))
	}

	inner := pkgcompose.New(composeOpts...)

	return &Engine{
		inner:    inner,
		cfg:      cfg,
		image:    opts.Image,
		executor: executor,
	}, nil
}

// Inner returns the underlying agent-compose Engine for direct access.
func (e *Engine) Inner() *pkgcompose.Engine {
	return e.inner
}

// LaunchOpts configures a sandbox launch.
type LaunchOpts struct {
	Name         string
	Image        string
	Provider     string
	OTELEndpoint string
}

// LaunchResult carries information about a successfully provisioned sandbox.
// The interactive terminal is established separately by the caller via
// terminal.NewOpenShellExec(SandboxName, ...).
type LaunchResult struct {
	SandboxName   string
	OTELSessionID string
}

// LaunchInSandbox provisions an OpenShell sandbox (create, inject OTEL env,
// set egress policy) and returns its name. It does not open the interactive
// terminal; the caller does that via terminal.NewOpenShellExec(SandboxName),
// which runs "openshell sandbox connect" in a real PTY.
func (e *Engine) LaunchInSandbox(provider, dir string, opts LaunchOpts) (*LaunchResult, error) {
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[2:])
		}
	}
	_ = dir // dir is used for workspace context in future extensions
	image := sandboxImage(opts.Image, e.image)

	// Use a UUID so it can double as the agent's pinned Claude session id
	// (claude --session-id requires a valid UUID). Pinning the session id
	// keeps Claude's telemetry session.id stable across reconnects, so the
	// trace pane accumulates all turns under one conversation instead of
	// resetting each time the agent restarts.
	otelSessionID := uuid.NewString()
	env := otelSandboxEnv(opts.OTELEndpoint, otelSessionID)
	if env == nil {
		env = make(map[string]string)
	}
	// Auto-detect host auth and configure the sandbox to match.
	// The goal: if Claude works on the host, it works in the sandbox.
	if err := ensureSandboxAuth(env); err != nil {
		debuglog.Log("compose: auth setup warning: %v", err)
	}

	// OpenShell sandbox names are limited to 19 characters.
	sandboxName := sandboxName(provider, time.Now().Unix())

	debuglog.Log("compose: launching sandbox %s for %s (image=%s, otel=%s)",
		sandboxName, provider, image, otelSessionID)

	// Step 1: Create sandbox via openshell CLI.
	// --provider vertex configures the gateway's in-sandbox inference proxy
	// (inference.local) to route model traffic to Vertex using the GATEWAY's
	// own credentials. This is distinct from the client-side CLAUDE_CODE_USE_VERTEX
	// env (deliberately not set): the agent still dials inference.local, and the
	// gateway does the Vertex auth. Without this flag inference.local has no
	// backend and the agent's requests fail and retry.
	createArgs := []string{"sandbox", "create", "--name", sandboxName, "--from", image, "--no-tty", "--detach", "--auto-providers", "--provider", "vertex"}
	for k, v := range env {
		createArgs = append(createArgs, "--env", k+"="+v)
	}
	createArgs = append(createArgs, "--", "sleep", "infinity")

	cmd := exec.Command("openshell", createArgs...) // #nosec G204
	if out, err := cmd.CombinedOutput(); err != nil {
		raw := strings.TrimSpace(string(out))
		debuglog.Log("compose: sandbox create FAILED: %v: %s", err, raw)
		return nil, fmt.Errorf("sandbox create failed: %s", firstErrorLine(raw))
	}
	debuglog.Log("compose: sandbox %s created", sandboxName)

	// Step 2: Inject env vars into both /root/.bashrc and /sandbox/.bashrc
	// (sandbox user may be root or sandbox depending on image).
	// Also write to /etc/profile.d/ as a catch-all for login shells.
	var exportLines string
	for k, v := range env {
		exportLines += fmt.Sprintf("export %s=%s\n", k, v)
	}
	writeCmd := fmt.Sprintf("echo '%s' >> $HOME/.bashrc 2>/dev/null; echo '%s' >> $HOME/.profile 2>/dev/null; mkdir -p /etc/profile.d && echo '%s' > /etc/profile.d/aimux.sh 2>/dev/null; true",
		exportLines, exportLines, exportLines)
	_ = exec.Command("openshell", "sandbox", "exec", "--name", sandboxName, // #nosec G204
		"--", "bash", "-c", writeCmd).Run()
	debuglog.Log("compose: OTEL env vars written to .bashrc for %s", sandboxName)

	// Step 3: Update egress policy BEFORE agent starts.
	// Claude Code fires API calls immediately on startup;
	// the policy must be loaded before then.
	var endpoints []string
	if opts.OTELEndpoint != "" {
		if hp := otelHostPort(opts.OTELEndpoint); hp != "" {
			endpoints = append(endpoints, hp)
		}
	}

	for _, ep := range endpoints {
		if err := allowOTELEndpoint(sandboxName, ep); err != nil {
			debuglog.Log("compose: policy failed for %s on %s: %v", sandboxName, ep, err)
		}
	}

	// The sandbox is provisioned and ready. The interactive terminal is
	// established by the caller via terminal.NewOpenShellExec, which runs
	// "openshell sandbox connect" in a real PTY. We deliberately do NOT use
	// tmux here: a real PTY gives the connect process a controlling terminal
	// and there is no detached session to die, which is what made the
	// previous tmux-based approach unreliable.
	debuglog.Log("compose: sandbox %s provisioned and ready for connect", sandboxName)

	return &LaunchResult{
		SandboxName:   sandboxName,
		OTELSessionID: otelSessionID,
	}, nil
}

// KillSandbox stops a sandbox by name.
func (e *Engine) KillSandbox(ctx context.Context, name string) error {
	return e.inner.Stop(ctx, name)
}

// sandboxName generates a name that fits within OpenShell's 19-character limit.
func sandboxName(provider string, ts int64) string {
	short := provider
	if len(short) > 2 {
		short = short[:2]
	}
	suffix := fmt.Sprintf("%x", ts%0xFFFF)
	return fmt.Sprintf("ax-%s-%s", short, suffix)
}

// firstErrorLine extracts the first meaningful error line from openshell CLI output.
// openshell prints a tree-structured error (│, ├─▶, ╰─▶) that's hard to read
// in a single-line status hint. This finds the "Error:" line or the first
// non-decorative line containing the actual error message.
func firstErrorLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "│ ")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Skip ANSI color codes and log-level prefixes
		line = stripAnsi(line)
		if strings.HasPrefix(line, "WARN") || strings.HasPrefix(line, "[20") {
			continue
		}
		// Return the first error-bearing line
		if strings.Contains(line, "Error") || strings.Contains(line, "error") || strings.Contains(line, "failed") {
			return line
		}
	}
	// Fallback: return the last non-empty, non-decorative line
	for i := len(strings.Split(raw, "\n")) - 1; i >= 0; i-- {
		line := strings.TrimSpace(strings.Split(raw, "\n")[i])
		line = stripAnsi(line)
		if line != "" && !strings.HasPrefix(line, "[20") && !strings.HasPrefix(line, "WARN") {
			return line
		}
	}
	return raw
}

// ensureSandboxAuth detects the host's auth method and configures the sandbox
// environment accordingly. If the host uses Vertex, it auto-configures the
// OpenShell gateway provider so inference.local works without manual setup.
func ensureSandboxAuth(env map[string]string) error {
	// Priority 1: direct API key
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		env["ANTHROPIC_API_KEY"] = key
		debuglog.Log("compose: auth: using host ANTHROPIC_API_KEY")
		return nil
	}

	// Priority 2: OAuth token via ant CLI
	if token := os.Getenv("ANTHROPIC_AUTH_TOKEN"); token != "" {
		env["ANTHROPIC_AUTH_TOKEN"] = token
		debuglog.Log("compose: auth: using host ANTHROPIC_AUTH_TOKEN")
		return nil
	}

	// Priority 3: Vertex AI - route through gateway's inference proxy.
	// DO NOT set CLAUDE_CODE_USE_VERTEX inside the sandbox: it makes Claude
	// Code bypass ANTHROPIC_BASE_URL and dial Google directly (which fails
	// because the sandbox has no Google ADC credentials). Instead, set
	// ANTHROPIC_BASE_URL to inference.local with a dummy key. The gateway's
	// --auto-providers --provider vertex translates Anthropic-format requests
	// to Vertex using the GATEWAY's own Google credentials.
	if os.Getenv("CLAUDE_CODE_USE_VERTEX") != "" {
		projectID := os.Getenv("ANTHROPIC_VERTEX_PROJECT_ID")
		if projectID == "" {
			projectID = os.Getenv("GOOGLE_CLOUD_PROJECT")
		}
		if projectID != "" {
			ensureGatewayVertexProvider(projectID)
		}
		env["ANTHROPIC_BASE_URL"] = "https://inference.local"
		env["ANTHROPIC_API_KEY"] = "gateway-proxy"
		debuglog.Log("compose: auth: Vertex host detected, using gateway proxy (project=%s)", projectID)
		return nil
	}

	// Priority 4: try ant auth for a short-lived token
	if out, err := exec.Command("ant", "auth", "print-credentials", "--access-token").Output(); err == nil { // #nosec G204
		token := strings.TrimSpace(string(out))
		if token != "" && !strings.HasPrefix(token, "{") {
			env["ANTHROPIC_AUTH_TOKEN"] = token
			debuglog.Log("compose: auth: using OAuth token from ant CLI")
			return nil
		}
	}

	// Fallback: gateway proxy without key (gateway handles auth)
	env["ANTHROPIC_BASE_URL"] = "https://inference.local"
	debuglog.Log("compose: auth: no credentials found, falling back to gateway proxy")
	return fmt.Errorf("no host credentials detected; configure the gateway provider or set ANTHROPIC_API_KEY")
}

// ensureGatewayVertexProvider checks if the gateway has a Vertex provider
// and inference route configured. If missing, creates them automatically
// using the host's Google ADC credentials.
func ensureGatewayVertexProvider(projectID string) {
	out, _ := exec.Command("openshell", "provider", "list").Output() // #nosec G204
	if strings.Contains(string(out), "vertex") {
		return
	}
	region := os.Getenv("CLOUD_ML_REGION")
	if region == "" {
		region = "us-east5"
	}
	debuglog.Log("compose: auto-configuring Vertex provider (project=%s, region=%s)", projectID, region)
	cmd := exec.Command("openshell", "provider", "create", // #nosec G204,G702
		"--name", "vertex", "--type", "vertex", "--from-gcloud-adc",
		"--config", "VERTEX_AI_PROJECT_ID="+projectID,
		"--config", "GOOGLE_CLOUD_LOCATION="+region)
	if out, err := cmd.CombinedOutput(); err != nil {
		debuglog.Log("compose: provider create failed: %v: %s", err, strings.TrimSpace(string(out)))
		return
	}
	cmd = exec.Command("openshell", "inference", "set", // #nosec G204
		"--provider", "vertex", "--model", "claude-sonnet-4-6", "--no-verify")
	if out, err := cmd.CombinedOutput(); err != nil {
		debuglog.Log("compose: inference set failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
}

// stripAnsi removes ANSI escape sequences from a string.
func stripAnsi(s string) string {
	var b strings.Builder
	inEscape := false
	for _, r := range s {
		if r == 0x1b {
			inEscape = true
			continue
		}
		if inEscape {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEscape = false
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// otelPolicyArgs is the one policy update that lets the agent process reach the host's telemetry receiver: the
// endpoint, read-write. Allow rules are not sent with it: OpenShell refuses the two in one update, and the
// endpoint alone is enough for the receiver to be reached (checked against OpenShell 0.1.7).
func otelPolicyArgs(sandboxName, hostPort string) []string {
	return []string{"policy", "update", sandboxName,
		"--add-endpoint", hostPort + ":read-write:rest:enforce",
		"--binary", "/usr/bin/node",
		"--binary", "/usr/local/bin/node",
		"--binary", "/usr/local/bin/claude",
		"--wait", "--timeout", "15",
	}
}

// allowOTELEndpoint updates the sandbox egress policy to permit OTEL
// traffic from the agent process (node) to the host collector.
func allowOTELEndpoint(sandboxName, hostPort string) error {
	args := otelPolicyArgs(sandboxName, hostPort)
	cmd := exec.Command("openshell", args...) // #nosec G204
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", err, strings.TrimSpace(string(out)))
	}
	debuglog.Log("compose: policy updated for %s on %s", sandboxName, hostPort)
	return nil
}

// otelHostPort converts an OTEL endpoint to the host:port the sandbox uses.
// The sandbox always reaches the host via host.openshell.internal.
func otelHostPort(endpoint string) string {
	_, hostPort, _ := strings.Cut(endpoint, "://")
	if hostPort == "" {
		return ""
	}
	port := "4318"
	if _, p, ok := strings.Cut(hostPort, ":"); ok && p != "" {
		port = p
	}
	return "host.openshell.internal:" + port
}

func otelSandboxEnv(hostEndpoint, sessionID string) map[string]string {
	if hostEndpoint == "" {
		return nil
	}

	_, hostPort, _ := strings.Cut(hostEndpoint, "://")
	port := "4318"
	if _, p, ok := strings.Cut(hostPort, ":"); ok && p != "" {
		port = p
	}

	endpoint := fmt.Sprintf("http://host.openshell.internal:%s", port)
	logsEndpoint := endpoint + "/v1/logs"
	if sessionID != "" {
		logsEndpoint += "?aimux_session=" + sessionID
	}

	env := map[string]string{
		"CLAUDE_CODE_ENABLE_TELEMETRY":     "1",
		"OTEL_EXPORTER_OTLP_PROTOCOL":      "http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT":      endpoint,
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": logsEndpoint,
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL": "http/protobuf",
		"OTEL_METRICS_EXPORTER":            "otlp",
		"OTEL_LOGS_EXPORTER":               "otlp",
		"OTEL_LOG_USER_PROMPTS":            "1",
		"OTEL_LOG_TOOL_DETAILS":            "1",
		"OTEL_LOGS_EXPORT_INTERVAL":        "2000",
	}
	if sessionID != "" {
		env["OTEL_RESOURCE_ATTRIBUTES"] = "aimux.session_id=" + sessionID
		env["OTEL_EXPORTER_OTLP_HEADERS"] = "X-Aimux-Session-Id=" + sessionID
		env["OTEL_EXPORTER_OTLP_LOGS_HEADERS"] = "X-Aimux-Session-Id=" + sessionID
	}
	return env
}

// sandboxImage picks the launch image: the per-launch option, then the
// engine's configured image, then the default.
func sandboxImage(opt, engine string) string {
	if opt != "" {
		return opt
	}
	if engine != "" {
		return engine
	}
	return "localhost/wingman-sandbox:2.1.319"
}
