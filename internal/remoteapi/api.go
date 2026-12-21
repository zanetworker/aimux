package remoteapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"
	aimuxapi "github.com/zanetworker/aimux/api"
	"github.com/zanetworker/aimux/internal/acprun"
	"github.com/zanetworker/aimux/internal/catalog"
	"github.com/zanetworker/aimux/internal/clientscope"
	"github.com/zanetworker/aimux/internal/decide"
	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/folders"
	"github.com/zanetworker/aimux/internal/harness"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/macconfirm"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/profilerun"
	"github.com/zanetworker/aimux/internal/push"
	"github.com/zanetworker/aimux/internal/remoteapi/chatqueue"
	"github.com/zanetworker/aimux/internal/remoteapi/devicelogin"
	"github.com/zanetworker/aimux/internal/sessioncontext"
	"github.com/zanetworker/aimux/internal/sessionstate"
	"github.com/zanetworker/aimux/internal/terminput"
	"github.com/zanetworker/aimux/internal/toolgateway"
	"github.com/zanetworker/aimux/internal/waiting"
)

// Session states as clients see them: the catalog's.
const (
	StateIdle           = catalog.StateIdle           // can be continued from here
	StateOpenInTerminal = catalog.StateOpenInTerminal // follow only
	StateBusy           = catalog.StateBusy           // aimux is running a turn
	// StateUnavailable: created here, but its first prompt failed before the
	// agent wrote the session, so there is nothing to continue.
	StateUnavailable = catalog.StateUnavailable
)

// Session is one entry in the session list. Automated sessions (started by
// a program, e.g. `claude -p`) are left out unless include_automated=1.
type Session struct {
	ID         string    `json:"id"`
	Provider   string    `json:"provider"`
	Title      string    `json:"title"`
	Project    string    `json:"project"`
	LastActive time.Time `json:"lastActive"`
	State      string    `json:"state"`
	LastPrompt string    `json:"lastPrompt,omitempty"` // the latest message the user sent
	// Description is the shown description (history.ShownDescription): the
	// owner's, else Claude Code's away summary, else aimux's.
	Description string `json:"description,omitempty"`
	Pinned      bool   `json:"pinned"` // the session's star
	// Folder, Mac and Working are filled for the session list only.
	Folder *folders.Folder `json:"folder,omitempty"` // where the session ran, named once per path
	// Mac is set when the running claude is in an iTerm2 pane.
	Mac *terminput.MacPlace `json:"mac,omitempty"`
	// Working: the session is open in a terminal and Claude's registry calls it busy.
	Working bool `json:"working,omitempty"`
	// Waiting is set while a session open in a terminal shows a permission
	// prompt, from the marker its Claude Code hook wrote (internal/waiting).
	Waiting *waiting.Waiting `json:"waiting,omitempty"`
	// Activity is what the session is doing now (sessionstate): working,
	// needs_you, idle or gone. Set on the list and the detail.
	Activity sessionstate.Activity `json:"activity,omitempty"`
	// Profile, Client and Page are set for sessions started under a profile
	// (the session list with a client or url filter).
	Profile string `json:"profile,omitempty"`
	Client  string `json:"client,omitempty"`
	Page    *Page  `json:"page,omitempty"`
}

// Page is the web page a profile session was started on.
type Page struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// SessionDetail is a session plus its most recent turns.
type SessionDetail struct {
	Session
	Turns []Turn `json:"turns"`
	// Stats is absent while the session is not in the index yet.
	Stats *SessionStats `json:"stats,omitempty"`
	// Terminal is set only for sessions open in a terminal on the Mac.
	Terminal *TerminalStatus `json:"terminal,omitempty"`
	// Repo is set only when the session's folder is a git repository on a
	// known host (GitHub or GitLab).
	Repo *Repo `json:"repo,omitempty"`
	// Queue is set only when the session's chat queue holds items.
	Queue *QueueStatus `json:"queue,omitempty"`
}

// TerminalInput types into sessions open in a terminal on the Mac, after its
// own safety checks (terminput.Service).
type TerminalInput interface {
	Send(ctx context.Context, sessionID, text, idemKey string) error
	// SendReplacing clears the input box first (the owner asked to replace
	// its text); terminput.ErrNotCleared when it would not empty.
	SendReplacing(ctx context.Context, sessionID, text, idemKey string) error
	// SendNow is Send allowed while Claude works on a turn (Send now): the
	// harness takes the message during the turn; every other check stays.
	SendNow(ctx context.Context, sessionID, text, idemKey string) error
	Press(ctx context.Context, sessionID, promptID string, option terminput.Key, idemKey string) error
}

// SessionStats is what a session has cost and used so far, from the index.
type SessionStats struct {
	CostUSD          float64    `json:"costUsd"`
	TokensIn         int64      `json:"tokensIn"`
	TokensOut        int64      `json:"tokensOut"`
	CacheReadTokens  int64      `json:"cacheReadTokens"`
	CacheWriteTokens int64      `json:"cacheWriteTokens"`
	Turns            int        `json:"turns"`
	StartTime        *time.Time `json:"startTime,omitempty"` // nil when the index has none
	DurationMin      float64    `json:"durationMin"`
	Model            string     `json:"model,omitempty"`
	GitBranch        string     `json:"gitBranch,omitempty"`
}

