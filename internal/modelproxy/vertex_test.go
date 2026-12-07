package modelproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

const (
	googleToken   = "not-a-token-the-macs-google-login" // #nosec G101 -- a stand-in for tests
	vertexProject = "my-corp-ai-123"
	refusedBeta   = "advisor-tool-2026-03-01"
)

// vertexProxy is a proxy with the Anthropic engine on and a Vertex engine "corp" whose Google origin is a
// stand-in: it refuses the beta refusedBeta as Vertex did on 2026-12-05, and otherwise answers with a stream.
type vertexProxy struct {
	twoEngines
	google func() []seenRequest
}

func newVertexProxy(t *testing.T, token func(context.Context) (string, error)) vertexProxy {
	t.Helper()
	answer := anthropicFixture(t, "stream.sse")
	google, seenGoogle := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "claude-none-1") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Publisher Model was not found.","status":"NOT_FOUND"}}`))
			return
		}
		if strings.Contains(r.Header.Get("Anthropic-Beta"), refusedBeta) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) ` + "`" + refusedBeta + "`" + ` for the ` + "`anthropic-beta`" + ` header. Please consult our documentation at platform.claude.com/docs/en/api/beta-headers or try again without the header."}}`))
			return
		}
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write(answer)
	})
	anthropic, seenAnthropic := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write(answer)
	})
	backend, codexLog := newFakeBackend(t)
	dir := filepath.Join(t.TempDir(), "ledger")
	writer, err := ledger.OpenWriter(dir, LedgerName(StablePort))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	second, err := WithAnthropic(anthropic.URL)
	if err != nil {
		t.Fatal(err)
	}
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(backend, testKey, WithLedger(writer), second, vertex)
	return vertexProxy{twoEngines{ledgerProxy{handler, dir, writer}, seenAnthropic, codexLog}, seenGoogle}
}

func macToken(context.Context) (string, error) { return googleToken, nil }

// sendVertex sends a Messages request naming model, with the proxy key and the caller's own login beside it.
func (p vertexProxy) sendVertex(t *testing.T, path, body string, beta string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+path, strings.NewReader(body))
	req.Header.Set("Authorization", callersLogin)
	req.Header.Set("Anthropic-Version", "2023-06-01")
	req.Header.Set("Cookie", "c=1")
	req.Header.Set("Accept-Encoding", "gzip")
	if beta != "" {
		req.Header.Set("Anthropic-Beta", beta)
	}
	res := httptest.NewRecorder()
	p.handler.ServeHTTP(res, req)
	return res
}

const vertexRequest = `{"model":"corp:claude-opus-5-5","stream":true,"metadata":{"user_id":"{\"session_id\":\"0b61f1d5-vertex\"}"},"messages":[{"role":"user","content":"hello"}]}`

// A model named corp:<model> goes to Vertex as Vertex wants it: the model in the path of the configured project
// and location, out of the body, anthropic_version in the body, and the Mac's Google login as the only
// credential. The caller's login, cookies and the proxy key never leave; the answer streams back and the call is
// recorded under the engine's name.
func TestVertex_RequestAsVertexWantsIt(t *testing.T) {
	p := newVertexProxy(t, macToken)
	res := p.sendVertex(t, "/v1/messages?beta=true", vertexRequest, "claude-code-20250219,interleaved-thinking-2025-05-14")
	if res.Code != http.StatusOK || res.Body.String() != string(anthropicFixture(t, "stream.sse")) {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
	seen := p.google()
	if len(seen) != 1 || len(p.anthropic()) != 0 || p.codexStarted() {
		t.Fatalf("Google got %d, Anthropic %d, Codex started %v", len(seen), len(p.anthropic()), p.codexStarted())
	}
	sent := seen[0]
	if want := "/v1/projects/" + vertexProject + "/locations/global/publishers/anthropic/models/claude-opus-5-5:streamRawPredict"; sent.Path != want || sent.Query != "" {
		t.Errorf("path %s?%s, want %s", sent.Path, sent.Query, want)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(sent.Body, &body); err != nil {
		t.Fatal(err)
	}
	if _, has := body["model"]; has || string(body["anthropic_version"]) != `"vertex-2023-10-16"` || string(body["stream"]) != "true" || body["messages"] == nil {
		t.Errorf("body %s", sent.Body)
	}
	if sent.Header.Get("Authorization") != "Bearer "+googleToken || sent.Header.Get("Anthropic-Beta") != "claude-code-20250219,interleaved-thinking-2025-05-14" {
		t.Errorf("authorization set %v, beta %q", sent.Header.Get("Authorization") == "Bearer "+googleToken, sent.Header.Get("Anthropic-Beta"))
	}
	// Asked for an answer it can read: a compressed error could hide the token from the check, or a refusal from
	// the retry.
	if got := sent.Header.Get("Accept-Encoding"); got != "identity" {
		t.Errorf("Accept-Encoding %q", got)
	}
	for _, mustNot := range []string{"Cookie", "X-Api-Key", "Anthropic-Version"} {
		if sent.Header.Get(mustNot) != "" {
			t.Errorf("Google was sent %s", mustNot)
		}
	}
	for name, values := range sent.Header {
		if joined := strings.Join(values, " "); strings.Contains(joined, testKey) || strings.Contains(joined, "the-callers-login") {
			t.Errorf("Google was sent the proxy key or the caller's login in %s", name)
		}
	}
	lines := p.lines(t)
	if len(lines) != 1 || lines[0].Engine != "corp" || lines[0].RequestModel != "corp:claude-opus-5-5" || lines[0].Session != "0b61f1d5-vertex" || lines[0].Outcome != ledger.OutcomeOK {
		t.Errorf("ledger = %+v", lines)
	}
}

// A request that does not stream goes to rawPredict.
func TestVertex_NotStreamedGoesToRawPredict(t *testing.T) {
	p := newVertexProxy(t, macToken)
	p.sendVertex(t, "/v1/messages", strings.Replace(vertexRequest, `"stream":true`, `"stream":false`, 1), "")
	if seen := p.google(); len(seen) != 1 || !strings.HasSuffix(seen[0].Path, "/models/claude-opus-5-5:rawPredict") {
		t.Errorf("seen %+v", seen)
	}
}

// Vertex is paid for by the owner's Google project: a caller with only its own Claude login is refused, and
// nothing reaches Google.
func TestVertex_NeedsTheProxyKey(t *testing.T) {
	p := newVertexProxy(t, macToken)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(vertexRequest))
	req.Header.Set("Authorization", callersLogin)
	res := httptest.NewRecorder()
	p.handler.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized || len(p.google()) != 0 {
		t.Errorf("HTTP %d, Google got %d", res.Code, len(p.google()))
	}
}

// count_tokens is answered here, as an estimate: it is never a call to Vertex.
func TestVertex_CountTokensAnsweredHere(t *testing.T) {
	p := newVertexProxy(t, macToken)
	res := p.sendVertex(t, "/v1/messages/count_tokens", vertexRequest, "")
	var got map[string]int
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &got) != nil || got["input_tokens"] < 1 || len(p.google()) != 0 {
		t.Errorf("HTTP %d %s, Google got %d", res.Code, res.Body, len(p.google()))
	}
}

