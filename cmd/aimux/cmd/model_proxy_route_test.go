package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func routeRun(t *testing.T, env map[string]string, model string, asJSON bool) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runProxyRoute(context.Background(), func(k string) string { return env[k] }, model, asJSON, &out)
	return out.String(), err
}

func TestProxyRoute_DirectAndElsewhere(t *testing.T) {
	out, err := routeRun(t, nil, "claude-opus-5-5", false)
	if err != nil || out != "direct · anthropic claude-opus-5-5\n" {
		t.Fatalf("%q, %v", out, err)
	}
	out, err = routeRun(t, map[string]string{"ANTHROPIC_BASE_URL": "https://gateway.example.com"}, "", false)
	if err != nil || out != "another gateway\n" {
		t.Fatalf("%q, %v", out, err)
	}
}

func TestProxyRoute_ThroughAProxyThatAnswers(t *testing.T) {
	port := proxyAnswering(t, "codex", "anthropic")
	env := map[string]string{"ANTHROPIC_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d/k/%s", port, envTestKey), "AIMUX_MODEL_PROXY_ENV": "engines"}
	out, err := routeRun(t, env, "codex:gpt-6.2-sol", false)
	if err != nil || out != fmt.Sprintf("proxy :%d ok · codex gpt-6.2-sol\n", port) {
		t.Fatalf("%q, %v", out, err)
	}
	jout, err := routeRun(t, env, "claude-opus-5-5", true)
	if err != nil || strings.Contains(jout, envTestKey) {
		t.Fatalf("%v\n%s", err, jout)
	}
	var doc struct {
		SchemaVersion int  `json:"schema_version"`
		Through       bool `json:"through_proxy"`
		Port          int  `json:"port"`
		Mode, Engine  string
		Proxy         struct {
			State    string   `json:"state"`
			Engines  []string `json:"engines"`
			EngineOn *bool    `json:"engine_on"`
		} `json:"proxy"`
	}
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.SchemaVersion != 1 || !doc.Through || doc.Port != port || doc.Mode != "engines" || doc.Engine != "anthropic" ||
		doc.Proxy.State != "ok" || len(doc.Proxy.Engines) != 2 || doc.Proxy.EngineOn == nil || !*doc.Proxy.EngineOn {
		t.Fatalf("doc = %+v\n%s", doc, jout)
	}
}

// The engine a session is on is off on the proxy: said, and the command does not succeed.
func TestProxyRoute_AnEngineThatIsOff(t *testing.T) {
	port := proxyAnswering(t, "codex")
	env := map[string]string{"ANTHROPIC_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d", port), "AIMUX_MODEL_PROXY_ENV": "engines"}
	out, err := routeRun(t, env, "claude-opus-5-5", false)
	if err == nil || !strings.Contains(out, "the anthropic engine is off") {
		t.Fatalf("%q, %v", out, err)
	}
}

// Nothing answers on the port the shell points at: the line says so, the JSON still comes, and the exit is 1.
func TestProxyRoute_AProxyThatDoesNotAnswer(t *testing.T) {
	env := map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:1", "AIMUX_MODEL_PROXY_ENV": "codex", "ANTHROPIC_MODEL": "codex:gpt-6.2-sol"}
	out, err := routeRun(t, env, "", false)
	if err == nil || out != "proxy :1 DOWN · codex gpt-6.2-sol\n" {
		t.Fatalf("%q, %v", out, err)
	}
	jout, err := routeRun(t, env, "", true)
	if err == nil || !strings.Contains(jout, `"state": "down"`) {
		t.Fatalf("%v\n%s", err, jout)
	}
}

// Something answers on the port and it is not the proxy: said as that, not as nothing there.
func TestProxyRoute_AnotherListenerIsNotAimux(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>hello</html>")) }))
	t.Cleanup(other.Close)
	out, err := routeRun(t, map[string]string{"ANTHROPIC_BASE_URL": other.URL, "AIMUX_MODEL_PROXY_ENV": "engines"}, "claude-opus-5-5", false)
	if err == nil || !strings.Contains(out, "NOT AIMUX") {
		t.Fatalf("%q, %v", out, err)
	}
}

