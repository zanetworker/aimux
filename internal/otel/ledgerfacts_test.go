package otel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	collectorlogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"

	"github.com/zanetworker/aimux/internal/ledger"
)

// The attributes of real Claude Code events, with tool details on: everything after the first block of each is
// content or identity, and none of it may reach the ledger.
func toolResultAttrs() map[string]any {
	return map[string]any{
		"session.id": "0b61f1d5-full-session-id", "prompt.id": "c0ffee00-prompt", "tool_use_id": "toolu_01ABC", "tool_name": "Bash",
		"duration_ms": "4212", "success": "false", "error_type": "ShellError", "agent_id": "a5cc4826e23", "request_id": "req_011XYZ",
		"tool_input": `{"command":"cat /SECRET/path"}`, "tool_parameters": `{"bash_command":"cat /SECRET/path"}`, "error": "SECRET stderr text",
		"user.email": "SECRET@example.com", "user.account_uuid": "SECRET-account", "organization.id": "SECRET-org", "prompt": "SECRET prompt",
	}
}

func TestToolFactsLine(t *testing.T) {
	line, ok := ToolFactsLine(toolResultAttrs())
	want := ledger.Line{Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported, Session: "0b61f1d5-full-session-id",
		Call: "toolu_01ABC", EventID: "toolu_01ABC:tool_result", Agent: "a5cc4826e23", PromptID: "c0ffee00-prompt", ToolName: "Bash",
		DurationMs: 4212, Outcome: ledger.OutcomeError, ErrorType: "ShellError"}
	if !ok || !reflect.DeepEqual(line, want) {
		t.Fatalf("line %+v ok %v\nwant %+v", line, ok, want)
	}
	raw, _ := json.Marshal(line)
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("content in the line: %s", raw)
	}
	// A success as a number and a boolean; an MCP tool's name is left to the proxy's record.
	ok2, _ := ToolFactsLine(map[string]any{"session.id": "s", "tool_use_id": "t", "tool_name": "mcp_tool", "duration_ms": int64(12), "success": true})
	if ok2.Outcome != ledger.OutcomeOK || ok2.DurationMs != 12 || ok2.ToolName != "" || ok2.ErrorType != "" {
		t.Errorf("%+v", ok2)
	}
	// What is not an id or a name is not written: a sentence as an id drops the line, a sentence as a class reads "other".
	for name, attrs := range map[string]map[string]any{
		"no call id":       {"session.id": "s"},
		"no session":       {"tool_use_id": "t"},
		"a sentence as id": {"session.id": "s", "tool_use_id": "rm -rf / and more"},
	} {
		if _, ok := ToolFactsLine(attrs); ok {
			t.Errorf("%s: a line was made", name)
		}
	}
	odd, _ := ToolFactsLine(map[string]any{"session.id": "s", "tool_use_id": "t", "success": "false", "error_type": "could not read /SECRET/file", "duration_ms": "-5", "prompt.id": "two words"})
	if odd.ErrorType != "other" || odd.DurationMs != 0 || odd.PromptID != "" || odd.Outcome != ledger.OutcomeError {
		t.Errorf("%+v", odd)
	}
	// A duration nobody could mean is not known, rather than a figure that swamps every sum.
	if huge, _ := ToolFactsLine(map[string]any{"session.id": "s", "tool_use_id": "t", "duration_ms": "9000000000000000"}); huge.DurationMs != 0 {
		t.Errorf("duration %d", huge.DurationMs)
	}
	if week, _ := ToolFactsLine(map[string]any{"session.id": "s", "tool_use_id": "t", "duration_ms": "604800000"}); week.DurationMs != 604800000 {
		t.Errorf("a week: %d", week.DurationMs)
	}
	// An event that does not say whether it succeeded says nothing of the outcome.
	if silent, _ := ToolFactsLine(map[string]any{"session.id": "s", "tool_use_id": "t"}); silent.Outcome != "" {
		t.Errorf("outcome %q from an event that gave none", silent.Outcome)
	}
}

func TestAgentKindLine(t *testing.T) {
	want := ledger.Line{Kind: ledger.KindAgent, Learned: ledger.LearnedReported, Session: "s1", Agent: "a1", AgentType: "general-purpose"}
	for name, attrs := range map[string]map[string]any{
		"api_request":        {"session.id": "s1", "agent_id": "a1", "agent.name": "general-purpose", "model": "claude-haiku-5-5", "user.email": "SECRET@example.com"},
		"subagent_completed": {"session.id": "s1", "agent_id": "a1", "agent_type": "general-purpose"},
	} {
		if line, ok := AgentKindLine(attrs); !ok || !reflect.DeepEqual(line, want) {
			t.Errorf("%s: %+v %v", name, line, ok)
		}
	}
	nested, _ := AgentKindLine(map[string]any{"session.id": "s1", "agent_id": "a2", "agent_type": "Explore", "parent_agent_id": "a1"})
	if nested.AgentParent != "a1" || nested.AgentType != "Explore" {
		t.Errorf("%+v", nested)
	}
	for name, attrs := range map[string]map[string]any{
		"the main conversation": {"session.id": "s1", "agent.name": "general-purpose"},
		"no kind":               {"session.id": "s1", "agent_id": "a1"},
		"no session":            {"agent_id": "a1", "agent_type": "Explore"},
	} {
		if _, ok := AgentKindLine(attrs); ok {
			t.Errorf("%s: a line was made", name)
		}
	}
	if odd, _ := AgentKindLine(map[string]any{"session.id": "s1", "agent_id": "a1", "agent_type": "a kind with spaces"}); odd.AgentType != "other" {
		t.Errorf("kind %q", odd.AgentType)
	}
}