// A beta Vertex refuses is dropped, the request sent again once without it, and remembered: the next request
// leaves it out from the start. The session gets the answer, not the refusal.
func TestVertex_RefusedBetaDroppedAndRemembered(t *testing.T) {
	p := newVertexProxy(t, macToken)
	beta := "claude-code-20250219," + refusedBeta + ",effort-2025-11-24"
	if res := p.sendVertex(t, "/v1/messages", vertexRequest, beta); res.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
	if res := p.sendVertex(t, "/v1/messages", vertexRequest, beta); res.Code != http.StatusOK {
		t.Fatalf("second: HTTP %d: %s", res.Code, res.Body)
	}
	seen := p.google()
	if len(seen) != 3 {
		t.Fatalf("Google got %d requests, want 3 (refused, again without it, then without it from the start)", len(seen))
	}
	for i, s := range seen[1:] {
		if got := s.Header.Get("Anthropic-Beta"); got != "claude-code-20250219,effort-2025-11-24" {
			t.Errorf("request %d beta %q", i+2, got)
		}
	}
}

// A refusal that is not about a beta reaches the session as it came, and is not retried.
func TestVertex_OtherRefusalsPassedOn(t *testing.T) {
	p := newVertexProxy(t, macToken)
	res := p.sendVertex(t, "/v1/messages", strings.Replace(vertexRequest, "corp:claude-opus-5-5", "corp:claude-none-1", 1), refusedBeta)
	if res.Code != http.StatusNotFound || !strings.Contains(res.Body.String(), "not found") || len(p.google()) != 1 {
		t.Errorf("HTTP %d %s, Google got %d", res.Code, res.Body, len(p.google()))
	}
}

// Without the Mac's Google login nothing is sent, and the session is told what to run.
func TestVertex_NoGoogleLogin(t *testing.T) {
	p := newVertexProxy(t, func(context.Context) (string, error) {
		return "", errors.New("could not find default credentials at /Users/x/.config/gcloud/adc.json")
	})
	res := p.sendVertex(t, "/v1/messages", vertexRequest, "")
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), "gcloud auth application-default login") ||
		strings.Contains(res.Body.String(), "/Users/x") || len(p.google()) != 0 {
		t.Errorf("HTTP %d: %s; Google got %d", res.Code, res.Body, len(p.google()))
	}
}

// A model that is not one path segment never reaches Google.
func TestVertex_ModelMustBeOneSegment(t *testing.T) {
	p := newVertexProxy(t, macToken)
	for _, model := range []string{"corp:../x", "corp:a/b", "corp:a?b", "corp:A B", "corp:claude-opus-5-5@x", "corp:"} {
		res := p.sendVertex(t, "/v1/messages", strings.Replace(vertexRequest, "corp:claude-opus-5-5", model, 1), "")
		if res.Code != http.StatusBadRequest {
			t.Errorf("%s: HTTP %d", model, res.Code)
		}
	}
	if len(p.google()) != 0 {
		t.Errorf("Google got %d", len(p.google()))
	}
	// A version is one segment too.
	p.sendVertex(t, "/v1/messages", strings.Replace(vertexRequest, "corp:claude-opus-5-5", "corp:claude-opus-5-5@20261001", 1), "")
	if seen := p.google(); len(seen) != 1 || !strings.HasSuffix(seen[0].Path, "/models/claude-opus-5-5@20261001:streamRawPredict") {
		t.Errorf("seen %+v", seen)
	}
}

