package modelproxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// received is one request a stand-in upstream got: its encoding, and its body decoded.
type received struct {
	encoding string
	body     string
}

// gzipStandIn is an upstream that decodes what it receives; answer decides the reply to each request.
func gzipStandIn(t *testing.T, answer func(w http.ResponseWriter, got received)) (*httptest.Server, func() []received) {
	t.Helper()
	var mu sync.Mutex
	var all []received
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got := received{encoding: r.Header.Get("Content-Encoding"), body: string(raw)}
		if got.encoding == "gzip" {
			z, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Errorf("the upstream got a body marked gzip that is not: %v", err)
			} else {
				plain, _ := io.ReadAll(z)
				got.body = string(plain)
			}
		}
		mu.Lock()
		all = append(all, got)
		mu.Unlock()
		answer(w, got)
	}))
	t.Cleanup(server.Close)
	return server, func() []received {
		mu.Lock()
		defer mu.Unlock()
		return append([]received(nil), all...)
	}
}

func answerOK(t *testing.T) func(http.ResponseWriter, received) {
	return func(w http.ResponseWriter, _ received) {
		w.Header().Set("Content-Type", jsonType)
		_, _ = w.Write(anthropicFixture(t, "message.json"))
	}
}

// send posts body through engine as the proxy does, with the client's extra headers, and returns the result.
func sendThrough(t *testing.T, engine *anthropicEngine, body string, headers map[string]string) (forwardResult, *http.Response) {
	t.Helper()
	results := make(chan forwardResult, 1)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		results <- engine.forward(w, r, r.URL.Path, raw)
	}))
	t.Cleanup(front.Close)
	req := messagesRequest(t, front.URL, body)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return waitResult(t, results), resp
}

