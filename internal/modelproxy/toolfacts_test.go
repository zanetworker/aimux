package modelproxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/ledger"
)

// The shapes below are the ones captured from Claude Code (docs/superpowers/specs/2026-11-27-tool-call-evidence.md,
// fifth run): roles, kinds of block, ids and the failed flag.
const (
	asksThree     = `[{"type":"text","text":"SECRET-ANSWER"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"SECRET-COMMAND"}},{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"/SECRET/PATH"}},{"type":"tool_use","id":"toolu_3","name":"mcp__slack__search_messages","input":{"q":"SECRET-QUERY"}}]`
	threeResults  = `[{"type":"tool_result","tool_use_id":"toolu_3","is_error":true,"content":"SECRET-ERROR"},{"type":"tool_result","tool_use_id":"toolu_1","content":"SECRET-OUTPUT"},{"type":"tool_result","tool_use_id":"toolu_2","content":[{"type":"text","text":"SECRET-FILE"}]}]`
	systemAfter   = `[{"type":"text","text":"SECRET-REMINDER"},{"type":"tool_addition","name":"x"}]`
	reminderAfter = `[{"type":"text","text":"SECRET-REMINDER"}]`
)

func returnsOf(messages ...conversationMessage) []ToolReturn { return toolReturnsOf(messages) }