// The answer reaches the session as it streams, not when it ends.
func TestVertex_StreamsAsItComes(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-opus-5-5\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"))
		w.(http.Flusher).Flush()
		<-release
		_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	t.Cleanup(google.Close)
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	backend, _ := newFakeBackend(t)
	second, _ := WithAnthropic(google.URL)
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken})
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(NewHandler(backend, testKey, second, vertex))
	t.Cleanup(proxy.Close)
	req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/k/"+testKey+"/v1/messages", strings.NewReader(vertexRequest))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	first := make(chan string, 1)
	go func() {
		buf := make([]byte, 512)
		n, _ := resp.Body.Read(buf)
		first <- string(buf[:n])
	}()
	select {
	case got := <-first:
		if !strings.Contains(got, "message_start") {
			t.Errorf("first read %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first event did not arrive before the answer ended")
	}
	once.Do(func() { close(release) })
}

// The engine's name and settings are checked when the proxy starts.
func TestWithVertex_RefusesBadSettings(t *testing.T) {
	for _, c := range []struct{ name, project, location string }{
		{"codex", vertexProject, "global"}, {"anthropic", vertexProject, "global"}, {"Corp", vertexProject, "global"},
		{"corp", "My_Project", "global"}, {"corp", "", "global"}, {"corp", vertexProject, ""}, {"corp", vertexProject, "Global!"},
	} {
		if _, err := WithVertex(c.name, c.project, c.location, VertexLogin{Token: macToken}); err == nil {
			t.Errorf("WithVertex(%q, %q, %q) = nil error", c.name, c.project, c.location)
		}
	}
	for _, location := range []string{"global", "us", "eu", "us-east5"} {
		if _, err := WithVertex("corp", vertexProject, location, VertexLogin{Token: macToken}); err != nil {
			t.Errorf("%s: %v", location, err)
		}
	}
}

// The Google host follows the location: global, a multi-region, or a region.
func TestVertexOrigin(t *testing.T) {
	for location, want := range map[string]string{
		"global": "https://aiplatform.googleapis.com", "us": "https://aiplatform.us.rep.googleapis.com",
		"eu": "https://aiplatform.eu.rep.googleapis.com", "us-east5": "https://us-east5-aiplatform.googleapis.com",
	} {
		if got := vertexOrigin(location); got != want {
			t.Errorf("%s: %s", location, got)
		}
	}
}

// The keyless answer says what kind each engine is, beside its name and in the same order, so a name that now
// means another kind of engine in the config file is not taken for this one.
func TestLiveness_EngineTypes(t *testing.T) {
	backend := NewCodexBackend(CodexOptions{Command: t.TempDir() + "/codex", Stderr: io.Discard})
	t.Cleanup(backend.Close)
	second, _ := WithAnthropic(AnthropicUpstream)
	named, _ := WithMessagesUpstream("enmaas", "https://gw.example", gatewayKey, "")
	vertex, _ := WithVertex("corp", vertexProject, "global", VertexLogin{Token: macToken})
	res := httptest.NewRecorder()
	NewHandler(backend, testKey, second, named, vertex).ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var live Liveness
	if err := json.Unmarshal(res.Body.Bytes(), &live); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"codex": EngineTypeCodex, "anthropic": EngineTypeMessages, "enmaas": EngineTypeMessages, "corp": EngineTypeVertex}
	if len(live.Engines) != 4 || len(live.EngineTypes) != len(live.Engines) {
		t.Fatalf("engines %q, types %q", live.Engines, live.EngineTypes)
	}
	for i, name := range live.Engines {
		if live.EngineTypes[i] != want[name] {
			t.Errorf("%s is %q, want %q", name, live.EngineTypes[i], want[name])
		}
	}
	// A Vertex engine also says where it sends, as a digest: a name now pointed elsewhere is not this one.
	targets := map[string]string{"corp": EngineTarget(vertexProject, "global")}
	if len(live.EngineTargets) != len(live.Engines) {
		t.Fatalf("targets %q", live.EngineTargets)
	}
	for i, name := range live.Engines {
		if live.EngineTargets[i] != targets[name] {
			t.Errorf("%s target %q", name, live.EngineTargets[i])
		}
	}
	if strings.Contains(res.Body.String(), vertexProject) {
		t.Error("the keyless answer names the project")
	}
}

// A stream Vertex ends before its last event reaches the session as a broken connection, not a whole answer.
func TestVertex_StreamCutShort(t *testing.T) {
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-opus-5-5\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"))
	}))
	t.Cleanup(google.Close)
	backend, _ := newFakeBackend(t)
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken})
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(NewHandler(backend, testKey, vertex))
	t.Cleanup(proxy.Close)
	resp, err := http.Post(proxy.URL+"/k/"+testKey+"/v1/messages", "application/json", strings.NewReader(vertexRequest))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("the session read a cut answer as a whole one")
	}
}

// When Vertex refuses the Mac's Google login (401 or 403), the login is forgotten, so the request after the owner
// logs in again, as the refusal tells them to, uses the new login and not the one the proxy started with. Any
// other answer keeps it.
func TestVertex_ARefusedLoginIsForgotten(t *testing.T) {
	for _, c := range []struct {
		status int
		forgot int
	}{{http.StatusForbidden, 1}, {http.StatusUnauthorized, 1}, {http.StatusOK, 0}, {http.StatusTooManyRequests, 0}} {
		google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c.status != http.StatusOK {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(`{"error":{"message":"refused","status":"PERMISSION_DENIED"}}`))
				return
			}
			w.Header().Set("Content-Type", sseType)
			_, _ = w.Write(anthropicFixture(t, "stream.sse"))
		}))
		forgot := 0
		backend, _ := newFakeBackend(t)
		vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken, Forget: func(refused string) {
			if refused == googleToken { // the token this request was sent with
				forgot++
			}
		}})
		if err != nil {
			t.Fatal(err)
		}
		proxy := httptest.NewServer(NewHandler(backend, testKey, vertex))
		req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/k/"+testKey+"/v1/messages", strings.NewReader(vertexRequest))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		proxy.Close()
		google.Close()
		if forgot != c.forgot {
			t.Errorf("Vertex answered %d: the login was forgotten %d times, want %d", c.status, forgot, c.forgot)
		}
	}
}