func gzipEngine(t *testing.T, upstream string) *anthropicEngine {
	t.Helper()
	engine, err := newAnthropicEngine(upstream, testProxyKey)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

// incompressible is n base64 characters of data that does not compress, as a PNG's does not: gzip takes back only
// what base64 adds. The same n gives the same text.
func incompressible(n int) string {
	b := make([]byte, n)
	seed := uint32(7)
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	for i := range b {
		seed = seed*1664525 + 1013904223
		b[i] = alphabet[seed>>26]
	}
	return string(b)
}

// A body of screenshots: an image's base64, plus some text that does compress.
func largeBody() string {
	return `{"model":"m","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` +
		incompressible(2<<20) + `"}},{"type":"text","text":"` + strings.Repeat("the same words again ", 20000) + `"}]}]}`
}

func TestForward_GzipsALargeRequest(t *testing.T) {
	upstream, seen := gzipStandIn(t, answerOK(t))
	body := largeBody()
	result, resp := sendThrough(t, gzipEngine(t, upstream.URL), body, nil)
	got := seen()
	if resp.StatusCode != 200 || len(got) != 1 {
		t.Fatalf("status %d, upstream got %d requests", resp.StatusCode, len(got))
	}
	if got[0].encoding != "gzip" || got[0].body != body {
		t.Errorf("upstream got encoding %q and the body unchanged: %v", got[0].encoding, got[0].body == body)
	}
	if result.SentBytes <= 0 || result.SentBytes >= int64(len(body)) {
		t.Errorf("sent %d bytes for a %d-byte request; want fewer, and more than none", result.SentBytes, len(body))
	}
}

func TestForward_LeavesASmallRequestAlone(t *testing.T) {
	upstream, seen := gzipStandIn(t, answerOK(t))
	result, _ := sendThrough(t, gzipEngine(t, upstream.URL), `{"model":"m"}`, nil)
	if got := seen(); len(got) != 1 || got[0].encoding != "" || got[0].body != `{"model":"m"}` || result.SentBytes != 0 {
		t.Errorf("upstream got %+v, sent %d; want the request as it came and no compressed size", got, result.SentBytes)
	}
}

// A request the client already compressed goes on as it came: compressing it twice would garble it.
func TestForward_DoesNotCompressTwice(t *testing.T) {
	upstream, seen := gzipStandIn(t, answerOK(t))
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	_, _ = w.Write([]byte(largeBody()))
	_ = w.Close()
	result, _ := sendThrough(t, gzipEngine(t, upstream.URL), z.String(), map[string]string{"Content-Encoding": "gzip"})
	if got := seen(); len(got) != 1 || got[0].encoding != "gzip" || got[0].body != largeBody() || result.SentBytes != 0 {
		t.Errorf("upstream got encoding %q, body intact %v, sent %d", got[0].encoding, got[0].body == largeBody(), result.SentBytes)
	}
}

func TestForward_OffSendsPlain(t *testing.T) {
	upstream, seen := gzipStandIn(t, answerOK(t))
	engine := gzipEngine(t, upstream.URL)
	engine.gzipOff = true
	if _, _ = sendThrough(t, engine, largeBody(), nil); seen()[0].encoding != "" {
		t.Errorf("gzip off: upstream got encoding %q", seen()[0].encoding)
	}
}

// An upstream that cannot read a compressed request, however it words its refusal, gets it again uncompressed;
// once that is answered, it is sent none compressed. aimux's own proxy as a named upstream answers gzip with
// "invalid JSON request body", which names no encoding.
func TestForward_ARefusalIsSentAgainPlainAndRemembered(t *testing.T) {
	for _, refusal := range []struct {
		name   string
		status int
		body   string
	}{
		{"unsupported media type", http.StatusUnsupportedMediaType, `{"type":"error","error":{"type":"invalid_request_error","message":"unsupported"}}`},
		{"a JSON-only upstream", http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"invalid JSON request body"}}`},
		{"unprocessable", http.StatusUnprocessableEntity, `{"detail":"body is not valid"}`},
	} {
		t.Run(refusal.name, func(t *testing.T) {
			upstream, seen := gzipStandIn(t, func(w http.ResponseWriter, got received) {
				if got.encoding == "gzip" {
					w.Header().Set("Content-Type", jsonType)
					w.WriteHeader(refusal.status)
					_, _ = io.WriteString(w, refusal.body)
					return
				}
				answerOK(t)(w, got)
			})
			engine := gzipEngine(t, upstream.URL)
			body := largeBody()
			result, resp := sendThrough(t, engine, body, nil)
			if resp.StatusCode != 200 || result.SentBytes != 0 {
				t.Fatalf("client got %d, sent %d; want the plain retry's answer and no compressed size", resp.StatusCode, result.SentBytes)
			}
			_, _ = sendThrough(t, engine, body, nil)
			got := seen()
			if len(got) != 3 || got[0].encoding != "gzip" || got[1].encoding != "" || got[1].body != body || got[2].encoding != "" {
				t.Errorf("upstream got %d requests with encodings %v; want gzip, then plain, then plain", len(got), encodings(got))
			}
		})
	}
}

// A request the upstream refuses whether compressed or not is the request's own error: the client gets the
// plain attempt's answer, and the next large request still goes compressed. "unknown tool: compress_image" is
// not a refusal of the encoding.
func TestForward_ARequestErrorIsNotTakenForARefusal(t *testing.T) {
	const bad = `{"type":"error","error":{"type":"invalid_request_error","message":"unknown tool: compress_image"}}`
	upstream, seen := gzipStandIn(t, func(w http.ResponseWriter, _ received) {
		w.Header().Set("Content-Type", jsonType)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, bad)
	})
	engine := gzipEngine(t, upstream.URL)
	results := make(chan forwardResult, 1)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		results <- engine.forward(w, r, r.URL.Path, raw)
	}))
	t.Cleanup(front.Close)
	for range 2 {
		resp, err := http.DefaultClient.Do(messagesRequest(t, front.URL, largeBody()))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		waitResult(t, results)
		if resp.StatusCode != 400 || string(got) != bad {
			t.Fatalf("client got %d %q; want the upstream's 400 unchanged", resp.StatusCode, got)
		}
	}
	if got := encodings(seen()); len(got) != 4 || got[0] != "gzip" || got[1] != "" || got[2] != "gzip" || got[3] != "" {
		t.Errorf("upstream got encodings %v; want gzip then plain, twice: gzip stays on", got)
	}
}

// Other failures (a refused login, a rate limit, a server error) are not about the encoding: no plain retry.
func TestForward_OtherFailuresAreNotRetried(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
		upstream, seen := gzipStandIn(t, func(w http.ResponseWriter, _ received) { w.WriteHeader(status) })
		_, resp := sendThrough(t, gzipEngine(t, upstream.URL), largeBody(), nil)
		if got := encodings(seen()); resp.StatusCode != status || len(got) != 1 || got[0] != "gzip" {
			t.Errorf("%d: client got %d, upstream got %v; want one compressed request", status, resp.StatusCode, got)
		}
	}
}

// A client that asks for its request not to be transformed gets it sent as it came.
func TestForward_NoTransformIsHonoured(t *testing.T) {
	upstream, seen := gzipStandIn(t, answerOK(t))
	_, _ = sendThrough(t, gzipEngine(t, upstream.URL), largeBody(), map[string]string{"Cache-Control": "no-cache, No-Transform"})
	if got := encodings(seen()); len(got) != 1 || got[0] != "" {
		t.Errorf("upstream got %v; want the request as it came", got)
	}
}

// From exactly gzipFrom bytes a request is compressed; one byte less, it is not.
func TestForward_CompressesFromTheThreshold(t *testing.T) {
	for _, c := range []struct {
		size int
		want string
	}{{gzipFrom, "gzip"}, {gzipFrom - 1, ""}} {
		upstream, seen := gzipStandIn(t, answerOK(t))
		body := `{"pad":"` + incompressible(c.size-len(`{"pad":""}`)) + `"}`
		_, _ = sendThrough(t, gzipEngine(t, upstream.URL), body, nil)
		if got := encodings(seen()); len(got) != 1 || got[0] != c.want {
			t.Errorf("%d bytes: upstream got %v, want %q", c.size, got, c.want)
		}
	}
}

// An upstream that read the whole compressed request and then refused the proxy's credential: forward returns
// early, and the compressed size is still recorded.
func TestForward_CompressedSizeOnAnEarlyReturn(t *testing.T) {
	upstream, _ := gzipStandIn(t, func(w http.ResponseWriter, _ received) { w.WriteHeader(http.StatusForbidden) })
	engine := gzipEngine(t, upstream.URL)
	engine.refusalNote = "the proxy's credential was refused"
	result, _ := sendThrough(t, engine, largeBody(), nil)
	if !result.KeyRefused || result.SentBytes <= 0 {
		t.Errorf("key refused %v, sent %d; want the refusal and the compressed size", result.KeyRefused, result.SentBytes)
	}
}

func encodings(got []received) []string {
	out := make([]string, len(got))
	for i, g := range got {
		out[i] = g.encoding
	}
	return out
}

// The ledger line says what a compressed request was and what went over the wire.
func TestLedger_RecordsTheCompressedSize(t *testing.T) {
	p := newTwoEngines(t)
	body := strings.Replace(largeBody(), `{"model":"m",`, `{"model":"claude-sonnet-5-5",`, 1)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Authorization", callersLogin)
	res := httptest.NewRecorder()
	p.handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
	lines := p.lines(t)
	if len(lines) != 1 {
		t.Fatalf("ledger = %+v", lines)
	}
	line := lines[0]
	if line.RequestBytes != int64(len(body)) || line.RequestSentBytes <= 0 || line.RequestSentBytes >= line.RequestBytes {
		t.Errorf("request %d bytes, sent %d; want %d and a smaller compressed size", line.RequestBytes, line.RequestSentBytes, len(body))
	}
}

// Turned off, no engine compresses: Anthropic and a named upstream alike, whatever order the options came in.
func TestHandler_RequestGzipOff(t *testing.T) {
	upstream, seen := gzipStandIn(t, answerOK(t))
	anthropic, err := WithAnthropic(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	named, err := WithMessagesUpstream("stand", upstream.URL, func(context.Context) (string, error) { return "upstream-key", nil }, "test")
	if err != nil {
		t.Fatal(err)
	}
	backend, _ := newFakeBackend(t)
	for _, c := range []struct {
		name    string
		options []HandlerOption
		want    string
	}{
		{"on by default", []HandlerOption{anthropic, named}, "gzip"},
		{"off before the engines", []HandlerOption{WithRequestGzip(false), anthropic, named}, ""},
		{"off after the engines", []HandlerOption{anthropic, named, WithRequestGzip(false)}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			handler := NewHandler(backend, testKey, c.options...)
			before := len(seen())
			for _, request := range []struct{ model, header, value string }{
				{"claude-sonnet-5-5", "Authorization", callersLogin},
				{"stand:some-model", "x-api-key", testKey},
			} {
				body := strings.Replace(largeBody(), `{"model":"m",`, `{"model":"`+request.model+`",`, 1)
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
				req.Header.Set(request.header, request.value)
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				if res.Code != http.StatusOK {
					t.Fatalf("%s: HTTP %d: %s", request.model, res.Code, res.Body)
				}
			}
			got := seen()[before:]
			if len(got) != 2 || got[0].encoding != c.want || got[1].encoding != c.want {
				t.Errorf("upstream got encodings %v; want %q for both engines", encodings(got), c.want)
			}
		})
	}
}

// A compressed request the upstream answered before reading it all did not get there: no compressed size.
func TestForward_NoCompressedSizeForAnUnfinishedUpload(t *testing.T) {
	early := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	}))
	t.Cleanup(early.Close)
	result, resp := sendThrough(t, gzipEngine(t, early.URL), `{"pad":"`+incompressible(32<<20)+`"}`, nil)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || result.Uploaded || result.SentBytes != 0 {
		t.Errorf("status %d, uploaded %v, sent %d; want 413, not uploaded, no compressed size", resp.StatusCode, result.Uploaded, result.SentBytes)
	}
}

// A plain retry that did not succeed (a server error, a redirect) says nothing about the encoding: the next
// large request still goes compressed.
func TestForward_AFailedPlainRetryIsNoRefusal(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusMultipleChoices} {
		upstream, seen := gzipStandIn(t, func(w http.ResponseWriter, got received) {
			if got.encoding == "gzip" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(status)
		})
		engine := gzipEngine(t, upstream.URL)
		_, resp := sendThrough(t, engine, largeBody(), nil)
		_, _ = sendThrough(t, engine, largeBody(), nil)
		if got := encodings(seen()); resp.StatusCode != status || len(got) != 4 || got[2] != "gzip" {
			t.Errorf("plain answered %d: client got %d, upstream got %v; want gzip again on the second request", status, resp.StatusCode, got)
		}
	}
}

// compress keeps a body gzip would make no smaller: it goes as it came.
func TestCompress_KeepsWhatWouldGrow(t *testing.T) {
	engine := gzipEngine(t, "http://127.0.0.1:1")
	random := make([]byte, gzipFrom+1024) // bytes gzip cannot shrink, as an already-compressed upload
	seed := uint32(3)
	for i := range random {
		seed = seed*1664525 + 1013904223
		random[i] = byte(seed >> 24)
	}
	if payload, compressed := engine.compress(random, http.Header{}); compressed || !bytes.Equal(payload, random) {
		t.Errorf("random bytes: compressed %v, %d bytes for %d; want them as they came", compressed, len(payload), len(random))
	}
	if payload, compressed := engine.compress([]byte(largeBody()), http.Header{}); !compressed || len(payload) >= len(largeBody()) {
		t.Errorf("a body that shrinks: compressed %v, %d bytes", compressed, len(payload))
	}
}

// A refusal whose body never finishes does not hold up the plain retry.
func TestForward_AnUnfinishedRefusalDoesNotStallTheRetry(t *testing.T) {
	release := make(chan struct{})
	upstream, _ := gzipStandIn(t, func(w http.ResponseWriter, got received) {
		if got.encoding == "gzip" {
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusUnsupportedMediaType)
			w.(http.Flusher).Flush()
			<-release // the promised body never comes
			return
		}
		answerOK(t)(w, got)
	})
	t.Cleanup(func() { close(release) }) // registered after the server, so it runs before the server's Close waits
	engine := gzipEngine(t, upstream.URL)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // runs first: a forward still waiting is let go before the server closes
	done := make(chan forwardResult, 1)
	go func() {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(largeBody()))
		done <- engine.forward(httptest.NewRecorder(), r, "/v1/messages", []byte(largeBody()))
	}()
	select {
	case result := <-done:
		if result.Status != 200 {
			t.Errorf("status %d, want the plain retry's 200", result.Status)
		}
	case <-time.After(5 * time.Second):
		t.Error("the plain retry waited on the refusal's unfinished body")
	}
}

// oneConnection accepts one connection and then refuses every other, as an upstream that went away does.
type oneConnection struct {
	net.Listener
	once sync.Once
}

func (l *oneConnection) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	l.once.Do(func() { _ = l.Close() }) // the connection accepted is served; no other is
	return conn, err
}

// A plain retry that never connects did not upload: the compressed attempt's finished upload is not its.
func TestForward_ARetryThatNeverConnectsHasNoUpload(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusUnsupportedMediaType)
	}))
	server.Listener = &oneConnection{Listener: server.Listener}
	server.Start()
	t.Cleanup(server.Close)
	result, resp := sendThrough(t, gzipEngine(t, server.URL), largeBody(), nil)
	if resp.StatusCode != http.StatusBadGateway || result.Uploaded || result.SentBytes != 0 {
		t.Errorf("client got %d, uploaded %v (%v), sent %d; want 502 and no upload", resp.StatusCode, result.Uploaded, result.Upload, result.SentBytes)
	}
}