func logRecord(event string, at time.Time, attrs map[string]any) *logspb.LogRecord {
	lr := &logspb.LogRecord{TimeUnixNano: uint64(at.UnixNano()), EventName: "claude_code." + event} //nolint:gosec // G115: a time
	for k, v := range attrs {
		value := &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: fmt.Sprint(v)}}
		lr.Attributes = append(lr.Attributes, &commonpb.KeyValue{Key: k, Value: value})
	}
	return lr
}

func postLogs(t *testing.T, port int, records ...*logspb.LogRecord) {
	t.Helper()
	body, err := proto.Marshal(&collectorlogspb.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}}}}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/v1/logs", port), "application/x-protobuf", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/logs: %d", resp.StatusCode)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func receiverHealth(t *testing.T, port int) ReceiverHealth {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var h ReceiverHealth
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// Events sent to a real receiver end as lines in a real ledger file: each fact once, none of the content, and
// the spans it stores are what a receiver with no ledger stores.
func TestReceiver_WritesWhatTheHarnessKnows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	writer, err := ledger.OpenWriter(dir, "collector")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	events := []*logspb.LogRecord{
		logRecord("user_prompt", now, map[string]any{"session.id": "0b61f1d5-full-session-id", "prompt.id": "c0ffee00-prompt", "prompt": "SECRET prompt"}),
		logRecord("api_request", now.Add(time.Millisecond), map[string]any{"session.id": "0b61f1d5-full-session-id", "model": "claude-opus-5-5", "user.email": "SECRET@example.com"}),
		logRecord("api_request", now.Add(2*time.Millisecond), map[string]any{"session.id": "0b61f1d5-full-session-id", "agent_id": "a5cc4826e23", "agent.name": "general-purpose"}),
		logRecord("tool_result", now.Add(3*time.Millisecond), toolResultAttrs()),
		logRecord("tool_result", now.Add(4*time.Millisecond), map[string]any{"session.id": "0b61f1d5-full-session-id", "tool_name": "Read", "success": "true"}), // no call id
		logRecord("subagent_completed", now.Add(5*time.Millisecond), map[string]any{"session.id": "0b61f1d5-full-session-id", "agent_id": "a5cc4826e23", "agent_type": "general-purpose"}),
	}
	withLedger, plain := NewSpanStore(), NewSpanStore()
	port, plainPort := freePort(t), freePort(t)
	receiver := NewReceiver(withLedger, port)
	receiver.SetLedger(writer)
	other := NewReceiver(plain, plainPort)
	for _, r := range []*Receiver{receiver, other} {
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		defer r.Stop()
	}
	time.Sleep(50 * time.Millisecond)
	// The same events twice, as a harness that retries a delivery sends them.
	for range 2 {
		postLogs(t, port, events...)
	}
	postLogs(t, plainPort, events...)
	postLogs(t, plainPort, events...)

	if h := receiverHealth(t, port); h.LedgerSeq != 2 || h.LedgerFailed != 0 || h.LedgerRefused != 2 || h.LedgerOff {
		t.Errorf("health %+v, want two lines and the event with no call id refused both times", h)
	}
	if h := receiverHealth(t, plainPort); h.LedgerSeq != 0 || h.LedgerOff {
		t.Errorf("a receiver with no ledger says %+v of one", h)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	lines, _, err := ledger.ReadDir(dir)
	if err != nil || len(lines) != 2 {
		t.Fatalf("lines %+v err %v, want the subagent's kind and the tool call's facts, each once", lines, err)
	}
	if a := lines[0]; a.Kind != ledger.KindAgent || a.Agent != "a5cc4826e23" || a.AgentType != "general-purpose" || a.Learned != ledger.LearnedReported || a.Writer != "collector" {
		t.Errorf("agent line %+v", a)
	}
	// A line is stamped with when the harness says the event happened, not when it arrived.
	if got := lines[1].At; got.Sub(now.Add(3*time.Millisecond)).Abs() > time.Millisecond {
		t.Errorf("the tool line is stamped %s, the event happened at %s", got, now.Add(3*time.Millisecond))
	}
	if tl := lines[1]; tl.Kind != ledger.KindToolCall || !tl.Secondary || tl.Call != "toolu_01ABC" || tl.DurationMs != 4212 || tl.ErrorType != "ShellError" || tl.PromptID != "c0ffee00-prompt" {
		t.Errorf("tool line %+v", tl)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "collector.jsonl")) //nolint:gosec // G304: the test's temp folder
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("content reached the ledger:\n%s", raw)
	}
	// What is stored for the TUI is untouched by the ledger.
	a, b := withLedger.GetSpans("0b61f1d5-full-session-id"), plain.GetSpans("0b61f1d5-full-session-id")
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("spans: %d with a ledger, %d without", len(a), len(b))
	}
	for i := range a {
		if a[i].Name != b[i].Name || !reflect.DeepEqual(a[i].Attrs, b[i].Attrs) {
			t.Errorf("span %d differs: %+v\n%+v", i, a[i], b[i])
		}
	}

	// A ledger that could not be opened: health says off, and events are still stored.
	off := NewReceiver(NewSpanStore(), freePort(t))
	off.SetLedger(nil)
	if err := off.Start(); err != nil {
		t.Fatal(err)
	}
	defer off.Stop()
	time.Sleep(50 * time.Millisecond)
	postLogs(t, off.Port(), events...)
	if h := receiverHealth(t, off.Port()); !h.LedgerOff || h.LedgerSeq != 0 {
		t.Errorf("health %+v, want off", h)
	}
}