// A login that is slow is told as slow, so the session retries instead of logging in again; a missing one is
// told to log in.
func TestVertex_ASlowLoginIsNotAMissingOne(t *testing.T) {
	for _, c := range []struct {
		err      error
		status   int
		says     string
		notSaies string
	}{
		{fmt.Errorf("waited: %w", ErrVertexLoginSlow), http.StatusGatewayTimeout, "did not answer in time", "gcloud auth"},
		{errors.New("no login"), http.StatusBadGateway, "gcloud auth application-default login", "in time"},
	} {
		backend, _ := newFakeBackend(t)
		vertex, err := withVertexAt("corp", vertexProject, "global", "http://127.0.0.1:1", VertexLogin{Token: func(context.Context) (string, error) { return "", c.err }})
		if err != nil {
			t.Fatal(err)
		}
		proxy := httptest.NewServer(NewHandler(backend, testKey, vertex))
		req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/k/"+testKey+"/v1/messages", strings.NewReader(vertexRequest))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		proxy.Close()
		if resp.StatusCode != c.status || !strings.Contains(string(body), c.says) || strings.Contains(string(body), c.notSaies) {
			t.Errorf("%v: %d %s", c.err, resp.StatusCode, body)
		}
	}
}

// A 403 for one model on a login that Vertex just answered for another is the model's, not the login's: the
// login is kept and the session is told the model may not be enabled for the project. A 401, or a 403 on a login
// nothing has been answered with, drops the login and asks for a new one.
func TestVertex_AModelRefusalIsNotALoginRefusal(t *testing.T) {
	refuse := map[string]int{"claude-fable-5-2": http.StatusForbidden, "claude-gone-1": http.StatusUnauthorized}
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for model, status := range refuse {
			if strings.Contains(r.URL.Path, "/models/"+model+":") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"denied","status":"PERMISSION_DENIED"}}`))
				return
			}
		}
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write(anthropicFixture(t, "stream.sse"))
	}))
	t.Cleanup(google.Close)
	forgot := 0
	backend, _ := newFakeBackend(t)
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken, Forget: func(string) { forgot++ }})
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(NewHandler(backend, testKey, vertex))
	t.Cleanup(proxy.Close)
	call := func(model string) (int, string) {
		t.Helper()
		body := strings.Replace(vertexRequest, "corp:claude-opus-5-5", "corp:"+model, 1)
		req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/k/"+testKey+"/v1/messages", strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(got)
	}

	// Nothing answered yet with this login: a 403 cannot be told apart, so the login is dropped and both causes said.
	status, body := call("claude-fable-5-2")
	if status != http.StatusBadGateway || forgot != 1 || !strings.Contains(body, "claude-fable-5-2") || !strings.Contains(body, "Model Garden") || !strings.Contains(body, "gcloud auth application-default login") {
		t.Fatalf("a 403 before any answer: %d, forgot %d, %s", status, forgot, body)
	}
	// Another model answers with the same login.
	if status, body := call("claude-opus-5-5"); status != http.StatusOK {
		t.Fatalf("opus: %d %s", status, body)
	}
	// Now a 403 for Fable is Fable's: the login is kept and the session told to enable the model.
	status, body = call("claude-fable-5-2")
	if status != http.StatusBadGateway || forgot != 1 || !strings.Contains(body, "claude-fable-5-2") || !strings.Contains(body, "Model Garden") || strings.Contains(body, "gcloud auth") {
		t.Fatalf("a 403 for one model after another answered: %d, forgot %d, %s", status, forgot, body)
	}
	// A 403 for a model this login was answered for before is lost access: the login is dropped.
	refuse["claude-opus-5-5"] = http.StatusForbidden
	status, body = call("claude-opus-5-5")
	delete(refuse, "claude-opus-5-5")
	if status != http.StatusBadGateway || forgot != 2 || !strings.Contains(body, "gcloud auth application-default login") {
		t.Fatalf("a 403 for a model the login served before: %d, forgot %d, %s", status, forgot, body)
	}
	// A 401 is the login's whatever answered before.
	status, body = call("claude-gone-1")
	if status != http.StatusBadGateway || forgot != 3 || !strings.Contains(body, "gcloud auth application-default login") {
		t.Fatalf("a 401: %d, forgot %d, %s", status, forgot, body)
	}
}

// Whether a 403 is the model's rests on what each token was answered for: a token that served another model and
// never this one says the model is refused; one that served this very model before says access was lost, which
// is the login's or the project's. A stream on an older token that ends late does not erase a newer token's record.
func TestVertexTarget_WhatATokenServed(t *testing.T) {
	v := &vertexTarget{}
	v.serve("B", "claude-opus-5-5")
	v.serve("A", "claude-sonnet-5-5") // an older token's stream ending after B's answer
	if !v.modelRefused("B", "claude-fable-5-2") {
		t.Error("B served Opus and never Fable: a 403 for Fable is Fable's")
	}
	if v.modelRefused("B", "claude-opus-5-5") {
		t.Error("B served Opus before: a 403 for Opus now is lost access, not the model's")
	}
	if v.modelRefused("C", "claude-fable-5-2") || v.modelRefused("", "claude-fable-5-2") {
		t.Error("a token nothing was answered with says nothing")
	}
	for i := range 20 {
		v.serve(fmt.Sprintf("T%d", i), "claude-opus-5-5")
	}
	v.mu.Lock()
	kept := len(v.served)
	v.mu.Unlock()
	if kept > vertexTokensKept {
		t.Errorf("%d tokens remembered, want at most %d", kept, vertexTokensKept)
	}
}

// One payer per session: a session whose main conversation is on a Vertex engine keeps its side calls and its
// subagents there. A plain model they name stays on Vertex, except a Haiku, which takes the session's own model
// (the owner's choice: no Haiku). The main conversation is never moved: a plain model the owner picks there goes
// where he pointed it, and from then on the session's side calls follow it. Sessions not on Vertex, and calls with
// no session, are as they were.
func TestVertex_OnePayerPerSession(t *testing.T) {
	p := newVertexProxy(t, macToken)
	session := "0b61f1d5-vertex"
	sendAny := func(model string, headers map[string]string, inBody bool, lease *Lease) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"model":"` + model + `","stream":true,"messages":[{"role":"user","content":"hello"}]}`
		if inBody {
			// A conversation's own call offers tools; a title or summary request names the session and offers none.
			tools := `,"tools":[{"name":"Bash","input_schema":{"type":"object"}}]`
			if headers["no-tools"] == "1" {
				tools = ""
				delete(headers, "no-tools")
			}
			body = `{"model":"` + model + `","stream":true,"metadata":{"user_id":"{\"session_id\":\"` + session + `\"}"}` + tools + `,"messages":[{"role":"user","content":"hello"}]}`
		}
		req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages", strings.NewReader(body))
		req.Header.Set("Authorization", callersLogin)
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		if lease != nil {
			req = req.WithContext(context.WithValue(req.Context(), leaseKey{}, *lease))
		}
		res := httptest.NewRecorder()
		p.handler.ServeHTTP(res, req)
		return res
	}
	send := func(model string, headers map[string]string, inBody bool) *httptest.ResponseRecorder {
		t.Helper()
		res := sendAny(model, headers, inBody, nil)
		if res.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", model, res.Code, res.Body)
		}
		return res
	}
	lastGoogle := func() string {
		seen := p.google()
		if len(seen) == 0 {
			return ""
		}
		path := seen[len(seen)-1].Path
		return path[strings.LastIndex(path, "/")+1:]
	}
	google, anthropic := 0, 0
	expect := func(what string, wantGoogle, wantAnthropic int, wantPath string) {
		t.Helper()
		if g, a := len(p.google()), len(p.anthropic()); g != google+wantGoogle || a != anthropic+wantAnthropic {
			t.Fatalf("%s: Google got %d more, Anthropic %d more; want %d and %d", what, g-google, a-anthropic, wantGoogle, wantAnthropic)
		}
		if wantPath != "" && lastGoogle() != wantPath {
			t.Fatalf("%s: sent to Vertex as %s, want %s", what, lastGoogle(), wantPath)
		}
		google, anthropic = len(p.google()), len(p.anthropic())
	}

	send("corp:claude-opus-5-5", nil, true)
	expect("the main conversation on Vertex", 1, 0, "claude-opus-5-5:streamRawPredict")
	send("claude-haiku-5-5", map[string]string{"X-Claude-Code-Session-Id": session}, false)
	expect("a background call on Haiku", 1, 0, "claude-opus-5-5:streamRawPredict")
	send("claude-haiku-5-5", map[string]string{"X-Claude-Code-Agent-Id": "a1"}, true)
	expect("a subagent on Haiku", 1, 0, "claude-opus-5-5:streamRawPredict")
	send("claude-sonnet-5-5", map[string]string{"X-Claude-Code-Agent-Id": "a2"}, true)
	expect("a subagent pinned to Sonnet", 1, 0, "claude-sonnet-5-5:streamRawPredict")
	// A dated pin goes in Vertex's spelling of the same release.
	send("claude-sonnet-5-5-20261001", map[string]string{"X-Claude-Code-Agent-Id": "a4"}, true)
	expect("a subagent pinned to a dated Sonnet", 1, 0, "claude-sonnet-5-5@20261001:streamRawPredict")
	// A title request names the session and offers no tools: it is side work, follows the session to Vertex, and
	// does not change where the session's next calls go.
	send("claude-haiku-5-5", map[string]string{"no-tools": "1"}, true)
	expect("the session's title", 1, 0, "claude-opus-5-5:streamRawPredict")
	send("claude-haiku-5-5", map[string]string{"X-Claude-Code-Agent-Id": "a5"}, true)
	expect("a subagent after the title", 1, 0, "claude-opus-5-5:streamRawPredict")
	// A count is not a model call: it never changes the session's engine.
	countReq := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages/count_tokens", strings.NewReader(`{"model":"claude-opus-5-5","metadata":{"user_id":"{\"session_id\":\"`+session+`\"}"},"tools":[{"name":"Bash"}],"messages":[{"role":"user","content":"hello"}]}`))
	countReq.Header.Set("Authorization", callersLogin)
	p.handler.ServeHTTP(httptest.NewRecorder(), countReq)
	google, anthropic = len(p.google()), len(p.anthropic())
	send("claude-haiku-5-5", map[string]string{"X-Claude-Code-Session-Id": session}, false)
	expect("a background call after a count", 1, 0, "claude-opus-5-5:streamRawPredict")
	// A side call the session would send to Vertex without the proxy key is refused, never sent to Anthropic on
	// the caller's login instead.
	noKey := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-haiku-5-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
	noKey.Header.Set("Authorization", callersLogin)
	noKey.Header.Set("X-Claude-Code-Session-Id", session)
	refused := httptest.NewRecorder()
	p.handler.ServeHTTP(refused, noKey)
	if refused.Code != http.StatusUnauthorized {
		t.Fatalf("a Vertex-bound side call without the proxy key: HTTP %d %s", refused.Code, refused.Body)
	}
	expect("a Vertex-bound side call without the proxy key", 0, 0, "")
	// A main call refused here (a model Vertex cannot be asked for) does not change the session's engine.
	if res := sendAny("corp:not a model", nil, true, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("an invalid Vertex model: HTTP %d", res.Code)
	}
	send("claude-haiku-5-5", map[string]string{"X-Claude-Code-Session-Id": session}, false)
	expect("a background call after a refused main call", 1, 0, "claude-opus-5-5:streamRawPredict")
	// A gateway's slash name is not a Claude model id: it is not moved.
	if res := sendAny("rits/claude-haiku", map[string]string{"X-Claude-Code-Agent-Id": "a6"}, true, nil); res.Code == http.StatusOK {
		t.Fatalf("a slash name was answered: %s", res.Body)
	}
	expect("a slash name", 0, 0, "")
	// A subagent pinned to a Codex model keeps it: only a plain name follows the session.
	if res := sendAny("codex:gpt-6.2-sol", map[string]string{"X-Claude-Code-Agent-Id": "a3"}, true, nil); res.Code != http.StatusOK || !p.codexStarted() {
		t.Fatalf("a subagent pinned to Codex: HTTP %d, Codex answered %v: %s", res.Code, p.codexStarted(), res.Body)
	}
	expect("a subagent pinned to Codex", 0, 0, "")
	// A call from a sandbox is never sent to Vertex, whatever session its lease names: no sandbox spends the
	// project by default.
	sendAny("claude-haiku-5-5", map[string]string{"X-Claude-Code-Session-Id": session}, false, &Lease{Session: session, Sandbox: "aimux-research"})
	expect("a sandbox's call for the same session", 0, 1, "")
	send("claude-haiku-5-5", map[string]string{"X-Claude-Code-Session-Id": "another-session"}, false)
	expect("another session's background call", 0, 1, "")
	send("claude-haiku-5-5", nil, false)
	expect("a call with no session", 0, 1, "")

	// The owner moves the session to a plain Claude model himself: the main call goes there, and the session's
	// side calls follow it.
	send("claude-opus-5-5", nil, true)
	expect("the main conversation moved by the owner", 0, 1, "")
	send("claude-haiku-5-5", map[string]string{"X-Claude-Code-Session-Id": session}, false)
	expect("a background call after the move", 0, 1, "")

	// The ledger says what was asked for and which engine answered.
	var moved int
	for _, l := range p.lines(t) {
		if l.Engine == "corp" && l.RequestModel == "claude-haiku-5-5" {
			moved++
		}
	}
	if moved != 6 {
		t.Errorf("%d Haiku requests recorded as answered by corp, want 6", moved)
	}
}

// The session's payer is known from the moment its main call is sent, not from its ledger line: with the ledger
// off, the side calls of a Vertex session still go to Vertex.
func TestVertex_OnePayerWithTheLedgerOff(t *testing.T) {
	google, seenGoogle := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write(anthropicFixture(t, "stream.sse"))
	})
	anthropic, seenAnthropic := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write(anthropicFixture(t, "stream.sse"))
	})
	backend, _ := newFakeBackend(t)
	second, _ := WithAnthropic(anthropic.URL)
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(backend, testKey, WithLedgerOff(), second, vertex)
	for _, c := range []struct{ body, session string }{
		{`{"model":"corp:claude-opus-5-5","stream":true,"metadata":{"user_id":"{\"session_id\":\"s-off\"}"},"tools":[{"name":"Bash"}],"messages":[{"role":"user","content":"hello"}]}`, ""},
		{`{"model":"claude-haiku-5-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`, "s-off"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages", strings.NewReader(c.body))
		req.Header.Set("Authorization", callersLogin)
		if c.session != "" {
			req.Header.Set("X-Claude-Code-Session-Id", c.session)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("HTTP %d %s", res.Code, res.Body)
		}
	}
	if g, a := len(seenGoogle()), len(seenAnthropic()); g != 2 || a != 0 {
		t.Fatalf("with the ledger off: Google got %d, Anthropic %d; want 2 and 0", g, a)
	}
}

