// Package errcode gives the errors clients act on a stable code and a
// message written for a person. The code travels end to end (remote API
// error bodies and turn_error events, the Wingman relay's error events);
// clients match on the code and show the message, never parse the text.
package errcode

import "errors"

// The stable codes. Remote API clients match on them.
const (
	ToolGatewayNotRunning = "tool_gateway_not_running" // the sandbox tool gateway worker is not running
	GatewayBackendDown    = "gateway_backend_down"     // the worker runs but did not take the turn's lease
	ImageInvalid          = "image_invalid"            // a question's image is refused
	ProfileUnavailable    = "profile_unavailable"      // the turn's profile does not resolve or compile
	SandboxGatewayDown    = "sandbox_gateway_down"     // the OpenShell gateway is not reachable
	SandboxReplaced       = "sandbox_replaced"         // the profile's sandbox was recreated outside aimux
	ConversationLost      = "conversation_lost"        // a page conversation was lost and the turn did not carry its page
	RunPlannerFailed      = "run_planner_failed"       // research-with-work: the workspace stage failed
	PlannerOutputInvalid  = "planner_output_invalid"   // research-with-work: the planner did not return its plan
	RunReaderFailed       = "run_reader_failed"        // research-with-work: the web stage failed
	RunWriterFailed       = "run_writer_failed"        // research-with-work: writing the answer failed
	ServerPortInUse       = "server_port_in_use"       // a managed server's port is taken by a process aimux did not start
	ServerCrashLoop       = "server_crash_loop"        // a managed server crashed 5 times in 5 minutes and is not restarted
	// A question with a session attached (sessioncontext).
	AttachmentNotAllowed = "attachment_not_allowed" // this client may not attach sessions
	AttachmentMode       = "attachment_mode"        // a session can only be attached in Page
	AttachmentExpired    = "attachment_expired"     // the reference is unknown, expired or another client's
	AttachmentNotShared  = "attachment_not_shared"  // the session is no longer shared or eligible
	AttachmentBlocked    = "attachment_blocked"     // its context holds what looks like a credential, or the scan failed
	AttachmentFailed     = "attachment_failed"      // its context could not be read
)

var messages = map[string]string{
	ToolGatewayNotRunning: "Workspace needs the tool gateway: run aimux mcp proxy gateway install",
	GatewayBackendDown:    "The tool gateway did not take this turn's tools: check aimux mcp proxy gateway status",
	ImageInvalid:          "The image cannot be used: paste a PNG, JPEG, WebP or GIF of at most 1.5 MiB",
	ProfileUnavailable:    "This mode's profile could not be loaded: run aimux profile check",
	SandboxGatewayDown:    "The OpenShell gateway is not reachable: check it with openshell -g local status",
	ConversationLost:      "The earlier conversation on this page was lost: ask again from the page to start a new one",
	SandboxReplaced:       "This mode's sandbox was recreated outside aimux, so nothing is sent into it: delete it with openshell -g local sandbox delete aimux-<profile> and aimux creates it again",
	RunPlannerFailed:      "Looking in your workspace failed, so nothing was searched: try again, or ask in Workspace mode",
	PlannerOutputInvalid:  "The workspace step did not return a usable plan, so nothing was searched: try again or rephrase",
	RunReaderFailed:       "Searching the web failed: try again, or ask in Web mode",
	RunWriterFailed:       "Writing the answer failed after the lookups: try again",
	ServerPortInUse:       "A server's port is in use by a process aimux did not start: check aimux servers status",
	ServerCrashLoop:       "A server keeps crashing and is no longer restarted: check aimux servers status, then aimux servers restart",
	AttachmentNotAllowed:  "This client may not attach sessions",
	AttachmentMode:        "A question with a session attached runs in Page only: switch to Page or remove the session",
	AttachmentExpired:     "The session reference expired: pick the session again",
	AttachmentNotShared:   "That session is no longer shared: share it with aimux sessions share, or pick another",
	AttachmentBlocked:     "That session's recent turns look like they hold a credential, so nothing was sent: pick another session",
	AttachmentFailed:      "That session's context could not be read: pick another session",
}

// Message is code's message for a person; "" for an unknown code.
func Message(code string) string { return messages[code] }

// Error is an error with a stable Code and a Message for a person; Err is
// the cause, kept for logs.
type Error struct {
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return e.Message
	}
	return e.Message + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// Wrap gives cause the code and the code's message.
func Wrap(code string, cause error) *Error {
	return &Error{Code: code, Message: Message(code), Err: cause}
}

// Of is the coded error in err's chain, if any.
func Of(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}
