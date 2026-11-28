package sessionmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

// ledgerFixture is a small ledger and a Server whose readers are the functions the commands call.
func ledgerFixture(t *testing.T) (*Server, string, time.Time) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ledger")
	w, err := ledger.OpenWriter(dir, "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	at := now.Add(-time.Hour)
	for _, l := range []ledger.Line{
		{Kind: ledger.KindSession, Session: "0b61f1d5-one", Harness: "claude-code", HarnessVersion: "2.1.332", Place: ledger.PlaceHost, At: at},
		{Kind: ledger.KindModelCall, Session: "0b61f1d5-one", Agent: ledger.AgentRoot, Call: "m1", At: at, Engine: "anthropic", ResponseModel: "claude-opus-5-5", InputTokens: 1000, CacheRead: 600, OutputTokens: 100, Outcome: ledger.OutcomeOK, Asks: []string{"t1"}},
		{Kind: ledger.KindToolCall, Session: "0b61f1d5-one", Agent: ledger.AgentRoot, Call: "t1", At: at, ToolName: "search", ToolServer: "slack", Outcome: ledger.OutcomeError},
		{Kind: ledger.KindAgent, Session: "0b61f1d5-one", Agent: "a1", AgentParent: ledger.AgentRoot, AgentType: "Explore", At: at},
		{Kind: ledger.KindModelCall, Session: "0b61f1d5-one", Agent: "a1", Side: true, Call: "m2", At: at, Engine: "codex", ResponseModel: "codex:gpt-6.2-sol", InputTokens: 200, OutputTokens: 20, Outcome: ledger.OutcomeOK},
		{Kind: ledger.KindSession, Session: "0b61f1d5-two", Harness: "claude-code", At: at},
	} {
		w.Write(l)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	s := New(nil).WithLedger(LedgerReaders{
		Usage:   func(since, by, session string) (any, error) { return controller.Usage(dir, since, by, session, now) },
		Session: func(session, by string) (any, error) { return controller.SessionView(dir, session, by) },
	})
	return s, dir, now
}

// asCommand is a report as `aimux ... --json` prints it.
func asCommand(t *testing.T, read func() (any, error)) string {
	t.Helper()
	report, err := read()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// Each tool answers with what its command prints as JSON for the same input.
func TestLedgerTools_AnswerAsTheCommandsDo(t *testing.T) {
	s, dir, now := ledgerFixture(t)
	day := now.Add(-24 * time.Hour)
	for name, tc := range map[string]struct {
		args map[string]any
		want func() (any, error)
	}{
		"default": {nil, func() (any, error) {
			return controller.Meter(dir, controller.MeterOptions{By: controller.MeterBySession, Since: day})
		}},
		"by model": {map[string]any{"by": "model", "since": "all"}, func() (any, error) {
			return controller.Meter(dir, controller.MeterOptions{By: controller.MeterByModel})
		}},
		"by tool": {map[string]any{"by": "tool"}, func() (any, error) {
			return controller.ToolMeter(dir, controller.MeterOptions{By: controller.MeterByTool, Since: day})
		}},
		"by subagent": {map[string]any{"by": "subagent", "session_id": "0b61f1d5-one"}, func() (any, error) {
			return controller.SubagentWork(dir, controller.MeterOptions{By: controller.MeterBySubagent, Since: day, Session: "0b61f1d5-one"})
		}},
	} {
		got, isErr := call(t, s.handleUsage, tc.args)
		if want := asCommand(t, tc.want); isErr || got != want {
			t.Errorf("get_usage %s:\n%s\nwant\n%s", name, got, want)
		}
	}
	got, isErr := call(t, s.handleTimeline, map[string]any{"session_id": "0b61f1d5-one"})
	if want := asCommand(t, func() (any, error) { return controller.Timeline(dir, "0b61f1d5-one") }); isErr || got != want || !strings.Contains(got, `"asked_by": "m1"`) {
		t.Errorf("get_session_timeline:\n%s\nwant\n%s", got, want)
	}
	got, isErr = call(t, s.handleTimeline, map[string]any{"session_id": "0b61f1d5-one", "by": "agent"})
	if want := asCommand(t, func() (any, error) { return controller.SessionProfile(dir, "0b61f1d5-one") }); isErr || got != want || !strings.Contains(got, `"type": "Explore"`) {
		t.Errorf("get_session_timeline by agent:\n%s\nwant\n%s", got, want)
	}
	// Nothing of what a session said can be in the answer: the ledger holds none.
	if strings.Contains(got, "prompt") && !strings.Contains(got, "prompt_id") {
		t.Errorf("the answer mentions a prompt: %s", got)
	}
}

// What cannot be answered says what to send instead.
func TestLedgerTools_ErrorsAnAgentCanActOn(t *testing.T) {
	s, _, _ := ledgerFixture(t)
	for name, tc := range map[string]struct {
		usage bool
		args  map[string]any
		want  []string
	}{
		"no such session":     {false, map[string]any{"session_id": "nope"}, []string{"no such session in the ledger", "nope"}},
		"an ambiguous start":  {false, map[string]any{"session_id": "0b61f1d5"}, []string{"0b61f1d5-one", "0b61f1d5-two", "give more of the id"}},
		"no session id":       {false, nil, []string{"session_id is required", "list_sessions"}},
		"an unknown view":     {false, map[string]any{"session_id": "0b61f1d5-one", "by": "week"}, []string{"choose call, agent or span"}},
		"an unknown grouping": {true, map[string]any{"by": "week"}, []string{"session, model, day, role, tool or subagent"}},
		"an unknown span":     {true, map[string]any{"since": "soon"}, []string{"90m, 24h or 7d, or all"}},
	} {
		h := s.handleTimeline
		if tc.usage {
			h = s.handleUsage
		}
		got, isErr := call(t, h, tc.args)
		if !isErr {
			t.Errorf("%s: not an error: %s", name, got)
		}
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q lacks %q", name, got, want)
			}
		}
	}
}