// A Vertex model id is kept for the session up to 128 characters; a longer one is sent as asked but not kept, so
// the table never holds a long string from a request.
func TestVertex_OnePayerKeepsIdsUpTo128(t *testing.T) {
	for _, c := range []struct {
		length int
		kept   bool
	}{{128, true}, {129, false}} {
		p := newVertexProxy(t, macToken)
		id := "claude-" + strings.Repeat("a", c.length-len("claude-"))
		for _, call := range []struct{ model, body string }{
			{"corp:" + id, `,"metadata":{"user_id":"{\"session_id\":\"s-long\"}"},"tools":[{"name":"Bash"}]`},
			{"claude-haiku-5-5", ""},
		} {
			req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages", strings.NewReader(`{"model":"`+call.model+`","stream":true`+call.body+`,"messages":[{"role":"user","content":"hello"}]}`))
			req.Header.Set("Authorization", callersLogin)
			req.Header.Set("X-Claude-Code-Session-Id", "s-long")
			p.handler.ServeHTTP(httptest.NewRecorder(), req)
		}
		if kept := len(p.google()) == 2; kept != c.kept {
			t.Errorf("a %d-character id: the side call went to Vertex %v, want %v", c.length, kept, c.kept)
		}
	}
}

// The keyed health answer says, per Vertex engine, the project and location it sends to and whether the
// proxy's own Google login gives it a token now: what doctor shows, without a model call. The token itself is
// never in the answer, and a login that fails says why.
func TestVertex_HealthSaysWhetherTheLoginWorks(t *testing.T) {
	read := func(t *testing.T, token func(context.Context) (string, error)) (VertexHealth, string) {
		t.Helper()
		p := newVertexProxy(t, token)
		req := httptest.NewRequest(http.MethodGet, "/k/"+testKey+"/health", nil)
		res := httptest.NewRecorder()
		p.handler.ServeHTTP(res, req)
		var health Health
		if err := json.Unmarshal(res.Body.Bytes(), &health); err != nil {
			t.Fatalf("HTTP %d %s", res.Code, res.Body)
		}
		if len(health.Vertex) != 1 {
			t.Fatalf("vertex = %+v", health.Vertex)
		}
		return health.Vertex[0], res.Body.String()
	}
	t.Run("a login that works", func(t *testing.T) {
		got, body := read(t, macToken)
		if got.Engine != "corp" || got.Project != vertexProject || got.Location != "global" || got.Login != VertexLoginOK || got.Error != "" {
			t.Errorf("%+v", got)
		}
		if strings.Contains(body, googleToken) {
			t.Error("the health answer holds the Google token")
		}
	})
	t.Run("no login", func(t *testing.T) {
		got, _ := read(t, func(context.Context) (string, error) {
			return "", errors.New("no Google application-default login: run gcloud auth application-default login")
		})
		if got.Login != VertexLoginFailed || !strings.Contains(got.Error, "gcloud auth application-default login") {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a login that never answers is slow, not failed", func(t *testing.T) {
		got, _ := read(t, func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		})
		if got.Login != VertexLoginSlow || got.Error == "" {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a long reason is cut at 300 bytes", func(t *testing.T) {
		for length, want := range map[int]int{300: 300, 301: 300} {
			got, _ := read(t, func(context.Context) (string, error) { return "", errors.New(strings.Repeat("x", length)) })
			if len(got.Error) != want {
				t.Errorf("a %d-byte reason became %d bytes", length, len(got.Error))
			}
		}
	})
	t.Run("a login the proxy calls slow", func(t *testing.T) {
		got, _ := read(t, func(context.Context) (string, error) { return "", ErrVertexLoginSlow })
		if got.Login != VertexLoginSlow {
			t.Errorf("%+v", got)
		}
	})
}

// The logins of all Vertex engines together get one wait, so a stalled login does not make the health answer
// take a wait per engine.
func TestVertexHealth_OneWaitForAllEngines(t *testing.T) {
	stalled := VertexLogin{Token: func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }}
	upstreams := map[string]*namedUpstream{}
	for _, name := range []string{"a", "b", "c"} {
		upstreams[name] = &namedUpstream{name: name, vertex: &vertexTarget{project: "p", location: "global", login: stalled}}
	}
	upstreams["messages"] = &namedUpstream{name: "messages"} // not Vertex: left out
	start := time.Now()
	got := vertexHealth(context.Background(), upstreams)
	if took := time.Since(start); took > vertexHealthWait+time.Second {
		t.Errorf("took %v for three stalled logins", took)
	}
	if len(got) != 3 || got[0].Engine != "a" || got[2].Engine != "c" {
		t.Errorf("%+v", got)
	}
}

