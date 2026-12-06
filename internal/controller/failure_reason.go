package controller

import (
	"fmt"
	"strings"
)

// FailureReason says why a call failed, in a few words, from the facts the ledger holds: its outcome, the HTTP
// status the session was given and the kind of limit it met. A tool call's own class of failure (ShellError) is
// kept as the harness names it. An answered call has none. Every screen that shows a failed call says it this way.
func FailureReason(outcome string, status int, limit, errorType string) string {
	if outcome == "" || outcome == "ok" {
		return ""
	}
	if errorType != "" {
		return errorType
	}
	switch outcome {
	case "upstream_error":
		return statusReason(status, limit)
	case "upstream_unreachable":
		return "engine unreachable"
	case "context_too_long":
		return "context too long"
	case "client_gone":
		return "client hung up"
	case "timeout":
		return "timed out"
	}
	return strings.ReplaceAll(outcome, "_", " ")
}

func statusReason(status int, limit string) string {
	var what string
	switch {
	case status == 429 && limit == "short":
		what = "rate limited (short-term limit)"
	case status == 429 && limit == "plan":
		what = "plan limit reached"
	case status == 429:
		what = "rate limited"
	case status == 529:
		what = "overloaded"
	case status >= 500:
		what = "server error"
	case status == 401:
		what = "login refused"
	case status == 403:
		what = "not allowed"
	case status == 404:
		what = "not found" // a missing model or a wrong address: the status alone does not say which
	case status >= 400:
		what = "request refused"
	default:
		return "upstream error"
	}
	return fmt.Sprintf("%d %s", status, what)
}