// API serves /v1. Sessions and Session read aimux's session index.
type API struct {
	Version string // reported by /v1/health
	// StartedAt is when this serve started, reported on LivenessPath.
	StartedAt time.Time
	Broker    *Broker
	Sessions  func(ctx context.Context, limit int, includeAutomated bool) ([]Session, error)
	Session   func(ctx context.Context, id string, turns int) (SessionDetail, error)
	// SessionsAt, if set with States, serves the list instead of Sessions,
	// given the state service's open-sessions read (LocalIndex.SessionsAt),
	// so `state`, `working` and `activity` come from one read.
	SessionsAt func(ctx context.Context, limit int, includeAutomated bool, open map[string]harness.Holder) ([]Session, error)
	// SessionExists, if set, is the queue routes' check that a session is
	// known, without reading its detail; nil falls back to Session.
	SessionExists func(ctx context.Context, id string) error
	Search        func(ctx context.Context, query string, limit int) ([]SearchHit, error)
	// Projects lists the folders a new session may start in; Create starts
	// one there and returns its id.
	Projects func(ctx context.Context) ([]Project, error)
	Create   func(ctx context.Context, cwd, text string) (string, error)
	// Places, if set, gives the iTerm2 pane of each open session by id, and
	// Folder the named folder of a session's project path; both fill the
	// session list only. Nil leaves the fields absent.
	Places func(ctx context.Context) map[string]terminput.MacPlace
	Folder func(path string) folders.Folder
	// Client, if set, is a browser client served at /app/ behind the same
	// identity check as /v1. It is any handler; the server knows nothing
	// else about it.
	Client http.Handler
	// RegisterDevice and UnregisterDevice, if set, let a native app sign a
	// phone up for approval notifications (APNs) and off again.
	RegisterDevice   func(push.Device) error
	UnregisterDevice func(token string) error
	// TerminalInput, with TerminalEnabled (remote_access.terminal_input.enabled),
	// serves /terminal/messages and /terminal/keys; otherwise both answer
	// 403 disabled.
	TerminalInput   TerminalInput
	TerminalEnabled bool
	// Links, if it names a Jira base, is reported in /v1/health.
	Links *Links
	// TerminalTyped, if set, is told after a successful send or key press,
	// so a cached terminal status of that session is dropped.
	TerminalTyped func(sessionID string)
	// Log, if set, receives details the server keeps from clients, such as
	// a terminal driver's error text.
	Log io.Writer
	// DeviceLogin, if set (remote_access.device_login), serves /v1/auth,
	// requires a paired device's session on every other route but the open
	// ones, ends event streams with their session and audits each action.
	// Nil keeps the tailnet check alone.
	DeviceLogin *devicelogin.Server
	// Queue, if set, serves /v1/sessions/{id}/queue. QueueKick (the
	// dispatcher's Kick) is called after each change; QueueNote gives a
	// session's waiting line. QueueSentNow (the dispatcher's NoteSentNow)
	// is told the text of each Send now before it is typed, so its history
	// turn is not taken for the owner's; the func it returns is called when
	// the send fails. Any of them may be nil.
	Queue        *chatqueue.Store
	QueueKick    func()
	QueueNote    func(session string) string
	QueueSentNow func(session, text string) (forget func())
	// Record, if set, gives a session's history record (its file and
	// metadata) and serves PATCH /v1/sessions/{id}/meta; with Naming it also
	// serves POST /v1/sessions/{id}/describe.
	Record func(ctx context.Context, id string) (history.Session, error)
	// Naming, if set, makes titles and descriptions ("Update summary") and
	// reports its state in health. With AutoName (sessions.auto_title) it is
	// also told which sessions clients show, to name them automatically.
	Naming   Naming
	AutoName bool
	// LastOnMac, if set, is the session last in front on the Mac
	// (terminput.LastFocus.Last).
	LastOnMac func() (id string, at time.Time, ok bool)
	// States, if set, is the session state service: it fills `activity`
	// and `waiting` on the list and detail, and `working` on the list.
	States *sessionstate.Service
	// Handoff, if set, serves POST /v1/sessions/{id}/open-on-mac (health
	// openOnMac); nil answers 503 no_terminal.
	Handoff *Handoff

	// Profiles, if set with ProfileSessions and NewProfileSession, serves
	// /v1/profiles and `profile` on POST /v1/sessions. It returns the
	// resolved manifests (profile.Resolve) by name, Available set.
	Profiles func() (map[string]profile.Manifest, error)
	// Scopes says which profiles each client may ask for, and its limits.
	Scopes clientscope.Scopes
	// ProfileSessions records the sessions started under a profile;
	// NewProfileSession starts one (the engine for its profile's Runs) and
	// returns its id. The API records the Meta it gave.
	ProfileSessions   *profilerun.Store
	NewProfileSession func(ctx context.Context, m profilerun.Meta, page string) (string, error)
	// CancelProfileSession, if set, stops a session NewProfileSession made
	// that could not be recorded (the engine's Cancel), so it is never used.
	CancelProfileSession func(session string) error
	// ProfileHealth, if set, reports whether the profile sessions file can
	// be read (profilerun.Router.Health); its error shows in /v1/health.
	ProfileHealth func() error
	// ProfileSessionLive, if set, reports whether the engine can still run
	// a recorded profile session; a page request never continues one that
	// is not (a run session lost when remote serve restarted).
	ProfileSessionLive func(session string) bool
	// StepUpLegacy (remote_access.step_up_legacy) applies the host-profile
	// step-up to new sessions without a profile, which run on the host.
	StepUpLegacy bool
	// Audit, if set, receives the local clients' audit lines; nil uses
	// DeviceLogin's. With neither, nothing is written.
	Audit *devicelogin.Audit
	// Now, if set, is the clock of the client limits; nil is time.Now.
	Now func() time.Time
	// LocalOnly is reported on health: this serve has local sockets only
	// (remote serve --local-only, as Wingman starts it).
	LocalOnly bool
	// Tools, if set with Profiles, serves GET /v1/tools: the current tool
	// snapshot and the gateway's live listings. It must not contact a
	// backend; nil answers 404 not_supported.
	Tools func() ToolsView
	// Pins, if set with Tools, is the pins file POST /v1/tools/approve
	// writes (as aimux tools approve does); nil answers 404 not_supported.
	Pins *toolgateway.PinStore
	// Relist, if set, has the tool gateway list source afresh before an
	// approval checks its pins (Tools then reads the new listing); an error
	// or ctx's end answers 503 and nothing is approved.
	// It returns the tool snapshot version the gateway listed under.
	// version is the tool snapshot the approval checks against; the gateway
	// applies it first when it serves an older one.
	Relist func(ctx context.Context, source, version string) (RelistView, error)
	// MacConfirm, if set, shows the person at the Mac a native confirm
	// dialog (macconfirm.System on macOS): the mac-confirm step-up of an
	// approval. nil makes that kind unusable here.
	MacConfirm func(ctx context.Context, title, text string) (macconfirm.Answer, error)
	confirming atomic.Bool // a mac-confirm dialog is open
	// ModeRouter, if set, answers POST /v1/route (internal/autoroute); nil
	// answers every question undecided (source unavailable), so the client
	// asks the person instead.
	ModeRouter *decide.Decider
	// SessionContext, if set, serves the session catalog and attachments
	// on questions, for local clients whose scope has session_context; nil
	// answers 403 attachment_not_allowed.
	SessionContext *sessioncontext.Service

	limits       limiter      // per-client sessions and turns (clientscope limits)
	routeCalls   routeLimiter // per-client /v1/route calls
	catalogCalls routeLimiter // per-client session catalog calls

	createMu sync.Mutex         // guards created and flights; never held across a creation
	created  map[string]string  // client key -> new session id
	flights  map[string]*flight // creations in progress by flight key

	nowMu   sync.Mutex           // guards nowDone
	nowDone map[string]time.Time // session and key of a Send now that went through
}

