package sessionmcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
)

// LedgerReaders is how the two ledger tools read. The caller hands in the functions the commands use
// (`aimux cost`, `aimux timeline`), so a tool answers with what its command prints as JSON and this package
// holds no logic of its own for them. A nil reader leaves its tool out.
type LedgerReaders struct {
	// Usage is the meter: since is a duration such as 24h or 7d, or "all"; by is the grouping; session narrows
	// to one session, by id or the start of one.
	Usage func(since, by, session string) (any, error)
	// Session is one session from the ledger: by is "call" or "agent".
	Session func(session, by string) (any, error)
}

// WithLedger adds get_usage and get_session_timeline over r; it returns s.
func (s *Server) WithLedger(r LedgerReaders) *Server {
	s.ledger = r
	return s
}

const ledgerScope = "It reads the ledger: what the model proxy recorded of sessions that go through it, with what the collector " +
	"learned from their telemetry (a tool call's duration, a subagent's kind). It holds names, ids, " +
	"counts, timings and outcomes, never a prompt, an answer, a command or a file path; for what was said, use get_session. "

func usageTool() mcp.Tool {
	return mcp.NewTool("get_usage",
		mcp.WithDescription("What sessions spent, summed from the ledger, as JSON. Group model calls by session, model, day or role "+
			"(main, subagent, background) for requests and tokens; by tool for tool calls per tool and MCP server with failures and time; "+
			"by subagent for subagent runs by kind and what their tools show they did. "+ledgerScope+
			"Session ids in the answer are the ones get_session, get_session_timeline and continue_session take."),
		mcp.WithString("since", mcp.Description("How far back: a duration such as 90m, 24h or 7d, or all. Default 24h.")),
		mcp.WithString("by", mcp.Description("session (default), model, day, role, tool or subagent.")),
		mcp.WithString("session_id", mcp.Description("Only this session: its id, or the start of it.")),
		mcp.WithNumber("limit", mcp.Description("At most this many rows (the largest) and, by subagent, runs (in order of session and agent); default 200, at most 1000. What was left out is counted in rows_omitted and runs_omitted; the total covers everything.")),
		mcp.WithReadOnlyHintAnnotation(true),
	)
}

func timelineTool() mcp.Tool {
	return mcp.NewTool("get_session_timeline",
		mcp.WithDescription("What happened in one session, from the ledger, as JSON: every model call in order with the tool calls its "+
			"answer asked for (by call), or the session summed per agent as a tree with models, reasoning, tokens, tools and MCP servers "+
			"(by agent). Each agent and call carries its full id. "+ledgerScope),
		mcp.WithString("session_id", mcp.Required(), mcp.Description("The session's id, or the start of it.")),
		mcp.WithString("by", mcp.Description("call (default): every call in order. agent: summed per agent. span: every call with its start and end, for drawing or for measuring what ran at the same time.")),
		mcp.WithNumber("limit", mcp.Description("By call or span: at most this many entries or spans, the latest; default 200, at most 1000. Earlier ones are counted in entries_omitted or spans_omitted; by agent sums the whole session whatever its length.")),
		mcp.WithReadOnlyHintAnnotation(true),
	)
}

// The lists of a report an agent reads are bounded: a long session has thousands of calls, and an answer goes
// into the caller's context whole.
const (
	defaultLedgerLimit = 200
	maxLedgerLimit     = 1000
)

// listsToBound are the report fields that grow with the ledger, and whether the end of the list is the part to
// keep (a session's latest calls) or the start (a meter's largest rows).
var listsToBound = map[string]bool{"entries": true, "spans": true, "rows": false, "runs": false}

// ledgerResult is a report as indented JSON, or the reader's error as the tool's. A list longer than limit is cut
// to it, and the report then says how many items were left out, under "<list>_omitted".
func ledgerResult(report any, err error, limit int) (*mcp.CallToolResult, error) {
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return mcp.NewToolResultError("encode the report: " + err.Error()), nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return mcp.NewToolResultText(string(raw)), nil
	}
	cut := false
	for name, keepEnd := range listsToBound {
		var items []json.RawMessage
		if json.Unmarshal(fields[name], &items) != nil || len(items) <= limit {
			continue
		}
		omitted := len(items) - limit
		if keepEnd {
			items = items[omitted:]
		} else {
			items = items[:limit]
		}
		fields[name], _ = json.Marshal(items)
		fields[name+"_omitted"], _ = json.Marshal(omitted)
		cut = true
	}
	if cut { // only then: re-encoding a map orders its fields by name, unlike the command's output
		if raw, err = json.MarshalIndent(fields, "", "  "); err != nil {
			return mcp.NewToolResultError("encode the report: " + err.Error()), nil
		}
	}
	return mcp.NewToolResultText(string(raw)), nil
}

// listLimit reads the limit argument: defaultLedgerLimit when absent, an error when it is not 1 to maxLedgerLimit.
func listLimit(req mcp.CallToolRequest) (int, *mcp.CallToolResult) {
	limit := req.GetInt("limit", defaultLedgerLimit)
	if limit < 1 || limit > maxLedgerLimit {
		return 0, mcp.NewToolResultError(fmt.Sprintf("limit must be 1 to %d (default %d)", maxLedgerLimit, defaultLedgerLimit))
	}
	return limit, nil
}

func (s *Server) handleUsage(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	since := req.GetString("since", "")
	if since == "" {
		since = "24h"
	}
	limit, bad := listLimit(req)
	if bad != nil {
		return bad, nil
	}
	report, err := s.ledger.Usage(since, req.GetString("by", ""), req.GetString("session_id", ""))
	return ledgerResult(report, err, limit)
}

func (s *Server) handleTimeline(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id := req.GetString("session_id", "")
	if id == "" {
		return mcp.NewToolResultError("session_id is required: a session's id or the start of it (list_sessions gives ids)"), nil
	}
	limit, bad := listLimit(req)
	if bad != nil {
		return bad, nil
	}
	report, err := s.ledger.Session(id, req.GetString("by", ""))
	return ledgerResult(report, err, limit)
}
