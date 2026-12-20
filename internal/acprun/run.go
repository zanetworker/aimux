// Package acprun continues an existing agent session through an ACP adapter
// (claude-agent-acp, codex-acp): it starts the adapter, loads the session,
// sends prompts, streams updates as numbered events and relays permission
// requests. The session's own files stay the source of truth, so the agent
// CLI on the laptop continues the same conversation afterwards.
package acprun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// Event kinds.
const (
	KindUpdate     = "update"     // Data: one ACP session update (agent text, tool call, plan, ...)
	KindPermission = "permission" // Data: the ACP permission request sent to the approver
)

// maxRunEvents bounds the history a run keeps for Events; a long-lived run
// would otherwise grow without limit. Callers that need everything use the
// Prompt callback.
const maxRunEvents = 1000

// Event is one thing that happened during a run, numbered so a client that
// reconnects can ask for everything after the last number it saw.
type Event struct {
	Seq  int64           `json:"seq"`
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
}

// Spec is how to launch an ACP adapter.
type Spec struct {
	Command string
	Args    []string
	Cwd     string   // the session's working directory
	Env     []string // extra KEY=VALUE pairs on top of aimux's environment
	// Meta is sent as _meta on session/new and session/load, so options such
	// as claude-agent-acp's tool lockdown also hold for a reloaded session.
	Meta map[string]any
}

// Approver decides a permission request. It returns the chosen option ID,
// or ok=false to deny. It should return when ctx is done.
type Approver func(ctx context.Context, req acp.RequestPermissionRequest) (optionID string, ok bool)

// Run is one adapter process driving one loaded session.
type Run struct {
	sessionID acp.SessionId
	approve   Approver
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	conn      *acp.ClientSideConnection

	promptMu sync.Mutex // one prompt at a time
	// cancelMu makes deciding to send a cancel and sending it one step that a
	// new prompt cannot start in the middle of: the notification names only
	// the session, so a late one would stop the next turn.
	cancelMu sync.Mutex

	mu            sync.Mutex
	configOptions []acp.SessionConfigOption // the session's settings, as the agent last reported them
	events        []Event
	seq           int64
	loading       bool
	onEvent       func(Event)
	closed        bool
	// prompting is true while a prompt is in flight; cancelPending records a
	// Cancel that arrived before the prompt was sent, which then ends it.
	prompting     bool
	cancelPending bool
	promptGen     int // counts prompts, so a re-sent cancel never reaches the next one

	beforeCancelRetry func() // test hook, between a retry's check and its send

	images bool // the agent takes image blocks (promptCapabilities.image)
}

// Start launches the adapter, initializes it and loads sessionID. Updates the
// agent replays while loading are history and are not reported as events.
func Start(ctx context.Context, spec Spec, sessionID string, approve Approver) (*Run, error) {
	meta, err := encodeMeta(spec.Meta)
	if err != nil {
		return nil, err
	}
	r, init, err := launch(ctx, spec, approve)
	if err != nil {
		return nil, err
	}
	if !init.AgentCapabilities.LoadSession {
		_ = r.Close()
		return nil, fmt.Errorf("ACP adapter %s cannot load existing sessions", spec.Command)
	}
	r.sessionID = acp.SessionId(sessionID)
	r.setLoading(true)
	resp, err := r.conn.LoadSession(ctx, acp.LoadSessionRequest{
		SessionId: r.sessionID, Cwd: spec.Cwd, McpServers: []acp.McpServer{}, Meta: meta,
	})
	r.setLoading(false)
	if err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("load session %s in %s: %w", sessionID, spec.Cwd, err)
	}
	r.setConfigOptions(resp.ConfigOptions)
	return r, nil
}

// encodeMeta turns spec.Meta into the _meta the agent receives. A value that cannot be encoded
// as JSON is an error before the adapter starts; no values send no _meta.
func encodeMeta(values map[string]any) (acp.Meta, error) {
	meta, err := acp.NewMeta(values)
	if err != nil {
		return nil, fmt.Errorf("encode _meta for the ACP adapter: %w", err)
	}
	return meta, nil
}

