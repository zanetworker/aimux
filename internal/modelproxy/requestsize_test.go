package modelproxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"runtime"
	"strings"
	"testing"
	"time"
)

func messagesOf(t *testing.T, body string) messageRequest {
	t.Helper()
	var request messageRequest
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return request
}

func TestImagesIn(t *testing.T) {
	const img = `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}`
	cases := []struct {
		name string
		body string
		want int
	}{
		{"no messages", `{"model":"m"}`, 0},
		{"string content", `{"messages":[{"role":"user","content":"hi"}]}`, 0},
		{"pasted images", `{"messages":[{"role":"user","content":[` + img + `,{"type":"text","text":"x"},` + img + `]}]}`, 2},
		{"image inside a tool result", `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[` + img + `,{"type":"text","text":"x"}]}]}]}`, 1},
		{"tool result with string content", `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"done"}]}]}`, 0},
		{"across messages", `{"messages":[{"role":"user","content":[` + img + `]},{"role":"assistant","content":[{"type":"text","text":"ok"}]},{"role":"user","content":[` + img + `,{"type":"tool_result","tool_use_id":"t","content":[` + img + `]}]}]}`, 3},
		{"content that is not blocks", `{"messages":[{"role":"user","content":{"type":"image"}}]}`, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := imagesIn(messagesOf(t, c.body)); got != c.want {
				t.Errorf("imagesIn = %d, want %d", got, c.want)
			}
		})
	}
}

// untimed is r without its upload, whose time a test cannot predict, so the rest of a result compares whole. The
// upload's own tests check it.
func untimed(r forwardResult) forwardResult {
	r.Upload, r.Uploaded = 0, false
	return r
}

func TestAnthropicEngine_MeasuresTheUpload(t *testing.T) {
	const hold = 300 * time.Millisecond
	upstream, _ := anthropicStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", jsonType)
		_, _ = w.Write(anthropicFixture(t, "message.json"))
	})
	// A stand-in that waits before reading: the request cannot finish going out until it does.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(hold)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", jsonType)
		_, _ = w.Write(anthropicFixture(t, "message.json"))
	}))
	t.Cleanup(slow.Close)

	big := `{"model":"m","pad":"` + incompressible(32<<20) + `"}` // as screenshots are: gzip leaves it as large
	for _, c := range []struct {
		name     string
		upstream string
		body     string
		atLeast  time.Duration
		atMost   time.Duration
	}{
		{"a small request", upstream.URL, `{"model":"m"}`, 0, time.Second},
		{"a large request to a slow reader", slow.URL, big, hold - 50*time.Millisecond, 5 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			front, results := engineFront(t, c.upstream)
			resp, err := http.DefaultClient.Do(messagesRequest(t, front.URL, c.body))
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			result := waitResult(t, results)
			if !result.Uploaded || result.Upload < c.atLeast || result.Upload > c.atMost {
				t.Errorf("uploaded %v in %v, want measured and within [%v, %v]", result.Uploaded, result.Upload, c.atLeast, c.atMost)
			}
		})
	}
}

func TestAnthropicEngine_NoUploadWhenUnreachable(t *testing.T) {
	front, results := engineFront(t, "http://127.0.0.1:1")
	resp, err := http.DefaultClient.Do(messagesRequest(t, front.URL, `{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if result := waitResult(t, results); result.Uploaded || result.Upload != 0 {
		t.Errorf("unreachable upstream: uploaded %v in %v, want not measured", result.Uploaded, result.Upload)
	}
}

func TestLedger_RecordsTheRequestSize(t *testing.T) {
	const img = `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}`
	for _, c := range []struct {
		name       string
		headers    map[string]string
		engine     string
		wantUpload bool // the Codex engine's upload is its own process's, which the proxy does not see
	}{
		{"anthropic", map[string]string{"Authorization": callersLogin}, engineAnthropic, true},
		{"codex", map[string]string{"x-api-key": testKey}, engineCodex, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newTwoEngines(t)
			body := `{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":[` + img + `,{"type":"text","text":"look"},` + img + `]}]}`
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
			for name, value := range c.headers {
				req.Header.Set(name, value)
			}
			res := httptest.NewRecorder()
			p.handler.ServeHTTP(res, req)
			if res.Code != http.StatusOK {
				t.Fatalf("HTTP %d: %s", res.Code, res.Body)
			}
			lines := p.lines(t)
			if len(lines) != 1 || lines[0].Engine != c.engine {
				t.Fatalf("ledger = %+v", lines)
			}
			line := lines[0]
			if line.RequestBytes != int64(len(body)) || line.Images != 2 {
				t.Errorf("request bytes %d, images %d; want %d, 2", line.RequestBytes, line.Images, len(body))
			}
			if got := line.UploadMillis != nil; got != c.wantUpload {
				t.Errorf("upload measured = %v, want %v", got, c.wantUpload)
			}
			if line.UploadMillis != nil && *line.UploadMillis < 0 {
				t.Errorf("upload = %d ms", *line.UploadMillis)
			}
		})
	}
}