// Handler returns the /v1 routes, admitting only allowed Tailscale logins
// arriving through tailscale serve for one of trustedHosts.
func (a *API) Handler(allowedLogins, trustedHosts []string) http.Handler {
	mux := a.routes()
	if a.DeviceLogin != nil {
		a.DeviceLogin.Register(mux)
	}
	// Local clients are confined and audited whatever wraps the chain.
	h := a.localAudit(a.localScope(mux))
	if a.DeviceLogin != nil {
		h = a.DeviceLogin.Middleware(h)
	}
	return a.withLiveness(RequireTailnetUser(allowedLogins, trustedHosts, h))
}

// LocalHost is the Host a local socket client sends (http://aimux.local).
const LocalHost = "aimux.local"

// LocalHandler serves the /v1 routes on a local client's socket. The socket
// names the client, so there is no tailnet identity or device login check,
// and nothing on the request (a header, a test seam) can change who it is.
// Confinement (localScope) and the local audit apply as on Handler. Host
// must be LocalHost and no web page may send it (no Origin), so a page that
// reaches the socket through some relay is refused.
func (a *API) LocalHandler(client string) http.Handler {
	h := a.localAudit(a.localScope(a.routes()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if normalizeHost(r.Host) != LocalHost || r.Header.Get("Origin") != "" || !fromOwnPage(r) {
			writeError(w, http.StatusForbidden, "forbidden", errors.New("not a local client request (Host must be "+LocalHost+")"))
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localClientKey{}, client)))
	})
}

// localClientKey holds the client a LocalHandler fixed for the request.
type localClientKey struct{}

// routes is the /v1 mux shared by Handler and LocalHandler.
func (a *API) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", a.health)
	mux.HandleFunc("GET /v1/openapi.yaml", serveContract)
	mux.HandleFunc("GET /v1/sessions", a.listSessions)
	mux.HandleFunc("GET /v1/sessions/{id}", a.getSession)
	mux.HandleFunc("POST /v1/sessions", a.audited(devicelogin.ActionNewSession, false, a.newSession))
	mux.HandleFunc("GET /v1/search", a.search)
	mux.HandleFunc("GET /v1/projects", a.projects)
	mux.HandleFunc("GET /v1/session-context/catalog", a.sessionCatalog)
	mux.HandleFunc("GET /v1/profiles", a.listProfiles)
	mux.HandleFunc("GET /v1/profiles/{name}", a.getProfile)
	mux.HandleFunc("GET /v1/tools", a.listTools)
	mux.HandleFunc("GET /v1/tools/{set}/diff", a.toolsDiff)
	mux.HandleFunc("POST /v1/tools/approve", a.audited(devicelogin.ActionToolsApprove, false, a.approveTools))
	mux.HandleFunc("POST /v1/route", a.audited(devicelogin.ActionRoute, false, a.route))
	mux.HandleFunc("POST /v1/route/label", a.audited(devicelogin.ActionRouteLabel, false, a.routeLabel))
	mux.HandleFunc("PATCH /v1/sessions/{id}/meta", a.patchMeta)
	mux.HandleFunc("POST /v1/sessions/{id}/describe", a.audited(devicelogin.ActionDescribe, true, a.describe))
	mux.HandleFunc("POST /v1/sessions/{id}/open-on-mac", a.audited(devicelogin.ActionOpenOnMac, true, a.openOnMac))
	mux.HandleFunc("POST /v1/sessions/{id}/messages", a.audited(devicelogin.ActionSend, true, a.sendMessage))
	mux.HandleFunc("POST /v1/sessions/{id}/terminal/messages", a.audited(devicelogin.ActionTerminalMessage, true, a.terminalMessage))
	mux.HandleFunc("POST /v1/sessions/{id}/terminal/keys", a.audited(devicelogin.ActionTerminalKey, true, a.terminalKey))
	mux.HandleFunc("GET /v1/sessions/{id}/events", a.events)
	mux.HandleFunc("POST /v1/sessions/{id}/cancel", a.audited(devicelogin.ActionCancel, true, a.cancel))
	mux.HandleFunc("GET /v1/sessions/{id}/queue", a.queueGet)
	mux.HandleFunc("POST /v1/sessions/{id}/queue", a.audited(devicelogin.ActionQueueAdd, true, a.queueAdd))
	mux.HandleFunc("PATCH /v1/sessions/{id}/queue/{item}", a.queuePatch)
	mux.HandleFunc("DELETE /v1/sessions/{id}/queue/{item}", a.audited(devicelogin.ActionQueueDelete, true, a.queueDelete))
	mux.HandleFunc("POST /v1/sessions/{id}/queue/resume", a.audited(devicelogin.ActionQueueResume, true, a.queueResume))
	mux.HandleFunc("POST /v1/sessions/{id}/queue/{item}/send-now", a.audited(devicelogin.ActionQueueSendNow, true, a.queueSendNow))
	mux.HandleFunc("POST /v1/approvals/{id}", a.audited(devicelogin.ActionApprove, false, a.answer))
	mux.HandleFunc("POST /v1/devices", a.registerDevice)
	mux.HandleFunc("DELETE /v1/devices/{token}", a.unregisterDevice)
	if a.Client != nil {
		mux.Handle("GET /app/", a.Client)
		mux.Handle("GET /app", http.RedirectHandler("/app/", http.StatusFound))
	}
	return mux
}