// With --session the route also says what last answered that session, from the ledger, and a shell that cannot
// reach the model named says it will be refused.
func TestProxyRoute_LastAnswerAndRefusal(t *testing.T) {
	port := proxyAnswering(t, "codex", "anthropic")
	dir := filepath.Join(t.TempDir(), "ledger")
	w, err := ledger.OpenWriter(dir, "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	w.Write(ledger.Line{Kind: ledger.KindModelCall, Session: "146917eb-whats-new", Role: "main", Call: "m1", At: time.Now().Add(-time.Minute),
		RequestModel: "claude-opus-5-5", ResponseModel: "codex:gpt-6.2-sol", Engine: "codex", Outcome: ledger.OutcomeOK})
	_ = w.Close()
	run := func(env map[string]string, model, session string, asJSON bool) (string, error) {
		var out bytes.Buffer
		err := runProxyRouteFor(context.Background(), func(k string) string { return env[k] }, routeAsk{model: model, session: session, ledgerDir: dir}, asJSON, &out)
		return out.String(), err
	}
	engines := map[string]string{"ANTHROPIC_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d/k/%s", port, envTestKey), "AIMUX_MODEL_PROXY_ENV": "engines"}
	out, err := run(engines, "claude-opus-5-5", "146917eb", false)
	if err != nil || out != fmt.Sprintf("proxy :%d ok · anthropic claude-opus-5-5 · last answer: codex:gpt-6.2-sol, asked claude-opus-5-5\n", port) {
		t.Fatalf("%q, %v", out, err)
	}
	jout, _ := run(engines, "claude-opus-5-5", "146917eb", true)
	var doc struct {
		Last *controller.ServedLast `json:"last"`
	}
	if json.Unmarshal([]byte(jout), &doc) != nil || doc.Last == nil || doc.Last.Same || doc.Last.Answered != "codex:gpt-6.2-sol" || strings.Contains(jout, envTestKey) {
		t.Fatalf("%s", jout)
	}
	// A session with no call yet, and no session asked: nothing about a last answer.
	for _, session := range []string{"", "ffff0000"} {
		if out, _ := run(engines, "claude-opus-5-5", session, false); strings.Contains(out, "last answer") {
			t.Errorf("session %q: %q", session, out)
		}
	}
	// The key-only shell: the model named will be refused, said in the line, and the command exits 1.
	codexOnly := map[string]string{"ANTHROPIC_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d", port), "AIMUX_MODEL_PROXY_ENV": "codex"}
	out, err = run(codexOnly, "claude-opus-5-5", "", false)
	if err == nil || !strings.Contains(out, "REFUSED claude-opus-5-5") || !strings.Contains(out, "not a plain model") {
		t.Fatalf("%q, %v", out, err)
	}
	if out, err = run(codexOnly, "codex:gpt-6.2-sol", "", false); err != nil || strings.Contains(out, "REFUSED") {
		t.Fatalf("%q, %v", out, err)
	}
}

// A status line hands on the session's window with its route call: it is kept, and the route is said as before.
func TestProxyRoute_KeepsTheWindowReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	run := func(ask routeAsk) string {
		t.Helper()
		ask.windowsPath, ask.now = path, now
		var out bytes.Buffer
		if err := runProxyRouteFor(context.Background(), func(string) string { return "" }, ask, false, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if line := run(routeAsk{model: "claude-opus-5-5[1m]", session: "146917eb-1666", window: 1000000, used: 366000}); !strings.Contains(line, "direct") {
		t.Errorf("line %q", line)
	}
	seen, err := controller.ReadWindows(path)
	if err != nil || seen.Models["claude-opus-5-5[1m]"].Window != 1000000 || seen.Sessions["146917eb-1666"].Used != 366000 {
		t.Fatalf("%+v %v", seen, err)
	}
	// No window, no session or no model: nothing is kept, and a report that cannot be kept does not break the route.
	run(routeAsk{model: "claude-fable-5-2", session: "other"})
	run(routeAsk{model: "claude-fable-5-2", window: 200000})
	run(routeAsk{session: "other", window: 200000})
	run(routeAsk{model: "claude-fable-5-2", session: "other", window: 200000, used: -5})
	if seen, _ = controller.ReadWindows(path); len(seen.Sessions) != 1 || len(seen.Models) != 1 {
		t.Errorf("%+v", seen)
	}
}
