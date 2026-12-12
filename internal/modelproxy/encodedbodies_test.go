package modelproxy

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An error the upstream sends gzipped is checked for the proxy's own credential as text, not as the compressed
// bytes: one that repeats the key is withheld, one that does not reaches the client whole.
func TestForward_AGzippedErrorIsCheckedDecoded(t *testing.T) {
	const secret = "upstream-secret-key-0123456789"
	for _, c := range []struct {
		name     string
		error    string
		withheld bool
	}{
		{"repeats the key", `{"type":"error","error":{"message":"invalid x-api-key ` + secret + `"}}`, true},
		{"does not", `{"type":"error","error":{"type":"invalid_request_error","message":"messages.0: bad role"}}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			compressed := gzipped(t, []byte(c.error))
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Type", jsonType)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write(compressed)
			}))
			t.Cleanup(upstream.Close)
			engine := gzipEngine(t, upstream.URL)
			engine.refusalNote = "the upstream refused the proxy's credential"
			results := make(chan forwardResult, 1)
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				results <- engine.forward(w, r, r.URL.Path, raw)
			}))
			t.Cleanup(front.Close)
			req := messagesRequest(t, front.URL, `{"model":"m"}`)
			req.Header.Set("X-Api-Key", secret)
			req.Header.Set("Accept-Encoding", "gzip")
			// The default transport decodes gzip itself only when it asked for it; this request asks, so the
			// client sees the bytes as sent and decodes them here.
			resp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			waitResult(t, results)
			text := string(raw)
			if resp.Header.Get("Content-Encoding") == "gzip" {
				text = string(decodedPrefix(raw, "gzip"))
			}
			if strings.Contains(text, secret) {
				t.Fatalf("the client got the key: %q", text)
			}
			if c.withheld && resp.StatusCode != http.StatusBadGateway {
				t.Errorf("status %d, want 502 for an error that repeats the key", resp.StatusCode)
			}
			if !c.withheld && (resp.StatusCode != http.StatusBadRequest || text != c.error) {
				t.Errorf("status %d, body %q; want the upstream's 400 whole", resp.StatusCode, text)
			}
		})
	}
}

// A request the client compressed is read as it was meant: routed by the model it names, and sent on.
func TestHandler_AClientCompressedRequestIsRouted(t *testing.T) {
	p := newTwoEngines(t)
	plain := `{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(gzipped(t, []byte(plain))))
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Authorization", callersLogin)
	res := httptest.NewRecorder()
	p.handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
	seen := p.anthropic()
	if len(seen) != 1 || string(seen[0].Body) != plain || seen[0].Header.Get("Content-Encoding") != "" {
		t.Fatalf("Anthropic got %d requests; body %q, encoding %q; want the request decoded, once", len(seen), seen[0].Body, seen[0].Header.Get("Content-Encoding"))
	}
	if lines := p.lines(t); len(lines) != 1 || lines[0].RequestModel != "claude-sonnet-5-5" {
		t.Errorf("ledger %+v; want the call recorded with its model", lines)
	}
}

// Bodies that cannot be read as sent are refused before anything is routed: an encoding the proxy does not
// decode, a gzip body that is not gzip, and one that decodes past the size limit.
func TestHandler_UnreadableEncodedRequests(t *testing.T) {
	bomb := gzipped(t, bytes.Repeat([]byte{' '}, int(maxRequestBytes)+1))
	for _, c := range []struct {
		name     string
		encoding string
		body     []byte
		want     int
	}{
		{"another encoding", "br", []byte("not brotli"), http.StatusUnsupportedMediaType},
		{"not gzip", "gzip", []byte("plain text, said to be gzip"), http.StatusBadRequest},
		{"too large decoded", "gzip", bomb, http.StatusRequestEntityTooLarge},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newTwoEngines(t)
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(c.body))
			req.Header.Set("Content-Encoding", c.encoding)
			req.Header.Set("Authorization", callersLogin)
			res := httptest.NewRecorder()
			p.handler.ServeHTTP(res, req)
			if res.Code != c.want || len(p.anthropic()) != 0 {
				t.Errorf("HTTP %d, Anthropic got %d; want %d and nothing sent", res.Code, len(p.anthropic()), c.want)
			}
		})
	}
}

