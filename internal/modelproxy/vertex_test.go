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