// The two tools are listed only when their readers are given, and both are marked read-only.
func TestLedgerTools_Registered(t *testing.T) {
	s, _, _ := ledgerFixture(t)
	srv := server.NewMCPServer("test", "0")
	s.Register(srv)
	var names []string
	for name, tool := range srv.ListTools() {
		names = append(names, name)
		if strings.HasPrefix(name, "get_usage") || name == "get_session_timeline" {
			if hint := tool.Tool.Annotations.ReadOnlyHint; hint == nil || !*hint {
				t.Errorf("%s is not marked read-only", name)
			}
		}
	}
	sort.Strings(names)
	if got := strings.Join(names, ","); got != "continue_session,create_virtual_session,get_session,get_session_timeline,get_usage,list_sessions,search_sessions" {
		t.Errorf("tools = %s", got)
	}
}

// A long list is cut to the limit, and the answer says how much was left out: a session's latest calls are kept,
// a meter's largest rows.
func TestLedgerTools_BoundTheirLists(t *testing.T) {
	entries := make([]map[string]int, 450)
	for i := range entries {
		entries[i] = map[string]int{"n": i}
	}
	s := New(nil).WithLedger(LedgerReaders{
		Session: func(string, string) (any, error) { return map[string]any{"version": "v", "entries": entries}, nil },
		Usage: func(string, string, string) (any, error) {
			return map[string]any{"rows": entries, "runs": entries[:3]}, nil
		},
	})
	read := func(h func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) map[string]json.RawMessage {
		text, isErr := call(t, h, args)
		var fields map[string]json.RawMessage
		if isErr || json.Unmarshal([]byte(text), &fields) != nil {
			t.Fatalf("%v: %s", args, text)
		}
		return fields
	}
	var kept []map[string]int
	got := read(s.handleTimeline, map[string]any{"session_id": "x"})
	_ = json.Unmarshal(got["entries"], &kept)
	if len(kept) != 200 || kept[0]["n"] != 250 || kept[199]["n"] != 449 || string(got["entries_omitted"]) != "250" || string(got["version"]) != `"v"` {
		t.Errorf("timeline: %d entries from %v, omitted %s", len(kept), kept[0], got["entries_omitted"])
	}
	got = read(s.handleUsage, map[string]any{"limit": 10})
	_ = json.Unmarshal(got["rows"], &kept)
	if len(kept) != 10 || kept[0]["n"] != 0 || string(got["rows_omitted"]) != "440" || got["runs_omitted"] != nil {
		t.Errorf("usage: %d rows from %v, omitted %s, runs omitted %s", len(kept), kept[0], got["rows_omitted"], got["runs_omitted"])
	}
	if got = read(s.handleTimeline, map[string]any{"session_id": "x", "limit": 1000}); got["entries_omitted"] != nil {
		t.Errorf("under the limit: omitted %s", got["entries_omitted"])
	}
	for _, bad := range []int{0, -1, 1001} {
		if text, isErr := call(t, s.handleTimeline, map[string]any{"session_id": "x", "limit": bad}); !isErr || !strings.Contains(text, "limit must be 1 to 1000") {
			t.Errorf("limit %d: %s", bad, text)
		}
	}
}