// readBody alone keeps the decoded size within the limit, wherever it is the only reader.
func TestReadBody_LimitsTheDecodedSize(t *testing.T) {
	bomb := gzipped(t, bytes.Repeat([]byte{' '}, int(maxRequestBytes)+1))
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(bomb))
	req.Header.Set("Content-Encoding", "gzip")
	res := httptest.NewRecorder()
	if body, ok := readBody(res, req); ok || body != nil || res.Code != http.StatusRequestEntityTooLarge || !strings.Contains(res.Body.String(), "decoded") {
		t.Errorf("ok %v, %d bytes, HTTP %d %s; want 413 for the decoded size", ok, len(body), res.Code, res.Body)
	}
	plain := `{"model":"m"}`
	req = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(gzipped(t, []byte(plain))))
	req.Header.Set("Content-Encoding", "gzip")
	if body, ok := readBody(httptest.NewRecorder(), req); !ok || string(body) != plain || req.Header.Get("Content-Encoding") != "" || req.ContentLength != int64(len(plain)) {
		t.Errorf("ok %v, body %q, encoding %q, length %d; want the body decoded and the header gone", ok, body, req.Header.Get("Content-Encoding"), req.ContentLength)
	}
}

// An error in an encoding the proxy cannot decode cannot be checked for the credential, so it is not passed on.
func TestForward_AnErrorThatCannotBeReadIsWithheld(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Encoding", "br")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte{0x1b, 0x2a, 0x00, 0x11}) // not text the proxy can read
	}))
	t.Cleanup(upstream.Close)
	engine := gzipEngine(t, upstream.URL)
	engine.refusalNote = "the upstream refused the proxy's credential"
	if _, resp := sendThrough(t, engine, `{"model":"m"}`, map[string]string{"X-Api-Key": "upstream-secret"}); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status %d, want 502: an error that cannot be read is not passed on", resp.StatusCode)
	}
}

// errorAnswer forwards one request through an engine whose credential is secret, to an upstream that answers
// 400 with body under the given Content-Encoding values, and returns the status the client got.
func errorAnswer(t *testing.T, secret string, body []byte, encodings ...string) int {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		for _, e := range encodings {
			w.Header().Add("Content-Encoding", e)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(body)
	}))
	t.Cleanup(upstream.Close)
	engine := gzipEngine(t, upstream.URL)
	engine.refusalNote = "the upstream refused the proxy's credential"
	results := make(chan forwardResult, 1)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		results <- engine.forward(w, r, r.URL.Path, raw)
	}))
	t.Cleanup(front.Close)
	req := messagesRequest(t, front.URL, `{"model":"m"}`)
	req.Header.Set("X-Api-Key", secret)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	waitResult(t, results)
	return resp.StatusCode
}

// The credential is looked for everywhere the client could find it: the bytes as sent (a gzip header's name
// field), every layer of the encoding, and JSON string escapes a parser undoes.
func TestForward_ErrorsAreCheckedEveryWayTheyCanBeRead(t *testing.T) {
	const secret = "upstream/secret+key-0123456789"
	named := func() []byte {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		z.Name = secret // gzip metadata, outside the compressed text
		_, _ = z.Write([]byte(`{"type":"error","error":{"message":"bad request"}}`))
		_ = z.Close()
		return b.Bytes()
	}()
	twice := gzipped(t, gzipped(t, []byte(`{"error":{"message":"invalid key `+secret+`"}}`)))
	escaped := []byte(`{"type":"error","error":{"message":"invalid key upstream\/secret+key-0123456789"}}`)
	for _, c := range []struct {
		name      string
		body      []byte
		encodings []string
	}{
		{"in the gzip header", named, []string{"gzip"}},
		{"under two gzip fields", twice, []string{"gzip", "gzip"}},
		{"under one field naming gzip twice", twice, []string{"gzip, gzip"}},
		{"JSON-escaped", escaped, nil},
		{"JSON-escaped, under a repeated key", []byte(`{"error":{"message":"invalid key upstream\/secret\u002bkey-0123456789","message":"bad request"}}`), nil},
		{"JSON-escaped, beside a huge number", []byte(`{"n":1e400,"message":"invalid key upstream\/secret\u002bkey-0123456789"}`), nil},
		{"JSON-escaped, after a byte-order mark", append([]byte("\xef\xbb\xbf"), escaped...), nil},
		{"JSON-escaped, in a list", []byte(`{"errors":[{"detail":"ok"},"invalid key upstream\/secret\u002bkey-0123456789"]}`), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := errorAnswer(t, secret, c.body, c.encodings...); got != http.StatusBadGateway {
				t.Errorf("status %d, want 502: the error holds the key", got)
			}
		})
	}
}