// StartNew launches the adapter and starts a new session in spec.Cwd; its id
// is r.SessionID(). The agent writes the session file on the first prompt.
func StartNew(ctx context.Context, spec Spec, approve Approver) (*Run, error) {
	meta, err := encodeMeta(spec.Meta)
	if err != nil {
		return nil, err
	}
	r, _, err := launch(ctx, spec, approve)
	if err != nil {
		return nil, err
	}
	resp, err := r.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: spec.Cwd, McpServers: []acp.McpServer{}, Meta: meta})
	if err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("new session in %s: %w", spec.Cwd, err)
	}
	r.sessionID = resp.SessionId
	r.setConfigOptions(resp.ConfigOptions)
	return r, nil
}

func (r *Run) setConfigOptions(opts []acp.SessionConfigOption) {
	r.mu.Lock()
	r.configOptions = opts
	r.mu.Unlock()
}

// modelOption is the session's model selector: the select option in the
// model category, or one with id "model" when the agent sets no category.
func modelOption(opts []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
	var byID *acp.SessionConfigOptionSelect
	for _, o := range opts {
		if o.Select == nil {
			continue
		}
		if o.Select.Category != nil && *o.Select.Category == acp.SessionConfigOptionCategoryModel {
			return o.Select
		}
		if o.Select.Id == "model" && byID == nil {
			byID = o.Select
		}
	}
	return byID
}

func selectValues(o acp.SessionConfigSelectOptions) []string {
	var vals []string
	if o.Ungrouped != nil {
		for _, v := range *o.Ungrouped {
			vals = append(vals, string(v.Value))
		}
	}
	if o.Grouped != nil {
		for _, g := range *o.Grouped {
			for _, v := range g.Options {
				vals = append(vals, string(v.Value))
			}
		}
	}
	return vals
}

// Model is the session's current model as the agent reports it, or "" when
// the agent offers no model selector.
func (r *Run) Model() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if o := modelOption(r.configOptions); o != nil {
		return string(o.CurrentValue)
	}
	return ""
}

// SetModel switches the session to model, which must be one of the values
// the agent's model selector offers. Call it between prompts.
func (r *Run) SetModel(ctx context.Context, model string) error {
	r.mu.Lock()
	o := modelOption(r.configOptions)
	var id acp.SessionConfigId
	var offered []string
	if o != nil {
		id, offered = o.Id, selectValues(o.Options)
	}
	r.mu.Unlock()
	if o == nil {
		return fmt.Errorf("session %s: the agent offers no model selector, cannot switch to %s", r.sessionID, model)
	}
	found := false
	for _, v := range offered {
		found = found || v == model
	}
	if !found {
		return fmt.Errorf("session %s: %w: %q (offered: %s)", r.sessionID, ErrModelNotOffered, model, strings.Join(offered, ", "))
	}
	resp, err := r.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		SessionId: r.sessionID, ConfigId: id, Value: acp.SessionConfigValueId(model),
	}})
	if err != nil {
		return fmt.Errorf("session %s: set model %s: %w", r.sessionID, model, err)
	}
	r.setConfigOptions(resp.ConfigOptions)
	return nil
}

// SessionID is the session this run continues.
func (r *Run) SessionID() string { return string(r.sessionID) }