// Requests in flight together each carry a beta Vertex refuses. The first refusal teaches the engine; the others
// come back with the same refusal and must be sent again too, not passed to the session as a 400 because the
// beta was already learned. A refusal of a beta the request did not send, or of something else, is no reason.
func TestVertex_LearnSaysRetryForEveryRequestThatSentTheBeta(t *testing.T) {
	refusal := []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) ` + "`" + refusedBeta + "`" + ` for the ` + "`anthropic-beta`" + ` header. Please consult our documentation."}}`)
	sent := []string{"claude-code-20250219," + refusedBeta}
	var v vertexTarget
	if !v.learn(refusal, sent) {
		t.Fatal("the first refusal: no retry")
	}
	if !v.learn(refusal, sent) {
		t.Error("a request in flight with the same beta: no retry, so the session gets a 400")
	}
	if v.learn(refusal, []string{"claude-code-20250219"}) {
		t.Error("a request that did not send the beta: retried")
	}
	if v.learn([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.1: bad"}}`), sent) {
		t.Error("another refusal: retried")
	}
}

// Only Vertex's own refusal of anthropic-beta values teaches the engine, and only the values that refusal names:
// another 400 that mentions the header and quotes a value the request sent is no reason to drop that value.
func TestVertex_LearnOnlyFromTheBetaRefusal(t *testing.T) {
	sent := []string{"claude-code-20250219," + refusedBeta}
	for name, c := range map[string]struct {
		body  string
		retry bool
	}{
		"the refusal":                      {`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) ` + "`" + refusedBeta + "`" + ` for the ` + "`anthropic-beta`" + ` header. Please consult our documentation."}}`, true},
		"another 400 quoting a sent value": {`{"type":"error","error":{"type":"invalid_request_error","message":"messages.2: the ` + "`" + refusedBeta + "`" + ` feature needs a tool definition; see the ` + "`anthropic-beta`" + ` header docs"}}`, false},
		"the words outside the error":      {`{"note":"Unexpected value(s) ` + "`" + refusedBeta + "`" + ` for the ` + "`anthropic-beta`" + ` header","type":"error","error":{"type":"invalid_request_error","message":"bad"}}`, false},
		"not an invalid request":           {`{"type":"error","error":{"type":"api_error","message":"Unexpected value(s) ` + "`" + refusedBeta + "`" + ` for the ` + "`anthropic-beta`" + ` header."}}`, false},
		"a value named after the header":   {`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) ` + "`other-beta`" + ` for the ` + "`anthropic-beta`" + ` header; ` + "`" + refusedBeta + "`" + ` is fine"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			var v vertexTarget
			if got := v.learn([]byte(c.body), sent); got != c.retry {
				t.Errorf("retry %v, want %v", got, c.retry)
			}
			if learned := len(v.Refused()) > 0; learned != c.retry {
				t.Errorf("learned %v, want %v", v.Refused(), c.retry)
			}
		})
	}
}

// The attempt Vertex refused for a beta, which the proxy sends again without it, is recorded as beta_retried, not
// as a failure: the session got its answer from the next attempt.
func TestVertex_ARetriedBetaRefusalIsNoFailure(t *testing.T) {
	google, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Anthropic-Beta"), refusedBeta) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) ` + "`" + refusedBeta + "`" + ` for the ` + "`anthropic-beta`" + ` header."}}`))
			return
		}
		w.Header().Set("Content-Type", sseType)
		_, _ = w.Write(anthropicFixture(t, "stream.sse"))
	})
	backend, _ := newFakeBackend(t)
	path := filepath.Join(t.TempDir(), "requests.jsonl")
	log, err := OpenRequestLog(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(backend, testKey, WithRequestLog(log), vertex)
	req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages", strings.NewReader(vertexRequest))
	req.Header.Set("Anthropic-Beta", "claude-code-20250219,"+refusedBeta)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("HTTP %d %s", res.Code, res.Body)
	}
	records := readRecords(t, path)
	if len(records) != 2 || records[0]["error"] != "upstream_error" || records[0]["retried"] != true || records[1]["error"] != nil || records[1]["retried"] != nil {
		t.Errorf("records: %v", records)
	}
	// The status and stats summaries count the request as answered, as doctor does.
	if passed, err := ReadPassedOn(path, time.Now().Add(-time.Hour)); err != nil || len(passed) != 1 || passed[0].Failed != 0 {
		t.Errorf("passed on: %+v %v", passed, err)
	}
}