// An error is read up to maxErrorBody, as sent and decoded; one byte more and it is withheld.
func TestForward_ErrorSizeLimit(t *testing.T) {
	pad := func(n int) []byte { return bytes.Repeat([]byte{'x'}, n) }
	for _, c := range []struct {
		name      string
		body      []byte
		encodings []string
		want      int
	}{
		{"plain, at the limit", pad(maxErrorBody), nil, http.StatusBadRequest},
		{"plain, one over", pad(maxErrorBody + 1), nil, http.StatusBadGateway},
		{"gzip, decodes to the limit", gzipped(t, pad(maxErrorBody)), []string{"gzip"}, http.StatusBadRequest},
		{"gzip, decodes one over", gzipped(t, pad(maxErrorBody+1)), []string{"gzip"}, http.StatusBadGateway},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := errorAnswer(t, "upstream-secret", c.body, c.encodings...); got != c.want {
				t.Errorf("status %d, want %d", got, c.want)
			}
		})
	}
}

// A request in more than one encoding is refused; one that decodes to exactly the limit is read.
func TestReadBody_EncodingListAndLimit(t *testing.T) {
	saved := maxRequestBytes
	maxRequestBytes = 1000
	t.Cleanup(func() { maxRequestBytes = saved })
	for _, c := range []struct {
		name      string
		body      []byte
		encodings []string
		want      int // 0: read
	}{
		{"two fields", gzipped(t, gzipped(t, []byte(`{}`))), []string{"gzip", "gzip"}, http.StatusUnsupportedMediaType},
		{"one field, two codings", gzipped(t, gzipped(t, []byte(`{}`))), []string{"gzip, gzip"}, http.StatusUnsupportedMediaType},
		{"decodes to the limit", gzipped(t, bytes.Repeat([]byte{' '}, 1000)), []string{"gzip"}, 0},
		{"decodes one over", gzipped(t, bytes.Repeat([]byte{' '}, 1001)), []string{"gzip"}, http.StatusRequestEntityTooLarge},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(c.body))
			for _, e := range c.encodings {
				req.Header.Add("Content-Encoding", e)
			}
			res := httptest.NewRecorder()
			_, ok := readBody(res, req)
			if (c.want == 0) != ok || (c.want != 0 && res.Code != c.want) {
				t.Errorf("ok %v, HTTP %d; want %d (0: read)", ok, res.Code, c.want)
			}
		})
	}
}

// A compressed request is routed by the model it names, not by its credential alone: with the proxy key and the
// caller's own login both present, a codex: model goes to Codex and nothing reaches Anthropic.
func TestHandler_ACompressedRequestIsRoutedByItsModel(t *testing.T) {
	p := newTwoEngines(t)
	plain := `{"model":"codex:` + defaultModel + `","messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(gzipped(t, []byte(plain))))
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("x-api-key", testKey)
	req.Header.Set("Authorization", callersLogin)
	res := httptest.NewRecorder()
	p.handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || len(p.anthropic()) != 0 || !p.codexStarted() {
		t.Fatalf("HTTP %d, Anthropic got %d, Codex started %v; want Codex to answer", res.Code, len(p.anthropic()), p.codexStarted())
	}
	if lines := p.lines(t); len(lines) != 1 || lines[0].Engine != engineCodex {
		t.Errorf("ledger %+v; want one Codex call", lines)
	}
}