// launch starts and initializes the adapter, with no session yet.
func launch(ctx context.Context, spec Spec, approve Approver) (*Run, acp.InitializeResponse, error) {
	r := &Run{approve: approve}
	cmd := exec.Command(spec.Command, spec.Args...) // #nosec G204 -- adapter command comes from aimux config
	cmd.Dir = spec.Cwd
	cmd.Env = adapterEnv(os.Environ(), spec.Env)
	// Own session (and so own process group): Close also stops what a
	// wrapper like npx started, and the agent has no controlling terminal,
	// so it cannot read keystrokes meant for aimux's approval prompt.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, acp.InitializeResponse{}, fmt.Errorf("start ACP adapter: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, acp.InitializeResponse{}, fmt.Errorf("start ACP adapter: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, acp.InitializeResponse{}, fmt.Errorf("start ACP adapter %s: %w", spec.Command, err)
	}
	r.cmd, r.stdin = cmd, stdin
	r.conn = acp.NewClientSideConnection(client{r}, stdin, stdout)
	// The SDK logs connection events to slog.Default, which would land in the
	// user's terminal output.
	r.conn.SetLogger(slog.New(slog.DiscardHandler))

	init, err := r.conn.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		// No fs or terminal capabilities: the agent must not reach into
		// files or shells through aimux.
		ClientCapabilities: acp.ClientCapabilities{},
		ClientInfo:         &acp.Implementation{Name: "aimux", Version: "1"},
	})
	if err != nil {
		_ = r.Close()
		return nil, acp.InitializeResponse{}, fmt.Errorf("initialize ACP adapter %s: %w", spec.Command, err)
	}
	r.images = init.AgentCapabilities.PromptCapabilities.Image
	return r, init, nil
}

func (r *Run) setLoading(v bool) {
	r.mu.Lock()
	r.loading = v
	r.mu.Unlock()
}

// Prompt sends text and blocks until the agent ends its turn, calling onEvent
// for each event of this turn. It returns the ACP stop reason.
func (r *Run) Prompt(ctx context.Context, text string, onEvent func(Event)) (string, error) {
	return r.prompt(ctx, []acp.ContentBlock{acp.TextBlock(text)}, onEvent)
}

// AcceptsImages reports whether the agent advertised image prompts
// (promptCapabilities.image) when it was initialized.
func (r *Run) AcceptsImages() bool { return r.images }

// PromptImage is Prompt with img after the text (a text block, then an
// image block). It returns ErrNoImages, sending nothing, when the agent
// does not take images; a nil img is Prompt.
func (r *Run) PromptImage(ctx context.Context, text string, img *Image, onEvent func(Event)) (string, error) {
	if img == nil {
		return r.Prompt(ctx, text, onEvent)
	}
	if !r.images {
		return "", ErrNoImages
	}
	return r.prompt(ctx, []acp.ContentBlock{acp.TextBlock(text), acp.ImageBlock(img.Data, img.MimeType)}, onEvent)
}

func (r *Run) prompt(ctx context.Context, blocks []acp.ContentBlock, onEvent func(Event)) (string, error) {
	r.promptMu.Lock()
	defer r.promptMu.Unlock()
	r.cancelMu.Lock()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		r.cancelMu.Unlock()
		return "", errors.New("run is closed")
	}
	if r.cancelPending {
		r.cancelPending = false
		r.mu.Unlock()
		r.cancelMu.Unlock()
		return string(acp.StopReasonCancelled), nil
	}
	r.onEvent = onEvent
	r.prompting = true
	r.promptGen++
	r.mu.Unlock()
	r.cancelMu.Unlock()
	defer func() {
		r.mu.Lock()
		r.onEvent = nil
		r.prompting = false
		r.cancelPending = false
		r.mu.Unlock()
	}()

	resp, err := r.conn.Prompt(ctx, acp.PromptRequest{
		SessionId: r.sessionID,
		Prompt:    blocks,
	})
	if err != nil {
		return "", fmt.Errorf("prompt session %s: %w", r.sessionID, err)
	}
	return string(resp.StopReason), nil
}

// Cancel asks the agent to stop the current turn; Prompt then returns
// "cancelled". A Cancel before the prompt is sent ends that prompt at once.
func (r *Run) Cancel() {
	r.cancelMu.Lock()
	r.mu.Lock()
	prompting, gen := r.prompting, r.promptGen
	if !prompting {
		r.cancelPending = true
	}
	r.mu.Unlock()
	r.sendCancel()
	r.cancelMu.Unlock()
	if !prompting {
		return
	}
	// The cancel may reach the agent before it has registered the prompt we
	// just sent, and be ignored. Repeat it while that same prompt still runs
	// (cancelling a turn is idempotent).
	go func() {
		for _, wait := range []time.Duration{250 * time.Millisecond, time.Second} {
			time.Sleep(wait)
			r.cancelMu.Lock()
			r.mu.Lock()
			same := r.prompting && r.promptGen == gen && !r.closed
			r.mu.Unlock()
			if same {
				if r.beforeCancelRetry != nil {
					r.beforeCancelRetry()
				}
				r.sendCancel()
			}
			r.cancelMu.Unlock()
			if !same {
				return
			}
		}
	}()
}