func TestAnthropicEngine_NoUploadWhenTheUpstreamAnswersFirst(t *testing.T) {
	// An upstream that refuses a request before reading it: the answer arrives, the request never finished.
	early := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	}))
	t.Cleanup(early.Close)
	front, results := engineFront(t, early.URL)
	resp, err := http.DefaultClient.Do(messagesRequest(t, front.URL, `{"pad":"`+incompressible(32<<20)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	result := waitResult(t, results)
	if result.Status != http.StatusRequestEntityTooLarge || result.Uploaded {
		t.Errorf("status %d, uploaded %v in %v; want 413 and not measured", result.Status, result.Uploaded, result.Upload)
	}
}

// Counting images reads their kind, never their data: a request of screenshots costs no copy of them to count.
func TestImagesIn_DoesNotCopyImageData(t *testing.T) {
	data := strings.Repeat("A", 4<<20)
	img := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}}`
	request := messagesOf(t, `{"messages":[{"role":"user","content":[`+img+`,{"type":"tool_result","tool_use_id":"t","content":[`+img+`]}]}]}`)
	var got int
	allocated := testing.AllocsPerRun(1, func() { got = imagesIn(request) })
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got = imagesIn(request)
	runtime.ReadMemStats(&after)
	if got != 2 {
		t.Fatalf("imagesIn = %d, want 2", got)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > uint64(len(data)/4) {
		t.Errorf("counting allocated %d bytes (%v allocations) for %d bytes of image data", grew, allocated, 2*len(data))
	}
}

// A tool result inside a tool result is not a shape the API sends; it is not walked into.
func TestImagesIn_OneLevelOfToolResults(t *testing.T) {
	const img = `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}`
	body := `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[` + img +
		`,{"type":"tool_result","tool_use_id":"u","content":[` + img + `]}]}]}]}`
	if got := imagesIn(messagesOf(t, body)); got != 1 {
		t.Errorf("imagesIn = %d, want 1 (the nested result is not counted)", got)
	}
}

// An upstream that read the whole request and then refused the proxy's own credential: forward returns early,
// and the upload it finished is still timed.
func TestAnthropicEngine_UploadTimedOnAnEarlyReturn(t *testing.T) {
	readThenRefuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(readThenRefuse.Close)
	engine, err := newAnthropicEngine(readThenRefuse.URL, testProxyKey)
	if err != nil {
		t.Fatal(err)
	}
	engine.refusalNote = "the proxy's credential was refused"
	results := make(chan forwardResult, 1)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		results <- engine.forward(w, r, r.URL.Path, body)
	}))
	t.Cleanup(front.Close)
	resp, err := http.DefaultClient.Do(messagesRequest(t, front.URL, `{"model":"m"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if result := waitResult(t, results); !result.KeyRefused || !result.Uploaded {
		t.Errorf("key refused %v, uploaded %v; want the refusal and a timed upload", result.KeyRefused, result.Uploaded)
	}
}

// A request the transport sends again starts a new attempt: the earlier attempt's finish is not this one's.
func TestUploadClock_ARetryStartsOver(t *testing.T) {
	c := &uploadClock{}
	trace := c.trace()
	trace.GotConn(httptrace.GotConnInfo{})
	trace.WroteRequest(httptrace.WroteRequestInfo{})
	if _, ok := c.took(); !ok {
		t.Fatal("first attempt: upload not timed")
	}
	trace.GotConn(httptrace.GotConnInfo{}) // the retry, which never finishes writing
	if took, ok := c.took(); ok {
		t.Errorf("after a retry that did not finish: timed %v, want not timed", took)
	}
	trace.WroteRequest(httptrace.WroteRequestInfo{})
	if took, ok := c.took(); !ok || took < 0 {
		t.Errorf("retry finished: %v, %v; want a timed, non-negative upload", took, ok)
	}
}
