package modelproxy

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An upstream's error body gives two facts worth keeping: its type, and the field of the request it names. The
// message itself never comes out: it can quote the request.
func TestUpstreamErrorFacts(t *testing.T) {
	for name, c := range map[string]struct{ body, kind, at string }{
		"anthropic, a field first": {`{"type":"error","error":{"type":"invalid_request_error","message":"messages.3.content.0: unexpected tool_use_id found in tool_result blocks: toolu_1. Each tool_result block must have a corresponding tool_use block in the previous message."}}`,
			"invalid_request_error", "messages.3.content.0"},
		"anthropic, a field inside": {`{"type":"error","error":{"type":"invalid_request_error","message":"The request is invalid: tools.12.input_schema: JSON schema is invalid"}}`,
			"invalid_request_error", "tools.12.input_schema"},
		"anthropic, no field":   {`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "overloaded_error", ""},
		"google":                {`{"error":{"code":400,"message":"Request contains an invalid argument.","status":"INVALID_ARGUMENT"}}`, "INVALID_ARGUMENT", ""},
		"google in a list":      {`[{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED"}}]`, "RESOURCE_EXHAUSTED", ""},
		"not json":              {`<html>502 Bad Gateway</html>`, "", ""},
		"empty":                 {``, "", ""},
		"a type that is a text": {`{"type":"error","error":{"type":"see https://x.example/a b","message":"m"}}`, "", ""},
		// Only published types come out: a short word an upstream makes up could be anything.
		"an unknown type": {`{"type":"error","error":{"type":"customer_acme","message":"m"}}`, "", ""},
		// A path stops at the first name that is not the API's own: a caller's key quoted in the message stays in.
		"a caller's key": {`{"type":"error","error":{"type":"invalid_request_error","message":"metadata.customer_identifier: Extra inputs are not permitted"}}`,
			"invalid_request_error", "metadata"},
		"a tool's own field": {`{"type":"error","error":{"type":"invalid_request_error","message":"tools.4.input_schema.properties.secret_project: bad"}}`,
			"invalid_request_error", "tools.4.input_schema.properties"},
		// A number is an index only after a list; after a map it is a caller's key, and a path stops at any map the
		// caller fills.
		"a number after metadata": {`{"type":"error","error":{"type":"invalid_request_error","message":"metadata.123456: bad"}}`, "invalid_request_error", "metadata"},
		"a tool call's input":     {`{"type":"error","error":{"type":"invalid_request_error","message":"messages.2.content.0.input.customer_id: bad"}}`, "invalid_request_error", "messages.2.content.0.input"},
		"a number after a field":  {`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens.5: bad"}}`, "invalid_request_error", "max_tokens"},
		"another top-level field": {`{"type":"error","error":{"type":"invalid_request_error","message":"stop_sequences.0: bad"}}`, "invalid_request_error", "stop_sequences.0"},
		// Google puts a details list (objects in a list, objects in those) before the status; it is stepped over.
		"google with details":       {`{"error":{"code":400,"details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"x","description":"y"}]}],"message":"m","status":"INVALID_ARGUMENT"}}`, "INVALID_ARGUMENT", ""},
		"a key before the error":    {`{"request_id":{"a":[1,{"b":2}]},"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "overloaded_error", ""},
		"an error that is a string": {`{"error":"bad"}`, "", ""},
		"google's unimplemented":    {`{"error":{"code":501,"message":"m","status":"UNIMPLEMENTED"}}`, "UNIMPLEMENTED", ""},
		// A long error is read as far as it goes: a type near its start is found though the rest is cut off.
		"cut off":       {`{"type":"error","error":{"type":"invalid_request_error","message":"messages.7.content.2: ` + strings.Repeat("x", 100), "invalid_request_error", "messages.7.content.2"},
		"a long field":  {`{"type":"error","error":{"type":"invalid_request_error","message":"messages.` + strings.Repeat("1", 200) + `: bad"}}`, "invalid_request_error", ""},
		"a field of 80": {`{"type":"error","error":{"type":"invalid_request_error","message":"messages.` + strings.Repeat("1", 71) + `: bad"}}`, "invalid_request_error", "messages." + strings.Repeat("1", 71)},
		"a field of 81": {`{"type":"error","error":{"type":"invalid_request_error","message":"messages.` + strings.Repeat("1", 72) + `: bad"}}`, "invalid_request_error", ""},
	} {
		t.Run(name, func(t *testing.T) {
			kind, at := upstreamErrorFacts([]byte(c.body))
			if kind != c.kind || at != c.at {
				t.Errorf("got %q %q, want %q %q", kind, at, c.kind, c.at)
			}
			if strings.Contains(kind+at, "Each tool_result") || strings.Contains(kind+at, "toolu_1") {
				t.Error("message text came out")
			}
		})
	}
}

// A failed answer from any engine is passed to the session unchanged, and its request line keeps the error's
// type and the field it names: never the message, which can quote the request.
func TestUpstreamError_RecordedByTypeAndField(t *testing.T) {
	refusal := `{"type":"error","error":{"type":"invalid_request_error","message":"messages.3.content.0: unexpected tool_use_id found in tool_result blocks: toolu_secret"}}`
	limited := `{"type":"error","error":{"type":"rate_limit_error","message":"This request would exceed your rate limit"}}`
	google, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(refusal))
	})
	anthropic, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(limited))
	})
	backend, _ := newFakeBackend(t)
	path := filepath.Join(t.TempDir(), "requests.jsonl")
	log, err := OpenRequestLog(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	second, _ := WithAnthropic(anthropic.URL)
	vertex, err := withVertexAt("corp", vertexProject, "global", google.URL, VertexLogin{Token: macToken})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(backend, testKey, WithRequestLog(log), second, vertex)
	for _, c := range []struct{ model, body string }{{"corp:claude-opus-5-5", refusal}, {"claude-opus-5-5", limited}} {
		req := httptest.NewRequest(http.MethodPost, "/k/"+testKey+"/v1/messages", strings.NewReader(`{"model":"`+c.model+`","messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("Authorization", callersLogin)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Body.String() != c.body {
			t.Errorf("%s: the session got %d %s", c.model, res.Code, res.Body)
		}
	}
	records := readRecords(t, path)
	if len(records) != 2 {
		t.Fatalf("%d records", len(records))
	}
	// A refusal that is no beta refusal is not sent again, so it is not marked as retried.
	if records[0]["retried"] != nil {
		t.Errorf("a plain refusal marked retried: %v", records[0])
	}
	for i, want := range [][2]string{{"invalid_request_error", "messages.3.content.0"}, {"rate_limit_error", ""}} {
		got := [2]string{fmt.Sprint(records[i]["upstream_type"]), fmt.Sprint(records[i]["upstream_at"])}
		if want[1] == "" {
			want[1] = "<nil>"
		}
		if got != want {
			t.Errorf("record %d: %v, want %v", i, got, want)
		}
	}
	raw, _ := os.ReadFile(path) // #nosec G304 -- the test's own temp file
	if strings.Contains(string(raw), "toolu_secret") || strings.Contains(string(raw), "exceed your rate limit") {
		t.Error("an error message reached the request log")
	}
}

// A compressed error is read from a decoded copy; what the session gets is the upstream's bytes as they came.
func TestUpstreamError_GzipAndLongBodies(t *testing.T) {
	refusal := `{"type":"error","error":{"type":"invalid_request_error","message":"messages.2.content.1: bad ` + strings.Repeat("q", 40<<10) + `"}}`
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	_, _ = zw.Write([]byte(refusal))
	_ = zw.Close()
	for name, c := range map[string]struct {
		body     []byte
		encoding string
	}{"gzip": {packed.Bytes(), "gzip"}, "plain, longer than what is kept": {[]byte(refusal), ""}} {
		t.Run(name, func(t *testing.T) {
			upstream, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if c.encoding != "" {
					w.Header().Set("Content-Encoding", c.encoding)
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write(c.body)
			})
			front, results := engineFront(t, upstream.URL)
			req := messagesRequest(t, front.URL, `{}`)
			req.Header.Set("Accept-Encoding", "gzip")
			transport := &http.Transport{DisableCompression: true}
			resp, err := (&http.Client{Transport: transport}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if !bytes.Equal(got, c.body) {
				t.Errorf("the session got %d bytes, not the upstream's %d", len(got), len(c.body))
			}
			result := waitResult(t, results)
			if result.ErrorType != "invalid_request_error" || result.ErrorAt != "messages.2.content.1" {
				t.Errorf("read %q %q", result.ErrorType, result.ErrorAt)
			}
		})
	}
}