// audited writes an audit line for each request to h once it is answered:
// the action, the session in the path when withSession (never the body),
// and "ok" or http_<status>. Without device login it is h.
func (a *API) audited(action string, withSession bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if n := noteOf(r); n != nil { // a local client: localAudit writes its line
			n.action = action
			h(w, r)
			return
		}
		if a.DeviceLogin == nil {
			h(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		h(rec, r)
		result := "ok"
		if rec.status >= 400 {
			result = "http_" + strconv.Itoa(rec.status)
		}
		session := ""
		if withSession {
			session = r.PathValue("id")
		}
		act := action // per request: the route's action must not change for later requests
		if rec.action != "" {
			act = rec.action
		}
		a.DeviceLogin.RecordEntry(r, devicelogin.AuditEntry{Action: act, Session: session, Result: result,
			QuestionSHA256: rec.route.questionSHA, DecisionID: rec.route.decisionID, Source: rec.route.source,
			Set: rec.tools.set, Tools: rec.tools.tools, StepUp: rec.tools.stepUp})
	}
}

// auditAs makes the audit line of this request carry action instead of
// its route's (a variant of the route, such as a terminal Send now).
func auditAs(w http.ResponseWriter, action string) {
	if rec, ok := w.(*statusRecorder); ok {
		rec.action = action
	}
}

// statusRecorder remembers the status a handler answered with.
type statusRecorder struct {
	http.ResponseWriter
	status int
	action string     // set by auditAs
	route  routeAudit // set by noteRoute
	tools  toolsAudit // set by noteTools
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Flush passes a flush on, so event streams work through the recorder.
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code string, err error) {
	writeJSON(w, status, ErrorBody{Error: err.Error(), Code: code})
}

// writeFailure maps aimux errors to statuses and stable codes for clients.
func writeFailure(w http.ResponseWriter, err error) {
	status, code := failureStatus(err)
	writeError(w, status, code, publicError(err))
}

// codedStatus is the status a coded failure (errcode) answers with.
var codedStatus = map[string]int{
	errcode.ToolGatewayNotRunning: http.StatusServiceUnavailable,
	errcode.GatewayBackendDown:    http.StatusServiceUnavailable,
	errcode.SandboxGatewayDown:    http.StatusServiceUnavailable,
	errcode.ProfileUnavailable:    http.StatusConflict,
	errcode.SandboxReplaced:       http.StatusConflict,
	errcode.ConversationLost:      http.StatusConflict,
	errcode.ImageInvalid:          http.StatusBadRequest,
	errcode.AttachmentNotAllowed:  http.StatusForbidden,
	errcode.AttachmentMode:        http.StatusBadRequest,
	errcode.AttachmentExpired:     http.StatusGone,
	errcode.AttachmentNotShared:   http.StatusForbidden,
	errcode.AttachmentBlocked:     http.StatusUnprocessableEntity,
	errcode.AttachmentFailed:      http.StatusConflict,
}

// publicError is what an error body says of err: a coded error's message
// for a person (its cause is for the log), else err.
func publicError(err error) error {
	if e, ok := errcode.Of(err); ok {
		return errors.New(e.Message)
	}
	return err
}

// failureStatus is the status and code writeFailure answers err with;
// anything it does not know is 500 internal.
func failureStatus(err error) (int, string) {
	if e, ok := errcode.Of(err); ok {
		if status, known := codedStatus[e.Code]; known {
			return status, e.Code
		}
	}
	switch {
	case errors.Is(err, acprun.ErrUnknownSession):
		return http.StatusNotFound, "unknown_session"
	case errors.Is(err, acprun.ErrOpenInTerminal):
		return http.StatusConflict, "open_in_terminal"
	case errors.Is(err, acprun.ErrBusy):
		return http.StatusConflict, "busy"
	case errors.Is(err, acprun.ErrInUseElsewhere):
		return http.StatusConflict, "in_use"
	case errors.Is(err, acprun.ErrOwnershipUnknown):
		return http.StatusServiceUnavailable, "ownership_unknown"
	case errors.Is(err, acprun.ErrNotRunning):
		return http.StatusConflict, "not_running"
	case errors.Is(err, acprun.ErrTooManyRuns):
		return http.StatusServiceUnavailable, "too_many_runs"
	case errors.Is(err, ErrNoSuchApproval):
		return http.StatusNotFound, "no_such_approval"
	case errors.Is(err, ErrInvalidOption):
		return http.StatusBadRequest, "invalid_option"
	case errors.Is(err, push.ErrBadDevice):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, errNotAProject):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, ErrNotStarted):
		return http.StatusConflict, "not_started"
	case errors.Is(err, ErrNoTerminal):
		return http.StatusServiceUnavailable, "no_terminal"
	case errors.Is(err, ErrNotAuthorized):
		return http.StatusForbidden, "not_authorized"
	case errors.Is(err, ErrHandoffTimeout):
		return http.StatusGatewayTimeout, "timeout"
	default:
		return http.StatusInternalServerError, "internal"
	}
}