// A request whose retry is refused again (Vertex names one beta at a time) fails: only the first attempt is
// marked as sent again, so the second refusal stays the request's failure.
func TestVertex_ARefusedRetryStaysAFailure(t *testing.T) {
	refuse := func(w http.ResponseWriter, beta string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) ` + "`" + beta + "`" + ` for the ` + "`anthropic-beta`" + ` header."}}`))
	}
	google, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		switch betas := r.Header.Get("Anthropic-Beta"); {
		case strings.Contains(betas, refusedBeta):
			refuse(w, refusedBeta)
		case strings.Contains(betas, "second-beta-2026-01-01"):
			refuse(w, "second-beta-2026-01-01")
		default:
			w.Header().Set("Content-Type", sseType)
			_, _ = w.Write(anthropicFixture(t, "stream.sse"))
		}
	})
	backend, _ := newFakeBackend(t)
	path := filepath.Join(t.TempDir(), "requests.jsonl")
	log, err := OpenRequestLog(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(backend, testKey, WithRequestLog(log), vertex)
	req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages", strings.NewReader(vertexRequest))
	req.Header.Set("Anthropic-Beta", refusedBeta+",second-beta-2026-01-01")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("HTTP %d, want the second refusal", res.Code)
	}
	records := readRecords(t, path)
	if len(records) != 2 || records[0]["retried"] != true || records[1]["retried"] != nil || records[1]["error"] != "upstream_error" {
		t.Errorf("records: %v", records)
	}
}