func (r *Run) sendCancel() {
	_ = r.conn.Cancel(context.Background(), acp.CancelNotification{SessionId: r.sessionID})
}

// Events returns the events numbered after seq, oldest first.
func (r *Run) Events(after int64) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Event
	for _, e := range r.events {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out
}

// PID is the adapter's process ID.
func (r *Run) PID() int { return r.cmd.Process.Pid }

// Close stops the adapter and everything it started. It is safe to call twice.
func (r *Run) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.mu.Unlock()
	_ = r.stdin.Close()
	_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL) // the group may already be gone
	_ = r.cmd.Wait()                                      // reap; the exit status is expected to be a kill
	return nil
}

func (r *Run) emit(kind string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		data, _ = json.Marshal(map[string]string{"error": err.Error()})
	}
	r.mu.Lock()
	if r.loading {
		r.mu.Unlock()
		return
	}
	r.seq++
	e := Event{Seq: r.seq, Kind: kind, Data: data}
	r.events = append(r.events, e)
	if len(r.events) > maxRunEvents {
		r.events = r.events[len(r.events)-maxRunEvents:]
	}
	cb := r.onEvent
	r.mu.Unlock()
	if cb != nil {
		cb(e)
	}
}

// client answers the agent's requests to aimux.
type client struct{ r *Run }

func (c client) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	if u := n.Update.ConfigOptionUpdate; u != nil {
		c.r.setConfigOptions(u.ConfigOptions) // the agent changed a setting itself, e.g. its model
	}
	c.r.emit(KindUpdate, n.Update)
	return nil
}

func (c client) RequestPermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.r.emit(KindPermission, req)
	if c.r.approve != nil {
		if id, ok := c.r.approve(ctx, req); ok {
			for _, o := range req.Options {
				if string(o.OptionId) == id {
					return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(o.OptionId)}, nil
				}
			}
			// An option the agent never offered is treated as a denial.
		}
	}
	return acp.RequestPermissionResponse{Outcome: denyOutcome(req.Options)}, nil
}

// denyOutcome picks the agent's own reject option, so the agent records a
// clear refusal; without one, the request is cancelled.
func denyOutcome(opts []acp.PermissionOption) acp.RequestPermissionOutcome {
	for _, kind := range []acp.PermissionOptionKind{acp.PermissionOptionKindRejectOnce, acp.PermissionOptionKindRejectAlways} {
		for _, o := range opts {
			if o.Kind == kind {
				return acp.NewRequestPermissionOutcomeSelected(o.OptionId)
			}
		}
	}
	return acp.NewRequestPermissionOutcomeCancelled()
}

func (c client) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, errNotOffered
}

func (c client) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, errNotOffered
}

// ErrModelNotOffered is returned by SetModel for a model the agent's model
// selector does not list.
var ErrModelNotOffered = errors.New("model is not offered by the agent")

// errNotOffered answers requests for capabilities aimux does not advertise.
var errNotOffered = errors.New("aimux does not offer this capability to agents")

func (c client) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, errNotOffered
}

func (c client) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, errNotOffered
}

func (c client) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, errNotOffered
}

func (c client) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, errNotOffered
}

func (c client) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, errNotOffered
}

func (c client) CompleteElicitation(context.Context, acp.CompleteElicitationNotification) error {
	return nil // nothing was elicited
}

// CreateElicitation declines: aimux has no way yet to put an agent's structured question to the
// person, so the agent goes on without an answer.
func (c client) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, errNotOffered
}

// adapterEnv is the adapter's environment: aimux's own plus extra, without
// CLAUDECODE, which makes Claude Code refuse to start inside another session.
func adapterEnv(base, extra []string) []string {
	env := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		if !strings.HasPrefix(kv, "CLAUDECODE=") {
			env = append(env, kv)
		}
	}
	return append(env, extra...)
}