func intParam(r *http.Request, name string, def, max int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return min(n, max), nil
}

// serveContract hands out the API's own OpenAPI document.
func serveContract(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(aimuxapi.RemoteV1)
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	caps := []string{CapSessions}
	if a.Search != nil {
		caps = append(caps, CapSearch)
	}
	if a.Projects != nil && a.Create != nil {
		caps = append(caps, CapNewSessions)
	}
	if a.RegisterDevice != nil && a.UnregisterDevice != nil {
		caps = append(caps, CapPush)
	}
	if a.terminalOn() {
		caps = append(caps, CapTerminalInput)
	}
	if a.DeviceLogin != nil {
		caps = append(caps, CapDeviceLogin)
	}
	if a.Queue != nil {
		caps = append(caps, CapQueue)
	}
	if a.describing() {
		caps = append(caps, CapDescribe)
	}
	if a.terminalOn() {
		caps = append(caps, CapSendNow)
	}
	if a.profilesOn() {
		caps = append(caps, CapProfiles)
	}
	if a.Profiles != nil && a.Tools != nil {
		caps = append(caps, CapTools)
		if a.Pins != nil {
			caps = append(caps, CapToolsApprove)
		}
	}
	h := Health{Status: "ok", Login: LoginFrom(r.Context()), Version: a.Version,
		ACPProtocolVersion: int(acp.ProtocolVersionNumber), Capabilities: caps, OpenOnMac: a.Handoff != nil, LocalOnly: a.LocalOnly}
	if a.DeviceLogin != nil {
		h.Session = a.DeviceLogin.SessionState(r)
	}
	if a.Links != nil && a.Links.JiraBase != "" {
		h.Links = &Links{JiraBase: a.Links.JiraBase, JiraProjects: append([]string{}, a.Links.JiraProjects...)}
	}
	if a.Naming != nil {
		st := a.Naming.Status()
		h.Naming = &NamingHealth{Today: st.Today, Limit: st.Limit, Failing: st.Failing, Reason: st.Reason, Paused: st.Paused}
	}
	if a.ProfileHealth != nil {
		if err := a.ProfileHealth(); err != nil {
			h.ProfileStore = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, h)
}

// openOnMac hands the session to a new iTerm2 tab on the Mac and answers
// once the terminal holds it.
func (a *API) openOnMac(w http.ResponseWriter, r *http.Request) {
	if a.Handoff == nil {
		writeError(w, http.StatusServiceUnavailable, "no_terminal", ErrNoTerminal)
		return
	}
	if err := a.Handoff.Run(r.Context(), r.PathValue("id")); err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, OpenOnMacResult{State: StateOpenInTerminal})
}

func (a *API) listSessions(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r, "limit", 50, 500)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if !checkInstance(w, r.URL.Query().Has("instance"), r.URL.Query().Get("instance")) {
		return
	}
	if a.profileListing(r) {
		writeJSON(w, http.StatusOK, SessionList{Sessions: a.profileSessions(r, limit)})
		return
	}
	automated := r.URL.Query().Get("include_automated") == "1"
	var states *sessionstate.Snapshot
	if a.States != nil {
		snap := a.States.Read()
		states = &snap
	}
	var list []Session
	if states != nil && a.SessionsAt != nil {
		list, err = a.SessionsAt(r.Context(), limit, automated, states.Holders())
	} else {
		list, err = a.Sessions(r.Context(), limit, automated)
	}
	if err != nil {
		writeFailure(w, err)
		return
	}
	if list == nil {
		list = []Session{}
	}
	var places map[string]terminput.MacPlace
	if a.Places != nil {
		places = a.Places(r.Context())
	}
	for i := range list {
		if a.Folder != nil && list[i].Project != "" {
			f := a.Folder(list[i].Project)
			list[i].Folder = &f
		}
		if p, ok := places[list[i].ID]; ok {
			list[i].Mac = &p
		}
		if states != nil {
			st := states.Of(list[i].ID)
			list[i].Activity, list[i].Waiting = st.Activity, st.Waiting
			list[i].Working = st.Held && st.RegistryStatus == "busy"
		}
	}
	out := SessionList{Sessions: list, LastOnMac: a.lastOnMac(r.Context())}
	writeJSON(w, http.StatusOK, out)
	a.want(shownIDs(list, out.LastOnMac, time.Now()))
}

func (a *API) getSession(w http.ResponseWriter, r *http.Request) {
	turns, err := intParam(r, "turns", 20, 200)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	d, err := a.Session(r.Context(), r.PathValue("id"), turns)
	if err != nil {
		writeFailure(w, err)
		return
	}
	if a.Queue != nil {
		if q := a.queueStatus(d.ID); len(q.Items) > 0 {
			d.Queue = &q
		}
	}
	if a.States != nil {
		d.Activity, d.Waiting = detailState(a.States.Read().Facts(d.ID), d.Terminal)
	}
	writeJSON(w, http.StatusOK, d)
	a.want([]string{d.ID})
}

func (a *API) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("q is empty"))
		return
	}
	limit, err := intParam(r, "limit", 20, 100)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if a.Search == nil {
		writeError(w, http.StatusNotFound, "not_supported", errors.New("search is not available"))
		return
	}
	hits, err := a.Search(r.Context(), q, limit)
	if err != nil {
		writeFailure(w, err)
		return
	}
	if hits == nil {
		hits = []SearchHit{}
	}
	writeJSON(w, http.StatusOK, SearchResults{Results: hits})
}