// A refusal naming a beta the proxy already leaves out is no reason to send the request again: the retry is
// decided on the header this attempt sent, not the one the client asked with. (From a CodeRabbit review of #323.)
func TestVertex_NoRetryForABetaAlreadyLeftOut(t *testing.T) {
	var calls atomic.Int32
	google, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 2 { // the first request's retry, without the beta
			w.Header().Set("Content-Type", sseType)
			_, _ = w.Write(anthropicFixture(t, "stream.sse"))
			return
		}
		// The first attempt, and then any later one: refused, naming the beta whether it was sent or not.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) ` + "`" + refusedBeta + "`" + ` for the ` + "`anthropic-beta`" + ` header."}}`))
	})
	backend, _ := newFakeBackend(t)
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(backend, testKey, vertex)
	send := func() int {
		req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages", strings.NewReader(vertexRequest))
		req.Header.Set("Anthropic-Beta", "claude-code-20250219,"+refusedBeta)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res.Code
	}
	if code := send(); code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("the first request: HTTP %d after %d calls, want 200 after 2", code, calls.Load())
	}
	// The proxy now leaves the beta out. Vertex refusing it anyway is the session's to see, after one call.
	if code := send(); code != http.StatusBadRequest || calls.Load() != 3 {
		t.Errorf("the second request: HTTP %d after %d calls in all, want 400 after 3", code, calls.Load())
	}
}
