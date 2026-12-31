package devicelogin

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Audited actions: one line each for every action that changes something.
const (
	ActionPair            = "pair"
	ActionPairFailed      = "pair_failed"
	ActionLogin           = "login"
	ActionLoginFailed     = "login_failed"
	ActionLogout          = "logout"
	ActionRevoke          = "revoke"
	ActionSend            = "send"
	ActionNewSession      = "new_session"
	ActionCancel          = "cancel"
	ActionApprove         = "approve"
	ActionTerminalMessage = "terminal_message"
	ActionTerminalKey     = "terminal_key"
	// A terminal message with now (the composer's Send now).
	ActionTerminalSendNow = "terminal_send_now"
	// The chat queue's dispatcher: an item sent, a queue paused. Result is
	// a code, never the text or the reason line.
	ActionQueueSend   = "queue_send"
	ActionQueuePaused = "queue_paused"
	// The owner's changes to a queue through the API.
	ActionQueueAdd    = "queue_add"
	ActionQueueEdit   = "queue_edit"
	ActionQueueMove   = "queue_move"
	ActionQueueDelete = "queue_delete"
	ActionQueueResume = "queue_resume"
	// Send now: a queued message sent at once, mid-turn.
	ActionQueueSendNow = "queue_send_now"
	// Session titles, descriptions and pins.
	ActionDescribe = "describe"
	ActionMetaEdit = "meta_edit"
	ActionPin      = "pin"
	ActionUnpin    = "unpin"
	// ActionToolsApprove: tool definitions approved (POST /v1/tools/approve).
	ActionToolsApprove = "tools_approve"
	// ActionHide: a session removed from the lists (Wingman's history delete).
	ActionHide = "hide"
	// ActionOpenOnMac: a session handed from the phone to an iTerm2 tab.
	ActionOpenOnMac = "open_on_mac"
	// ActionRoute: a question routed to a mode (POST /v1/route).
	ActionRoute = "route"
	// ActionRouteLabel: a thumbs up or down on a routed answer (POST /v1/route/label).
	ActionRouteLabel = "route_label"
	// A recurring job started, paused or resumed (POST /v1/jobs/{job}/...).
	ActionJobRun    = "job_run"
	ActionJobPause  = "job_pause"
	ActionJobResume = "job_resume"
)

// AuditEntry is one audit line. Device is the device's name; Session is the
// aimux session acted on, never a login token. No field ever holds message
// text, a code, a challenge, a token or a key.
type AuditEntry struct {
	Time    time.Time `json:"time"`
	Login   string    `json:"login"`
	Device  string    `json:"device"`
	Action  string    `json:"action"`
	Session string    `json:"session,omitempty"`
	Job     string    `json:"job,omitempty"` // the launchd label, on job_* lines
	// Client, Profile, Digest and URLHost are set on lines of local clients
	// (clientscope names): the profile asked for, its digest, and the host
	// of the page's URL, never its path or query.
	Client  string `json:"client,omitempty"`
	Profile string `json:"profile,omitempty"`
	Digest  string `json:"digest,omitempty"`
	URLHost string `json:"urlHost,omitempty"`
	// QuestionSHA256, DecisionID and Source are set on route lines: the
	// SHA-256 of the question (never its text), the decision log's id and
	// where the mode came from.
	QuestionSHA256 string `json:"question_sha256,omitempty"`
	DecisionID     string `json:"decisionId,omitempty"`
	Source         string `json:"source,omitempty"`
	// Set and Tools are set on tools_approve lines: the set and each tool
	// with the pin it was approved at.
	Set   string         `json:"set,omitempty"`
	Tools []ApprovedTool `json:"tools,omitempty"`
	// StepUp is the step-up kind that allowed the action (mac-confirm, or a
	// device kind such as secure-enclave).
	StepUp string `json:"step_up,omitempty"`
	Result string `json:"result"`
	// Count, on a failure line, is how many identical failures it stands
	// for: those left out in the minute since the last such line, plus this.
	Count int `json:"count,omitempty"`
}

// ApprovedTool is one tool of an approval and the pin it was approved at.
type ApprovedTool struct {
	Tool string `json:"tool"`
	Pin  string `json:"pin"`
}

// collapseEvery: identical failures (same login, device, action and result) are
// written at most once in this long.
const collapseEvery = time.Minute

type failureKey struct{ login, device, action, result string }

type failureRun struct {
	written time.Time
	skipped int
}

// Audit writes AuditEntry values as JSON lines. A nil *Audit writes nothing.
type Audit struct {
	w    io.Writer
	now  func() time.Time
	errs io.Writer // told when a line cannot be written; may be nil
	mu   sync.Mutex
	runs map[failureKey]*failureRun // bounded: allowed logins x paired device names x fixed results
}

// NewAudit writes to w (the 0600 ~/.aimux/logs/remote-audit.log), stamping
// lines with now, and reports write failures to errs.
func NewAudit(w io.Writer, now func() time.Time, errs io.Writer) *Audit {
	return &Audit{w: w, now: now, errs: errs, runs: map[failureKey]*failureRun{}}
}

// Write appends e, setting its time. A failure identical to one written
// less than a minute ago is counted instead, and the count goes on the next
// such line.
func (a *Audit) Write(e AuditEntry) {
	if a == nil {
		return
	}
	e.Time = a.now().UTC()
	a.mu.Lock()
	if strings.HasSuffix(e.Action, "_failed") {
		k := failureKey{e.Login, e.Device, e.Action, e.Result}
		run := a.runs[k]
		if run != nil && e.Time.Sub(run.written) < collapseEvery {
			run.skipped++
			a.mu.Unlock()
			return
		}
		if run != nil && run.skipped > 0 {
			e.Count = run.skipped + 1
		}
		a.runs[k] = &failureRun{written: e.Time}
	}
	b, err := json.Marshal(e)
	if err == nil {
		_, err = a.w.Write(append(b, '\n')) // one write per line, so lines never interleave
	}
	a.mu.Unlock()
	if err != nil && a.errs != nil {
		_, _ = fmt.Fprintf(a.errs, "audit log: cannot write a %s line: %v\n", e.Action, err)
	}
}