func (a *API) projects(w http.ResponseWriter, r *http.Request) {
	if a.Projects == nil {
		writeJSON(w, http.StatusOK, ProjectList{Projects: []Project{}})
		return
	}
	list, err := a.Projects(r.Context())
	if err != nil {
		writeFailure(w, err)
		return
	}
	if list == nil {
		list = []Project{}
	}
	writeJSON(w, http.StatusOK, ProjectList{Projects: list})
}

// newSession starts a session in one of the recent project folders (never
// an arbitrary path) and sends its first message.
func (a *API) newSession(w http.ResponseWriter, r *http.Request) {
	var req newSessionRequest
	body := &countingReader{r: http.MaxBytesReader(w, r.Body, maxProfileBody)}
	err := json.NewDecoder(body).Decode(&req)
	if err == nil && req.Profile == "" && body.n > maxSessionBody {
		err = &http.MaxBytesError{Limit: maxSessionBody} // without a profile, today's limit
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Errorf("body must be JSON with cwd and text: %w", err))
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("text is empty"))
		return
	}
	if !checkModel(w, req.Model) {
		return
	}
	if req.Profile != "" {
		a.newProfileSession(w, r, req)
		return
	}
	if req.Image != nil || req.Prior != nil || req.Attachment != nil {
		writeError(w, http.StatusBadRequest, "bad_request", errNeedProfile)
		return
	}
	if !a.legacyAllowed(w, r) {
		return
	}
	if a.Create == nil || a.Projects == nil {
		writeError(w, http.StatusNotFound, "not_supported", errors.New("starting sessions is not available"))
		return
	}

	key := createdKey(a.clientOf(r), "", "", "", req.Key, false, false)
	flightKey := ""
	if req.Key != "" {
		flightKey = key
	}
	// Only a new creation is checked against the current projects; a retry
	// of one already made is answered from its key.
	id, err := a.createOnce(r.Context(), flightKey,
		func() (string, bool) {
			id, ok := a.created[key]
			return id, ok && req.Key != ""
		},
		func() (string, error) { return a.createIn(r.Context(), req.Cwd, req.Text) },
		func(id string) {
			if req.Key != "" {
				a.remember(key, id)
			}
		})
	if err != nil {
		writeFailure(w, err)
		return
	}
	turn, err := a.Broker.Start(id, req.Text, req.Key)
	if err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, a.accepted(id, turn))
}

// accepted describes a started turn and where to follow it: the events URL
// starts just before the turn, so a client sees all of it.
func (a *API) accepted(session, turn string) TurnAccepted {
	after := int64(0)
	for _, e := range a.Broker.Events(session, 0) {
		if e.Turn == turn && e.Kind == KindTurnStarted {
			after = e.Seq - 1
			break
		}
	}
	return TurnAccepted{ID: session, Turn: turn, After: after,
		Events: fmt.Sprintf("/v1/sessions/%s/events?after=%d", session, after)}
}

// errNeedProfile refuses an image, prior or attachment outside a profile session.
var errNeedProfile = errors.New("image, prior and attachment need a profile session (POST /v1/sessions with profile)")

// errNotAProject refuses a new session outside the recent project folders.
var errNotAProject = errors.New("cwd must be one of the recent projects from /v1/projects")