// The tool calls that just finished are the results that come after the last answer in the request, wherever they
// sit and in whatever order, each named by the ask in that answer.
func TestToolReturnsOf(t *testing.T) {
	prompt := conversation("user", `"SECRET-PROMPT"`)
	want := []ToolReturn{{CallID: "toolu_3", Name: "mcp__slack__search_messages", Failed: true}, {CallID: "toolu_1", Name: "Bash"}, {CallID: "toolu_2", Name: "Read"}}

	// One message with all three, in another order than asked, and a system message after it.
	got := returnsOf(prompt, conversation("assistant", asksThree), conversation("user", threeResults), conversation("system", systemAfter))
	if !slices.Equal(got, want) {
		t.Errorf("one message: %+v", got)
	}
	// Split over separate messages, with a reminder of the harness's own after them.
	got = returnsOf(prompt, conversation("assistant", asksThree),
		conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_3","is_error":true,"content":"x"}]`),
		conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_1","content":"x"},{"type":"tool_result","tool_use_id":"toolu_2","content":"x"}]`),
		conversation("user", reminderAfter))
	if !slices.Equal(got, want) {
		t.Errorf("split over messages: %+v", got)
	}
	// A resumed session: old results sit before the last answer and are not new.
	got = returnsOf(prompt, conversation("assistant", asksThree), conversation("user", threeResults),
		conversation("assistant", `[{"type":"text","text":"done"}]`), conversation("user", `"next"`))
	if len(got) != 0 {
		t.Errorf("old results taken as new: %+v", got)
	}
	// A result whose ask is not in the last answer (a compaction removed it) keeps its id and has no name.
	got = returnsOf(prompt, conversation("assistant", `[{"type":"text","text":"summary"}]`), conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_9","content":"x"}]`))
	if !slices.Equal(got, []ToolReturn{{CallID: "toolu_9"}}) {
		t.Errorf("a result with no ask: %+v", got)
	}
	// Nothing to read is nothing returned: no answer yet, plain text, content that is not blocks, an empty list.
	for name, messages := range map[string][]conversationMessage{
		"no answer yet": {prompt}, "nothing": nil, "text after the answer": {prompt, conversation("assistant", `"hi"`), conversation("user", `"again"`)},
		"not blocks": {prompt, conversation("assistant", asksThree), conversation("user", `{"type":"tool_result"}`)},
	} {
		if got := toolReturnsOf(messages); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// The same result twice in one request is one call.
	got = returnsOf(prompt, conversation("assistant", asksThree), conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_1","content":"x"}]`),
		conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_1","content":"x"}]`))
	if len(got) != 1 {
		t.Errorf("a repeated result: %+v", got)
	}
}

// postMessages sends a whole conversation as session, with headers, to the Anthropic engine of p.
func postMessages(t *testing.T, p twoEngines, session string, headers map[string]string, messages ...conversationMessage) {
	t.Helper()
	id, _ := json.Marshal(map[string]string{"session_id": session})
	raw, _ := json.Marshal(map[string]any{"model": "claude-sonnet-5-5", "messages": messages, "metadata": map[string]string{"user_id": string(id)}})
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(string(raw)))
	req.Header.Set("Authorization", callersLogin)
	req.Header.Set("User-Agent", "claude-cli/2.1.332 (external, cli)")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res := httptest.NewRecorder()
	p.handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
}

func linesOfKind(lines []ledger.Line, kind ledger.Kind) []ledger.Line {
	var out []ledger.Line
	for _, l := range lines {
		if l.Kind == kind {
			out = append(out, l)
		}
	}
	return out
}

// A session through the proxy leaves a session line, an agent line for each subagent, and one tool-call line per
// finished tool call, tied to the session and the agent, with nothing of what the tools were given or gave back.
func TestLedger_ToolCallsSessionsAndAgents(t *testing.T) {
	p := newTwoEngines(t)
	const session = "0b61f1d5-tools"
	prompt := conversation("user", `"SECRET-PROMPT"`)
	postMessages(t, p, session, nil, prompt)
	postMessages(t, p, session, nil, prompt, conversation("assistant", asksThree), conversation("user", threeResults), conversation("system", systemAfter))
	// The compaction request repeats the last results after the last answer: nothing is written again.
	postMessages(t, p, session, nil, prompt, conversation("assistant", asksThree), conversation("user", threeResults), conversation("user", reminderAfter))
	// A subagent, started by another subagent, runs one tool.
	sub := map[string]string{agentHeader: "a896f9254ffc40f16", parentAgentHeader: "a1c3e3502875a7fa9"}
	postMessages(t, p, session, sub, prompt)
	postMessages(t, p, session, sub, prompt, conversation("assistant", `[{"type":"tool_use","id":"toolu_7","name":"Bash","input":{}}]`),
		conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_7","content":"x"}]`))

	lines := p.allLines(t)
	sessions, agents, tools, calls := linesOfKind(lines, ledger.KindSession), linesOfKind(lines, ledger.KindAgent), linesOfKind(lines, ledger.KindToolCall), linesOfKind(lines, ledger.KindModelCall)
	if len(sessions) != 1 || sessions[0].Session != session || sessions[0].Harness != "claude-code" || sessions[0].HarnessVersion != "2.1.332" || sessions[0].Learned != ledger.LearnedSeen {
		t.Fatalf("session lines: %+v", sessions)
	}
	if len(agents) != 1 || agents[0].Agent != "a896f9254ffc40f16" || agents[0].AgentParent != "a1c3e3502875a7fa9" || agents[0].Session != session {
		t.Fatalf("agent lines: %+v", agents)
	}
	if len(tools) != 4 {
		t.Fatalf("%d tool-call lines, want 4: %+v", len(tools), tools)
	}
	byID := map[string]ledger.Line{}
	for _, l := range tools {
		byID[l.Call] = l
		if l.Session != session || l.Learned != ledger.LearnedSeen || l.Secondary || l.EventID != l.Call+":returned" || l.Turn == "" || l.At.IsZero() {
			t.Errorf("a tool-call line: %+v", l)
		}
	}
	if l := byID["toolu_3"]; l.ToolServer != "slack" || l.ToolName != "search_messages" || l.Outcome != ledger.OutcomeError || l.Agent != ledger.AgentRoot {
		t.Errorf("the failed MCP call: %+v", l)
	}
	if l := byID["toolu_1"]; l.ToolName != "Bash" || l.ToolServer != "" || l.Outcome != ledger.OutcomeOK || l.Agent != ledger.AgentRoot {
		t.Errorf("the shell call: %+v", l)
	}
	if l := byID["toolu_7"]; l.Agent != "a896f9254ffc40f16" || l.ToolName != "Bash" {
		t.Errorf("the subagent's call: %+v", l)
	}
	// The main conversation's model calls name the root agent; a subagent's name the subagent. All were seen.
	for _, l := range calls {
		want := ledger.AgentRoot
		if l.Role == RoleSubagent {
			want = "a896f9254ffc40f16"
		}
		if l.Agent != want || l.Learned != ledger.LearnedSeen {
			t.Errorf("a model call: role %s agent %q learned %q", l.Role, l.Agent, l.Learned)
		}
	}
	// Counted, each tool call is one.
	if n := len(linesOfKind(ledger.Count(lines).Lines, ledger.KindToolCall)); n != 4 {
		t.Errorf("counted %d tool calls, want 4", n)
	}
	// Nothing a tool was given or gave back, and no prompt or answer, is in the file.
	raw, err := os.ReadFile(filepath.Join(p.dir, LedgerName(StablePort)+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("content reached the ledger:\n%s", raw)
	}
	// What was sent upstream is what was received: reading the request changed nothing in it.
	for _, seen := range p.anthropic() {
		if !strings.Contains(string(seen.Body), "SECRET-PROMPT") {
			t.Fatal("the request body was changed on its way upstream")
		}
	}
}

// A tool block that is not what it should be writes nothing of that value.
func TestLedger_ToolBlocksThatAreNotWhatTheyShouldBe(t *testing.T) {
	p := newTwoEngines(t)
	prompt := conversation("user", `"hi"`)
	postMessages(t, p, "0b61f1d5-hostile", nil, prompt,
		conversation("assistant", `[{"type":"tool_use","id":"toolu_ok","name":"a name with spaces","input":{}},{"type":"tool_use","id":"this is a sentence, not an id","name":"Bash","input":{}},{"type":"tool_use","id":"toolu_b","name":"mcp__sk-SECRETKEY value__run","input":{}}]`),
		conversation("user", `[{"type":"tool_result","tool_use_id":"toolu_ok","content":"x"},{"type":"tool_result","tool_use_id":"this is a sentence, not an id","content":"x"},{"type":"tool_result","tool_use_id":"toolu_b","content":"x"},{"type":"tool_result","content":"no id at all"}]`))
	tools := linesOfKind(p.lines(t), ledger.KindToolCall)
	if len(tools) != 2 {
		t.Fatalf("%d lines, want the two with real ids: %+v", len(tools), tools)
	}
	for _, l := range tools {
		if l.Call == "toolu_ok" && l.ToolName != "other" {
			t.Errorf("a name that is not a name: %q", l.ToolName)
		}
		if l.Call == "toolu_b" && (l.ToolServer != "other" || l.ToolName != "run") {
			t.Errorf("a server that is not a name: %q %q", l.ToolServer, l.ToolName)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(p.dir, LedgerName(StablePort)+".jsonl"))
	if strings.Contains(string(raw), "sentence") || strings.Contains(string(raw), "SECRETKEY") || strings.Contains(string(raw), "spaces") {
		t.Fatalf("a value that is not an id or a name reached the ledger:\n%s", raw)
	}
}

// A proxy that restarted knows what its file already holds: it does not write a session, an agent or a returned
// tool call a second time.
func TestLedger_RestartDoesNotWriteTheSameAgain(t *testing.T) {
	p := newTwoEngines(t)
	const session = "0b61f1d5-restart"
	prompt := conversation("user", `"hi"`)
	history := []conversationMessage{prompt, conversation("assistant", asksThree), conversation("user", threeResults)}
	postMessages(t, p, session, nil, history...)
	before := p.allLines(t)

	// The same file, a new proxy over it, seeded as serve seeds it.
	_ = p.writer.Close()
	writer, err := ledger.OpenWriter(p.dir, LedgerName(StablePort))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	upstream, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write(anthropicFixture(t, "stream.sse"))
	})
	engine, err := WithAnthropic(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	backend, log := newFakeBackend(t)
	again := twoEngines{ledgerProxy{NewHandler(backend, testKey, WithLedger(writer, before...), engine), p.dir, writer}, nil, log}
	postMessages(t, again, session, nil, append(history, conversation("user", reminderAfter))...)

	after := again.allLines(t)
	if s, tl := len(linesOfKind(after, ledger.KindSession)), len(linesOfKind(after, ledger.KindToolCall)); s != 1 || tl != 3 {
		t.Fatalf("after a restart: %d session lines and %d tool-call lines, want 1 and 3", s, tl)
	}
}

// A model call's line names the tool calls its answer asked for, whether it reasoned, and the upstream's own id
// for the request: what ties a tool call to the model call behind it, and shows one that never came back.
func TestLedger_ModelCallNamesItsAsks(t *testing.T) {
	// Anthropic: read from the answer as it is forwarded.
	upstream, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sseType)
		w.Header().Set("request-id", "req_011ABC")
		_, _ = w.Write([]byte(askingStream))
	})
	engine, err := WithAnthropic(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	backend, log := newFakeBackend(t)
	dir := filepath.Join(t.TempDir(), "ledger")
	writer, err := ledger.OpenWriter(dir, LedgerName(StablePort))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	p := twoEngines{ledgerProxy{NewHandler(backend, testKey, WithLedger(writer), engine), dir, writer}, nil, log}
	postMessages(t, p, "0b61f1d5-asks", nil, conversation("user", `"hi"`))
	calls := linesOfKind(p.allLines(t), ledger.KindModelCall)
	if len(calls) != 1 || !slices.Equal(calls[0].Asks, []string{"toolu_01A", "toolu_01B"}) || calls[0].Reasoned == nil || !*calls[0].Reasoned || calls[0].Request != "req_011ABC" {
		t.Fatalf("the Anthropic call: %+v", calls)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, LedgerName(StablePort)+".jsonl")) //nolint:gosec // a file this test wrote, in its own temp folder
	if strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), "not an id") {
		t.Fatalf("content reached the ledger:\n%s", raw)
	}

	// Codex: the proxy forms the answer itself, and names the same ids it hands the harness. Whether it reasoned
	// is not shown there, so the line says nothing of it.
	codex := newLedgerProxy(t)
	paused := sessionPost(t, codex.handler, "codex:"+defaultModel, `{"session_id":"session-parallel"}`, conversation("user", `"session-parallel"`))
	var want []string
	for _, block := range paused.Content {
		if block.Type == "tool_use" {
			want = append(want, block.ID)
		}
	}
	calls = linesOfKind(codex.allLines(t), ledger.KindModelCall)
	if len(want) != 2 || len(calls) != 1 || !slices.Equal(calls[0].Asks, want) || calls[0].Reasoned != nil || calls[0].Request != "" {
		t.Fatalf("the Codex call: asks %v, want %v; reasoned %v", calls[0].Asks, want, calls[0].Reasoned)
	}
}
