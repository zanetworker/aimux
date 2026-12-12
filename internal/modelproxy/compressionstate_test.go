package modelproxy

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Every large request says how it went out, so a reader can tell compression working from compression that
// stopped; a small one says nothing.
func TestForward_SaysWhyARequestWentAsItDid(t *testing.T) {
	refuseGzip := func(w http.ResponseWriter, got received) {
		if got.encoding == "gzip" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		answerOK(t)(w, got)
	}
	var already bytes.Buffer
	z := gzip.NewWriter(&already)
	_, _ = z.Write([]byte(largeBody()))
	_ = z.Close()
	random := make([]byte, gzipFrom+1024)
	seed := uint32(3)
	for i := range random {
		seed = seed*1664525 + 1013904223
		random[i] = byte(seed >> 24)
	}
	for _, c := range []struct {
		name    string
		answer  func(http.ResponseWriter, received)
		setup   func(*anthropicEngine)
		body    string
		headers map[string]string
		want    string
	}{
		{"small", answerOK(t), nil, `{"model":"m"}`, nil, ""},
		{"compressed", answerOK(t), nil, largeBody(), nil, CompressionCompressed},
		{"refused this time", refuseGzip, nil, largeBody(), nil, CompressionRetriedPlain},
		{"refused before", answerOK(t), func(e *anthropicEngine) { e.gzipRefusedAt.Store(time.Now().UnixMilli()) }, largeBody(), nil, CompressionRefused},
		{"off", answerOK(t), func(e *anthropicEngine) { e.gzipOff = true }, largeBody(), nil, CompressionOff},
		{"client compressed it", answerOK(t), nil, already.String(), map[string]string{"Content-Encoding": "gzip"}, CompressionClient},
		{"client said no-transform", answerOK(t), nil, largeBody(), map[string]string{"Cache-Control": "no-transform"}, CompressionClient},
		// The client's own encoding is the reason whatever else holds: it would go as it came anyway.
		{"client compressed, after a refusal", answerOK(t), func(e *anthropicEngine) { e.gzipRefusedAt.Store(time.Now().UnixMilli()) }, already.String(), map[string]string{"Content-Encoding": "gzip"}, CompressionClient},
		{"client compressed, with compression off", answerOK(t), func(e *anthropicEngine) { e.gzipOff = true }, already.String(), map[string]string{"Content-Encoding": "gzip"}, CompressionClient},
		{"would not shrink", answerOK(t), nil, string(random), nil, CompressionNoGain},
	} {
		t.Run(c.name, func(t *testing.T) {
			upstream, _ := gzipStandIn(t, c.answer)
			engine := gzipEngine(t, upstream.URL)
			if c.setup != nil {
				c.setup(engine)
			}
			if result, _ := sendThrough(t, engine, c.body, c.headers); result.Compression != c.want {
				t.Errorf("compression %q, want %q", result.Compression, c.want)
			}
		})
	}
}

// A refusal is kept with its time, which health reports beside each engine that compresses.
func TestHealth_SaysWhichEngineRefusedCompression(t *testing.T) {
	upstream, _ := gzipStandIn(t, func(w http.ResponseWriter, got received) {
		if got.encoding == "gzip" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		answerOK(t)(w, got)
	})
	anthropic, err := WithAnthropic(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	backend, _ := newFakeBackend(t)
	handler := NewHandler(backend, testKey, anthropic)
	health := func() []CompressionHealth {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		req.Header.Set("x-api-key", testKey)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		var h Health
		if err := json.Unmarshal(res.Body.Bytes(), &h); err != nil {
			t.Fatalf("health %d: %s", res.Code, res.Body)
		}
		return h.Compression
	}
	if got := health(); len(got) != 1 || got[0].Engine != engineAnthropic || got[0].Off || !got[0].RefusedAt.IsZero() {
		t.Fatalf("before: %+v; want anthropic, on, never refused", got)
	}
	before := time.Now()
	body := strings.Replace(largeBody(), `{"model":"m",`, `{"model":"claude-sonnet-5-5",`, 1)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Authorization", callersLogin)
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if got := health(); len(got) != 1 || got[0].RefusedAt.Before(before.Add(-time.Second)) {
		t.Errorf("after a refusal: %+v; want its time", got)
	}
	off := NewHandler(backend, testKey, anthropic, WithRequestGzip(false))
	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("x-api-key", testKey)
	res := httptest.NewRecorder()
	off.ServeHTTP(res, req)
	var h Health
	_ = json.Unmarshal(res.Body.Bytes(), &h)
	if len(h.Compression) != 1 || !h.Compression[0].Off {
		t.Errorf("off: %+v", h.Compression)
	}
}

// The ledger line carries the reason.
func TestLedger_RecordsTheCompression(t *testing.T) {
	p := newTwoEngines(t)
	body := strings.Replace(largeBody(), `{"model":"m",`, `{"model":"claude-sonnet-5-5",`, 1)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Authorization", callersLogin)
	p.handler.ServeHTTP(httptest.NewRecorder(), req)
	if lines := p.lines(t); len(lines) != 1 || lines[0].Compression != CompressionCompressed {
		t.Errorf("ledger %+v; want compression %q", lines, CompressionCompressed)
	}
}