// createIn starts a session in cwd if it is one of the recent projects.
func (a *API) createIn(ctx context.Context, cwd, text string) (string, error) {
	projects, err := a.Projects(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range projects {
		if p.Path == cwd {
			return a.Create(ctx, cwd, text)
		}
	}
	return "", errNotAProject
}

func (a *API) sendMessage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text  string `json:"text"`
		Key   string `json:"key"`
		Model string `json:"model"` // optional turn model: sonnet or opus
		// Image and Prior are only read to be refused (errNeedProfile).
		Image *imageInput `json:"image"`
		Prior []string    `json:"prior"`
		// Attachment: a shared session, on the client's own page session only.
		Attachment *attachmentRequest `json:"attachment"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Errorf("body must be JSON with a text field: %w", err))
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("text is empty"))
		return
	}
	if !checkModel(w, req.Model) {
		return
	}
	if req.Image != nil || req.Prior != nil {
		writeError(w, http.StatusBadRequest, "bad_request", errNeedProfile)
		return
	}
	if !checkAttachment(w, req.Attachment) {
		return
	}
	session := r.PathValue("id")
	if a.queueActive(session, false) {
		writeError(w, http.StatusConflict, "busy", errQueueActive)
		return
	}
	client := a.clientOf(r)
	profiled, ok := a.followUpAllowed(w, client, session)
	if !ok {
		return
	}
	done := func(bool) {}
	// A follow-up on a profile session counts like a new question, for every
	// client (a confined one reaches only its own profile sessions).
	if confined(client) || profiled {
		if done, ok = a.reserveTurn(w, client); !ok {
			return
		}
	}
	opt := TurnOptions{Model: req.Model, Caller: client}
	if req.Attachment != nil {
		if m, found := a.profileMeta(session); found && m.Client != client {
			done(false)
			writeError(w, http.StatusNotFound, "not_found", errNotFound) // another client's session, as confinement answers
			return
		}
		if !a.attachmentAllowed(w, r, a.sessionRuns(session)) {
			done(false)
			return
		}
		att, err := a.attach(r.Context(), client, req.Attachment)
		if err != nil {
			done(false)
			a.writeProfileFailure(w, "page", err)
			return
		}
		opt.Attachment, opt.Admitted = att, a.markAttachedFor(session, att)
	}
	if profiled { // a run profile keeps no conversation: carry the page's, as POST /v1/sessions does
		if m, found := a.ProfileSessions.Get(session); found && !a.keepsContext(m.Profile) {
			if m.URL == "" { // no page to group by: the session's own turns
				opt.Earlier = a.sessionEarlier(r.Context(), session)
			} else {
				opt.Prior, opt.Earlier = a.pagePrior(r.Context(), client, m.Profile, newSessionRequest{URL: m.URL, Instance: m.Instance, Text: req.Text})
			}
		}
	}
	turn, err := a.Broker.StartWith(session, req.Text, req.Key, opt)
	done(err == nil)
	if err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, a.accepted(session, turn))
}

// events streams the session's events as server-sent events, starting after
// the Last-Event-ID header if present, else ?after=. ?wait=0 returns one JSON
// page instead.
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	after := int64(0)
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", errors.New("after must be a non-negative integer"))
			return
		}
		after = n
	}
	// A cursor taken from another log (the server restarted since) means
	// nothing here: replay this log from the start.
	paramLog := r.URL.Query().Get("log")
	if paramLog != "" && paramLog != a.Broker.LogID() {
		after = 0
	}
	// On reconnect, EventSource repeats the original URL and adds the last id
	// it received, "<log>.<seq>"; that newer cursor wins. One from an earlier
	// log (the server restarted) restarts the replay from the beginning. A
	// bare "<seq>" belongs to the log named by ?log=, if any.
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		log, seq, scoped := strings.Cut(v, ".")
		if !scoped {
			seq, log = log, paramLog
		}
		if n, err := strconv.ParseInt(seq, 10, 64); err == nil && n >= 0 {
			after = n
			if log != "" && log != a.Broker.LogID() {
				after = 0
			}
		}
	}
	// Queue events are for clients that ask: one before the queue would
	// take an event of no turn for a turn still running.
	withQueue := r.URL.Query().Get("queue") == "1"
	if r.URL.Query().Get("wait") == "0" {
		evs := a.Broker.Events(session, after)
		if !withQueue {
			evs = slices.DeleteFunc(evs, func(e Event) bool { return e.Kind == KindQueue })
		}
		writeJSON(w, http.StatusOK, EventPage{Events: evs, Log: a.Broker.LogID()})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal", errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// A stream ends with its login (logout, revoke, idle or 12 hours); it
	// never counts as use. Without device login, ended is nil and never fires.
	var ended <-chan struct{}
	if s, ok := devicelogin.SessionFrom(r.Context()); ok {
		ended = s.Done()
	}
	ch, stop := a.Broker.Subscribe(session, after)
	defer stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ended:
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case e, open := <-ch:
			if !open {
				return // fell behind; the client reconnects with Last-Event-ID
			}
			if e.Kind == KindQueue && !withQueue {
				continue
			}
			data, _ := json.Marshal(e)
			_, _ = fmt.Fprintf(w, "id: %s.%d\nevent: %s\ndata: %s\n\n", a.Broker.LogID(), e.Seq, e.Kind, data)
			flusher.Flush()
		}
	}
}

func (a *API) cancel(w http.ResponseWriter, r *http.Request) {
	if err := a.Broker.Cancel(r.PathValue("id")); err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, Status{Status: "cancelling"})
}

func (a *API) answer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Option string `json:"option"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Errorf("body must be JSON with an option field: %w", err))
		return
	}
	if err := a.Broker.Answer(r.PathValue("id"), req.Option); err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, Status{Status: "answered"})
}

func (a *API) registerDevice(w http.ResponseWriter, r *http.Request) {
	if a.RegisterDevice == nil || a.UnregisterDevice == nil {
		writeError(w, http.StatusNotFound, "not_supported", errors.New("push notifications are not configured on this server"))
		return
	}
	var req struct {
		Token       string `json:"token"`
		Environment string `json:"environment"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Errorf("body must be JSON with token and environment: %w", err))
		return
	}
	if err := a.RegisterDevice(push.Device{Token: req.Token, Environment: req.Environment, Login: LoginFrom(r.Context())}); err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, Status{Status: "registered"})
}

func (a *API) unregisterDevice(w http.ResponseWriter, r *http.Request) {
	if a.RegisterDevice == nil || a.UnregisterDevice == nil {
		writeError(w, http.StatusNotFound, "not_supported", errors.New("push notifications are not configured on this server"))
		return
	}
	if err := a.UnregisterDevice(r.PathValue("token")); err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, Status{Status: "unregistered"})
}

func (a *API) typed(sessionID string) {
	if a.TerminalTyped != nil {
		a.TerminalTyped(sessionID)
	}
}

func (a *API) terminalOn() bool { return a.TerminalEnabled && a.TerminalInput != nil }

// errTerminalDriver is what a client sees of a driver failure: its text
// (osascript stderr, JXA exceptions) goes to the server's log only.
var errTerminalDriver = errors.New("the terminal driver failed")

// maxTerminalBody caps a terminal message or key request.
const maxTerminalBody = 64 << 10

// terminalMessages are the client-facing messages per terminput code.
// Clients never see err.Error(): terminput wraps driver text into some
// coded errors.
var terminalMessages = map[string]struct {
	status int
	msg    string
}{
	"disabled":           {http.StatusForbidden, "terminal input is off on the Mac"},
	"bad_text":           {http.StatusBadRequest, "the text holds control characters, or starts with ! or / (bash mode, slash commands)"},
	"not_in_terminal":    {http.StatusConflict, "the session is not open in a terminal"},
	"not_claude":         {http.StatusConflict, "the terminal is not running this session's Claude Code"},
	"mac_in_use":         {http.StatusConflict, "you're using this session on your Mac"},
	"no_terminal_driver": {http.StatusConflict, "no terminal driver reaches this session (iTerm2 only)"},
	"automation_denied":  {http.StatusConflict, "macOS denied aimux Automation access to the terminal"},
	"not_at_input":       {http.StatusConflict, "Claude Code is not at an empty input box"},
	"not_submitted":      {http.StatusConflict, "the message is in the input box but was not sent; the screen changed, a prompt may be showing"},
	"box_not_cleared":    {http.StatusConflict, "the text in the input box on the Mac could not be cleared; nothing was sent"},
	"draft_in_box":       {http.StatusConflict, "a draft you left in the input box on the Mac is kept (keep_drafts); nothing was sent"},
	"box_has_unsent":     {http.StatusConflict, "Your earlier message is still in the box on your Mac; Retry it, or clear the box"},
	"unsent_unconfirmed": {http.StatusConflict, "Your message may still be in the box on your Mac, but aimux can't confirm it's yours. Send or clear it at the Mac."},
	"busy":               {http.StatusConflict, "Claude is working in this session; try again when it finishes"},
	"no_prompt":          {http.StatusConflict, "no permission prompt is showing"},
	"prompt_changed":     {http.StatusConflict, "a different permission prompt is showing"},
}

// writeTerminalFailure answers a terminput error with its code's fixed
// message; anything else (a driver failure) is a 500 with a fixed message,
// its detail written to log.
func writeTerminalFailure(w http.ResponseWriter, err error, log io.Writer) {
	code := terminput.Code(err)
	if m, ok := terminalMessages[code]; ok {
		writeJSON(w, m.status, ErrorBody{Error: m.msg, Code: code})
		return
	}
	if log != nil {
		_, _ = fmt.Fprintf(log, "terminal input: %q\n", err.Error())
	}
	writeError(w, http.StatusInternalServerError, "internal", errTerminalDriver)
}

// terminalError answers a failed terminal attempt: a session the server
// does not know is a 404, not "not in a terminal". The attempt is never
// retried here: a retry could type the text twice.
func (a *API) terminalError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, terminput.ErrNotInTerminal) && a.Session != nil {
		if _, derr := a.Session(r.Context(), r.PathValue("id"), 1); errors.Is(derr, acprun.ErrUnknownSession) {
			writeFailure(w, derr)
			return
		}
	}
	writeTerminalFailure(w, err, a.Log)
}

// errQueueActive answers a direct message while the session's queue is
// sending: it would join the queue's turn, or jump ahead of its items.
var errQueueActive = errors.New("messages are queued for this session; add this one to the queue")

// queueActive reports whether session's chat queue has an item in flight,
// or is running with items waiting: the dispatcher may type at any moment.
// For Send now (now) only an item being typed counts: a message mid-turn
// may join the turn the queue's item started, and jumps ahead of the rest.
func (a *API) queueActive(session string, now bool) bool {
	if a.Queue == nil {
		return false
	}
	if now {
		return a.Queue.Typing(session) // as Send now from the queue refuses (chatqueue.ErrBusy)
	}
	q := a.Queue.Get(session)
	for _, it := range q.Items {
		if it.State != chatqueue.StateWaiting || q.State == chatqueue.QueueRunning {
			return true
		}
	}
	return false
}

// terminalMessage types text into the session's terminal pane.
func (a *API) terminalMessage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text    string `json:"text"`
		Key     string `json:"key"`
		Replace bool   `json:"replace"` // clear the input box's text first
		Now     bool   `json:"now"`     // Send now: also while Claude works
	}
	if err := decodeStrict(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Errorf("body must be JSON with a text field, at most 64 KiB: %w", err))
		return
	}
	if !a.terminalOn() {
		writeTerminalFailure(w, terminput.ErrDisabled, a.Log)
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("text is empty"))
		return
	}
	if req.Now && req.Replace {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("give at most one of now and replace"))
		return
	}
	if req.Now {
		auditAs(w, devicelogin.ActionTerminalSendNow)
	}
	if a.queueActive(r.PathValue("id"), req.Now) {
		writeError(w, http.StatusConflict, "busy", errQueueActive)
		return
	}
	send := a.TerminalInput.Send
	switch {
	case req.Replace:
		send = a.TerminalInput.SendReplacing
	case req.Now:
		send = a.TerminalInput.SendNow
	}
	forget := func() {}
	if req.Now {
		forget = a.noteSentNow(r.PathValue("id"), req.Text) // before typing: a read right after Enter knows it
	}
	if err := send(r.Context(), r.PathValue("id"), req.Text, req.Key); err != nil {
		forget()
		a.terminalError(w, r, err)
		return
	}
	a.typed(r.PathValue("id"))
	writeJSON(w, http.StatusAccepted, Status{Status: "typed"})
}

// noteSentNow tells the dispatcher a Send now is about to be typed
// (QueueSentNow); the answer forgets it again after a failed send.
func (a *API) noteSentNow(session, text string) (forget func()) {
	if a.QueueSentNow == nil {
		return func() {}
	}
	return a.QueueSentNow(session, text)
}

// terminalKey presses one option of the permission prompt promptId.
func (a *API) terminalKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PromptID string `json:"promptId"`
		Option   string `json:"option"`
		Key      string `json:"key"`
	}
	if err := decodeStrict(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Errorf("body must be JSON with promptId and option: %w", err))
		return
	}
	if !a.terminalOn() {
		writeTerminalFailure(w, terminput.ErrDisabled, a.Log)
		return
	}
	if req.PromptID == "" || req.Option == "" {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("promptId and option are required"))
		return
	}
	if err := a.TerminalInput.Press(r.Context(), r.PathValue("id"), req.PromptID, terminput.Key(req.Option), req.Key); err != nil {
		a.terminalError(w, r, err)
		return
	}
	a.typed(r.PathValue("id"))
	writeJSON(w, http.StatusAccepted, Status{Status: "typed"})
}

// decodeStrict reads a terminal request body: at most maxTerminalBody, and
// only the fields the contract lists.
func decodeStrict(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTerminalBody))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// detailState is a detail's activity and waiting: the service's facts plus
// the terminal screen, which the detail reads and the list does not. Only a
// screen that shows working counts: a status with terminal input off or a
// failed read says false without reading.
func detailState(f sessionstate.Facts, term *TerminalStatus) (sessionstate.Activity, *waiting.Waiting) {
	if term != nil && term.Working {
		f.Screen = sessionstate.ScreenWorking
	}
	st := sessionstate.Decide(f)
	return st.Activity, st.Waiting
}
