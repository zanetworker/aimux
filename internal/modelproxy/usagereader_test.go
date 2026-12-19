package modelproxy

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	sseType  = "text/event-stream; charset=utf-8"
	jsonType = "application/json"
)

var wantAnthropicUsage = Usage{InputTokens: 1200, CacheReadInputTokens: 90000, CacheCreationInputTokens: 300, OutputTokens: 40}

func anthropicFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "anthropic", name)) // #nosec G304 -- a fixture named by the test
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(name, ".sse") {
		// Every event ends with a blank line; the repository's end-of-file rule keeps one newline only.
		data = append(bytes.TrimRight(data, "\n"), "\n\n"...)
	}
	return data
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// feed writes data in pieces of size chunk and fails if Write ever reports anything but the whole piece.
func feed(t *testing.T, u *usageReader, data []byte, chunk int) {
	t.Helper()
	for len(data) > 0 {
		n := min(chunk, len(data))
		got, err := u.Write(data[:n])
		if got != n || err != nil {
			t.Fatalf("Write = %d, %v; want %d, nil", got, err, n)
		}
		data = data[n:]
	}
}

func TestUsageReader_StreamedMessage(t *testing.T) {
	u := newUsageReader(sseType, "")
	feed(t, u, anthropicFixture(t, "stream.sse"), 1<<20)
	model, usage, known := u.result()
	if !known || model != "claude-sonnet-5-5" || usage != wantAnthropicUsage {
		t.Fatalf("result = %q, %+v, %v", model, usage, known)
	}
	if !u.complete() {
		t.Error("a stream that ended with message_stop should be complete")
	}
}

func TestUsageReader_EventsSplitAcrossWrites(t *testing.T) {
	for name, tc := range map[string]struct {
		data     []byte
		encoding string
	}{
		"plain": {anthropicFixture(t, "stream.sse"), ""},
		"gzip":  {gzipped(t, anthropicFixture(t, "stream.sse")), "gzip"},
		"crlf":  {bytes.ReplaceAll(anthropicFixture(t, "stream.sse"), []byte("\n"), []byte("\r\n")), "identity"},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUsageReader(sseType, tc.encoding)
			feed(t, u, tc.data, 1)
			model, usage, known := u.result()
			if !known || model != "claude-sonnet-5-5" || usage != wantAnthropicUsage {
				t.Fatalf("result = %q, %+v, %v", model, usage, known)
			}
		})
	}
}

func TestUsageReader_JSONBody(t *testing.T) {
	for name, tc := range map[string]struct {
		data     []byte
		encoding string
	}{
		"plain": {anthropicFixture(t, "message.json"), ""},
		"gzip":  {gzipped(t, anthropicFixture(t, "message.json")), "gzip"},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUsageReader(jsonType, tc.encoding)
			feed(t, u, tc.data, 7)
			model, usage, known := u.result()
			if !known || model != "claude-sonnet-5-5" || usage != wantAnthropicUsage {
				t.Fatalf("result = %q, %+v, %v", model, usage, known)
			}
		})
	}
}

func TestUsageReader_CutShortKeepsWhatItSaw(t *testing.T) {
	stream := anthropicFixture(t, "stream.sse")
	cut := stream[:bytes.Index(stream, []byte("event: content_block_delta"))]
	for name, tc := range map[string]struct {
		data     []byte
		encoding string
	}{
		"plain": {cut, ""},
		"gzip":  {gzipped(t, stream)[:len(gzipped(t, stream))-12], "gzip"},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUsageReader(sseType, tc.encoding)
			feed(t, u, tc.data, 64)
			model, usage, known := u.result()
			if !known || model != "claude-sonnet-5-5" || usage.InputTokens != 1200 {
				t.Fatalf("result = %q, %+v, %v", model, usage, known)
			}
			if name == "plain" && u.complete() {
				t.Error("a stream with no message_stop is not complete")
			}
		})
	}
}

func TestUsageReader_UnknownShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		contentType, encoding string
		data                  []byte
	}{
		"error body":              {jsonType, "", anthropicFixture(t, "error.json")},
		"stream without usage":    {sseType, "", anthropicFixture(t, "stream_no_usage.sse")},
		"encoding it cannot read": {sseType, "br", anthropicFixture(t, "stream.sse")},
		"gzip that is not gzip":   {sseType, "gzip", anthropicFixture(t, "stream.sse")},
		"empty body":              {jsonType, "", nil},
		"not JSON":                {jsonType, "", []byte("<html>bad gateway</html>")},
		"another content type":    {"text/html", "", anthropicFixture(t, "message.json")},
		"no content type":         {"", "", anthropicFixture(t, "message.json")},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUsageReader(tc.contentType, tc.encoding)
			feed(t, u, tc.data, 5)
			if model, usage, known := u.result(); known || usage != (Usage{}) {
				t.Fatalf("result = %q, %+v, %v; want nothing known", model, usage, known)
			}
			// A second call gives the same answer and does not hang.
			if _, _, known := u.result(); known {
				t.Fatal("second result() changed its answer")
			}
		})
	}
}

func TestUsageReader_VeryLongLineIsSkipped(t *testing.T) {
	long := "event: message_start\ndata: {\"type\":\"message_start\",\"pad\":\"" + strings.Repeat("x", maxUsageLine+10) + "\"}\n\n"
	u := newUsageReader(sseType, "")
	feed(t, u, []byte(long), 4096)
	feed(t, u, anthropicFixture(t, "stream.sse"), 4096)
	if _, usage, known := u.result(); !known || usage != wantAnthropicUsage {
		t.Fatalf("after an oversized line, result = %+v, %v", usage, known)
	}
}

func TestUsageReader_KeepsNoText(t *testing.T) {
	for name, tc := range map[string]struct {
		contentType string
		data        []byte
	}{
		"stream": {sseType, anthropicFixture(t, "stream.sse")},
		"json":   {jsonType, anthropicFixture(t, "message.json")},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUsageReader(tc.contentType, "")
			feed(t, u, tc.data, 9)
			u.result()
			// %+v prints byte slices as numbers, so the buffers are checked as text too, spare capacity included.
			for _, dump := range []string{fmt.Sprintf("%+v", u), string(u.body[:cap(u.body)]), string(u.sse.line[:cap(u.sse.line)])} {
				if strings.Contains(dump, "SECRET") {
					t.Fatalf("the reader kept response text: %s", dump)
				}
			}
		})
	}
}

func TestUsageReader_ModelWithoutUsage(t *testing.T) {
	u := newUsageReader(jsonType, "")
	feed(t, u, []byte(`{"type":"message","model":"claude-haiku-5-5","content":[]}`), 1024)
	if model, usage, known := u.result(); model != "claude-haiku-5-5" || known || usage != (Usage{}) {
		t.Fatalf("result = %q, %+v, %v; want the model and no usage", model, usage, known)
	}
}

func TestUsageReader_UsageWithNoCountIsUnknown(t *testing.T) {
	for _, body := range []string{`{"model":"m","usage":{}}`, `{"model":"m","usage":{"server_tool_use":{"web_search_requests":1}}}`} {
		u := newUsageReader(jsonType, "")
		feed(t, u, []byte(body), 1024)
		if _, _, known := u.result(); known {
			t.Errorf("%s: usage reported as known", body)
		}
	}
	u := newUsageReader(jsonType, "")
	feed(t, u, []byte(`{"model":"m","usage":{"output_tokens":0}}`), 1024)
	if _, _, known := u.result(); !known {
		t.Error("an explicit zero is a count that was read")
	}
}

func TestUsageReader_Complete(t *testing.T) {
	stream := anthropicFixture(t, "stream.sse")
	nameOnly := stream[:bytes.Index(stream, []byte("event: message_stop"))+len("event: message_stop\n")]
	whole := gzipped(t, stream)
	badChecksum := append([]byte(nil), whole...)
	badChecksum[len(badChecksum)-6] ^= 0xff
	for name, tc := range map[string]struct {
		data     []byte
		encoding string
		want     bool
	}{
		"whole stream":                        {stream, "", true},
		"whole gzip stream":                   {whole, "gzip", true},
		"ends after the message_stop name":    {nameOnly, "", false},
		"ends after message_stop's data line": {append(bytes.TrimRight(stream, "\n"), 0x0a), "", false},
		"gzip with a wrong checksum":          {badChecksum, "gzip", false},
		"gzip missing its trailer":            {whole[:len(whole)-8], "gzip", false},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUsageReader(sseType, tc.encoding)
			feed(t, u, tc.data, 512)
			_, usage, known := u.result()
			if !known || usage.InputTokens != 1200 {
				t.Errorf("usage = %+v, %v; the figures read before the end are kept", usage, known)
			}
			if got := u.complete(); got != tc.want {
				t.Errorf("complete() = %v, want %v", got, tc.want)
			}
		})
	}
}

const askingStream = "event: message_start\n" +
	`data: {"type":"message_start","message":{"model":"claude-sonnet-5-5","usage":{"input_tokens":10,"output_tokens":1}}}` + "\n\n" +
	"event: content_block_start\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}` + "\n\n" +
	"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"SECRET-REASONING"}}` + "\n\n" +
	"event: content_block_start\n" + `data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}` + "\n\n" +
	"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"SECRET-ANSWER toolu_fake"}}` + "\n\n" +
	"event: content_block_start\n" + `data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_01A","name":"Bash","input":{}}}` + "\n\n" +
	"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"SECRET-COMMAND\"}"}}` + "\n\n" +
	"event: content_block_start\n" + `data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_01B","name":"mcp__slack__search","input":{}}}` + "\n\n" +
	"event: content_block_start\n" + `data: {"type":"content_block_start","index":4,"content_block":{"type":"tool_use","id":"not an id at all","name":"Bash","input":{}}}` + "\n\n" +
	"event: message_delta\n" + `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":30}}` + "\n\n" +
	"event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n"

// As an answer passes, the reader notes the tools it asks for, by id, and whether it reasoned. It keeps the ids
// and nothing of what was reasoned, said or asked.
func TestUsageReader_AsksAndReasoning(t *testing.T) {
	// Whole, and split at every byte: the result is the same.
	for _, step := range []int{len(askingStream), 1, 7} {
		u := newUsageReader(sseType, "")
		for i := 0; i < len(askingStream); i += step {
			_, _ = u.Write([]byte(askingStream[i:min(i+step, len(askingStream))]))
		}
		if _, usage, known := u.result(); !known || usage.OutputTokens != 30 {
			t.Fatalf("step %d: usage %+v known %v", step, usage, known)
		}
		asks, reasoned := u.asked()
		if !slices.Equal(asks, []string{"toolu_01A", "toolu_01B"}) || reasoned == nil || !*reasoned {
			t.Fatalf("step %d: asks %v, reasoned %v", step, asks, reasoned)
		}
		if held := string(u.sse.line) + string(u.body); strings.Contains(held, "SECRET") {
			t.Fatalf("step %d: the reader holds content: %q", step, held)
		}
	}
	// An answer that did not reason says so; one that asked for nothing asks for nothing.
	u := newUsageReader(sseType, "")
	_, _ = u.Write(anthropicFixture(t, "stream.sse"))
	u.result()
	if asks, reasoned := u.asked(); len(asks) != 0 || reasoned == nil || *reasoned {
		t.Errorf("the plain fixture: asks %v, reasoned %v", asks, reasoned)
	}
	// A whole JSON answer is read the same way.
	u = newUsageReader(jsonType, "")
	_, _ = u.Write([]byte(`{"model":"m","content":[{"type":"thinking","thinking":"SECRET"},{"type":"tool_use","id":"toolu_J","name":"Read","input":{"file_path":"/SECRET"}}],"usage":{"input_tokens":1,"output_tokens":2}}`))
	u.result()
	if asks, reasoned := u.asked(); !slices.Equal(asks, []string{"toolu_J"}) || reasoned == nil || !*reasoned {
		t.Errorf("a JSON answer: asks %v, reasoned %v", asks, reasoned)
	}
	// An answer that could not be read says nothing about reasoning: not known is not "did not".
	u = newUsageReader("text/plain", "")
	_, _ = u.Write([]byte("hello"))
	u.result()
	if asks, reasoned := u.asked(); len(asks) != 0 || reasoned != nil {
		t.Errorf("an unreadable answer: asks %v, reasoned %v", asks, reasoned)
	}
	// A stream cut off before its end keeps the asks it saw, and does not claim to know the rest.
	u = newUsageReader(sseType, "")
	_, _ = u.Write([]byte(askingStream[:strings.Index(askingStream, "toolu_01B")+40]))
	u.result()
	if asks, reasoned := u.asked(); len(asks) == 0 || asks[0] != "toolu_01A" || reasoned == nil || !*reasoned {
		t.Errorf("a cut stream that had reasoned: asks %v, reasoned %v", asks, reasoned)
	}
	// Cut before any reasoning was seen: it may have come later, so nothing is said.
	u = newUsageReader(sseType, "")
	_, _ = u.Write([]byte(askingStream[:strings.Index(askingStream, "content_block_start")]))
	u.result()
	if _, reasoned := u.asked(); reasoned != nil {
		t.Errorf("a stream cut before its content: reasoned %v, want unknown", *reasoned)
	}
	// A block of an unexpected shape costs that block and never the token figures.
	u = newUsageReader(jsonType, "")
	_, _ = u.Write([]byte(`{"model":"m","content":[{"type":"tool_use","id":7},{"type":"tool_use","id":"toolu_K"}],"usage":{"input_tokens":1,"output_tokens":2}}`))
	_, usage, known := u.result()
	if asks, _ := u.asked(); !known || usage.OutputTokens != 2 || !slices.Equal(asks, []string{"toolu_K"}) {
		t.Errorf("an odd block: usage %+v known %v asks %v", usage, known, asks)
	}
}

// sseOf builds an event stream from (event, data) pairs, each ended by a blank line.
func sseOf(events ...[2]string) []byte {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", e[0], e[1])
	}
	return []byte(b.String())
}

const startWithSplit = `{"type":"message_start","message":{"model":"claude-opus-5-5","usage":{"input_tokens":10,"cache_creation_input_tokens":1000,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":900},"output_tokens":1}}}`
const finalDelta = `{"type":"message_delta","usage":{"output_tokens":5}}`

// Anthropic and Vertex split cache writes by lifetime; the one-hour part is kept beside the total, since the two
// are priced apart. A total with no split, or a split that does not add up to it, leaves the lifetime unknown.
func TestUsageReader_CacheWriteLifetime(t *testing.T) {
	for name, tc := range map[string]struct {
		start     string
		wantSplit bool
		want1h    int
	}{
		"split":           {startWithSplit, true, 900},
		"all five-min":    {strings.Replace(strings.Replace(startWithSplit, `"ephemeral_5m_input_tokens":100`, `"ephemeral_5m_input_tokens":1000`, 1), `"ephemeral_1h_input_tokens":900`, `"ephemeral_1h_input_tokens":0`, 1), true, 0},
		"all one-hour":    {strings.Replace(strings.Replace(startWithSplit, `"ephemeral_5m_input_tokens":100`, `"ephemeral_5m_input_tokens":0`, 1), `"ephemeral_1h_input_tokens":900`, `"ephemeral_1h_input_tokens":1000`, 1), true, 1000},
		"no split":        {strings.Replace(startWithSplit, `,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":900}`, ``, 1), false, 0},
		"does not add up": {strings.Replace(startWithSplit, `"ephemeral_1h_input_tokens":900`, `"ephemeral_1h_input_tokens":800`, 1), false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUsageReader(sseType, "")
			feed(t, u, sseOf([2]string{"message_start", tc.start}, [2]string{"message_delta", finalDelta}, [2]string{"message_stop", `{"type":"message_stop"}`}), 37)
			_, usage, known := u.result()
			if !known || usage.CacheCreationInputTokens != 1000 || usage.cacheWriteSplit != tc.wantSplit || usage.cacheWrite1h != tc.want1h {
				t.Fatalf("usage %+v; want total 1000, split %v, one-hour %d", usage, tc.wantSplit, tc.want1h)
			}
		})
	}
	// A whole JSON answer carries the split the same way.
	u := newUsageReader(jsonType, "")
	feed(t, u, []byte(`{"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":10,"output_tokens":3,"cache_creation_input_tokens":50,"cache_creation":{"ephemeral_5m_input_tokens":20,"ephemeral_1h_input_tokens":30}}}`), 1<<20)
	if _, usage, _ := u.result(); !usage.cacheWriteSplit || usage.cacheWrite1h != 30 || usage.partial {
		t.Fatalf("JSON answer: %+v", usage)
	}
}

// Partial: some usage arrived and the final figures never did. A stream cut after message_start is partial; one
// whose final message_delta came, but whose message_stop was lost, has its whole accounting and is not.
func TestUsageReader_PartialUsage(t *testing.T) {
	u := newUsageReader(sseType, "")
	feed(t, u, sseOf([2]string{"message_start", startWithSplit}), 64)
	if _, usage, known := u.result(); !known || !usage.partial {
		t.Fatalf("cut after message_start: known %v, %+v; want partial", known, usage)
	}
	u = newUsageReader(sseType, "")
	feed(t, u, sseOf([2]string{"message_start", startWithSplit}, [2]string{"message_delta", finalDelta}), 64)
	if _, usage, known := u.result(); !known || usage.partial || usage.OutputTokens != 5 {
		t.Fatalf("final usage, no stop: known %v, %+v; want whole", known, usage)
	}
	if u.complete() {
		t.Error("a stream with no message_stop is still not complete as an answer")
	}
	// No usage at all is unknown, not partial.
	u = newUsageReader(sseType, "")
	feed(t, u, sseOf([2]string{"ping", `{"type":"ping"}`}), 64)
	if _, usage, known := u.result(); known || usage.partial {
		t.Fatalf("no usage: known %v, %+v; want unknown and not partial", known, usage)
	}
}

// A message_delta's usage is final only when it holds the output count; one without it leaves the call partial.
// A split with a negative part is not a split.
func TestUsageReader_FinalNeedsTheOutputCountAndSplitsAreNotNegative(t *testing.T) {
	u := newUsageReader(sseType, "")
	feed(t, u, sseOf([2]string{"message_start", startWithSplit}, [2]string{"message_delta", `{"type":"message_delta","usage":{"input_tokens":10}}`}), 64)
	if _, usage, _ := u.result(); !usage.partial {
		t.Fatalf("delta with no output count: %+v; want partial", usage)
	}
	negative := strings.Replace(strings.Replace(startWithSplit, `"ephemeral_5m_input_tokens":100`, `"ephemeral_5m_input_tokens":1100`, 1), `"ephemeral_1h_input_tokens":900`, `"ephemeral_1h_input_tokens":-100`, 1)
	u = newUsageReader(sseType, "")
	feed(t, u, sseOf([2]string{"message_start", negative}, [2]string{"message_delta", finalDelta}), 64)
	if _, usage, _ := u.result(); usage.cacheWriteSplit {
		t.Fatalf("negative part: %+v; want no split", usage)
	}
}

// An answer that consulted the advisor reports the advisor's tokens in usage.iterations, entries of type
// advisor_message naming their model; the top-level usage is the executor's alone. Each message_delta restates the
// whole list, so the last one read is the count, never a sum across deltas.
func TestUsageReader_AdvisorIterations(t *testing.T) {
	iterations := `"iterations":[` +
		`{"type":"message","input_tokens":10,"output_tokens":2},` +
		`{"type":"advisor_message","model":"claude-fable-5-2","input_tokens":30000,"cache_read_input_tokens":1000,"cache_creation_input_tokens":200,"output_tokens":700},` +
		`{"type":"message","input_tokens":5,"output_tokens":3},` +
		`{"type":"advisor_message","model":"claude-fable-5-2","input_tokens":31000,"cache_read_input_tokens":30000,"cache_creation_input_tokens":0,"output_tokens":500}]`
	firstDelta := `{"type":"message_delta","usage":{"output_tokens":2,"iterations":[{"type":"message","input_tokens":10,"output_tokens":2},{"type":"advisor_message","model":"claude-fable-5-2","input_tokens":30000,"cache_read_input_tokens":1000,"cache_creation_input_tokens":200,"output_tokens":700}]}}`
	lastDelta := `{"type":"message_delta","usage":{"output_tokens":5,` + iterations + `}}`
	want := advisorUsage{Model: "claude-fable-5-2", Calls: 2, InputTokens: 61000, CacheReadInputTokens: 31000, CacheCreationInputTokens: 200, OutputTokens: 1200}

	u := newUsageReader(sseType, "")
	feed(t, u, sseOf([2]string{"message_start", startWithSplit}, [2]string{"message_delta", firstDelta}, [2]string{"message_delta", lastDelta},
		[2]string{"message_stop", `{"type":"message_stop"}`}), 41)
	_, usage, known := u.result()
	if !known || usage.advisor != want {
		t.Fatalf("stream: known %v, advisor %+v; want %+v", known, usage.advisor, want)
	}
	if usage.OutputTokens != 5 {
		t.Errorf("the executor's own figures must stay the top level's: output %d, want 5", usage.OutputTokens)
	}

	u = newUsageReader(jsonType, "")
	feed(t, u, []byte(`{"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":15,"output_tokens":5,`+iterations+`}}`), 1<<20)
	if _, usage, _ := u.result(); usage.advisor != want {
		t.Fatalf("JSON answer: advisor %+v; want %+v", usage.advisor, want)
	}

	// No advisor call: nothing for the advisor, with or without an iterations list.
	for name, body := range map[string]string{
		"no iterations":   `{"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":15,"output_tokens":5}}`,
		"executor only":   `{"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":15,"output_tokens":5,"iterations":[{"type":"message","input_tokens":15,"output_tokens":5}]}}`,
		"unknown entries": `{"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":15,"output_tokens":5,"iterations":[{"type":"something_new","input_tokens":9}]}}`,
	} {
		u = newUsageReader(jsonType, "")
		feed(t, u, []byte(body), 1<<20)
		if _, usage, _ := u.result(); usage.advisor != (advisorUsage{}) {
			t.Errorf("%s: advisor %+v; want none", name, usage.advisor)
		}
	}

	// Advisor calls on two models in one answer cannot be priced as one: the model is left empty, the counts kept.
	u = newUsageReader(jsonType, "")
	feed(t, u, []byte(`{"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":15,"output_tokens":5,"iterations":[`+
		`{"type":"advisor_message","model":"claude-fable-5-2","input_tokens":100,"output_tokens":10},`+
		`{"type":"advisor_message","model":"claude-opus-5-5","input_tokens":100,"output_tokens":10}]}}`), 1<<20)
	if _, usage, _ := u.result(); usage.advisor.Model != "" || usage.advisor.Calls != 2 || usage.advisor.InputTokens != 200 {
		t.Fatalf("two advisor models: %+v; want no model, 2 calls, 200 in", usage.advisor)
	}
}

// An iterations list of a shape the reader does not know costs the advisor figures only, never the session
// model's own usage around it.
func TestUsageReader_UnexpectedIterationsKeepTheUsage(t *testing.T) {
	for name, iterations := range map[string]string{
		"not a list":       `"iterations":{"type":"advisor_message"}`,
		"wrong count type": `"iterations":[{"type":"advisor_message","model":"claude-fable-5-2","input_tokens":"many"}]`,
	} {
		u := newUsageReader(jsonType, "")
		feed(t, u, []byte(`{"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":15,"output_tokens":5,`+iterations+`}}`), 1<<20)
		_, usage, known := u.result()
		if !known || usage.InputTokens != 15 || usage.OutputTokens != 5 || usage.advisor != (advisorUsage{}) {
			t.Errorf("%s: known %v, %+v; want the top-level usage kept and no advisor", name, known, usage)
		}
	}
}

// A later event whose iterations are null says nothing new: the advisor figures read before it stay.
func TestUsageReader_NullIterationsKeepTheLastReading(t *testing.T) {
	first := `{"type":"message_delta","usage":{"output_tokens":2,"iterations":[{"type":"advisor_message","model":"claude-fable-5-2","input_tokens":100,"output_tokens":10}]}}`
	later := `{"type":"message_delta","usage":{"output_tokens":5,"iterations":null}}`
	u := newUsageReader(sseType, "")
	feed(t, u, sseOf([2]string{"message_start", startWithSplit}, [2]string{"message_delta", first}, [2]string{"message_delta", later},
		[2]string{"message_stop", `{"type":"message_stop"}`}), 64)
	if _, usage, _ := u.result(); usage.advisor.Calls != 1 || usage.advisor.InputTokens != 100 {
		t.Fatalf("advisor %+v; want the reading before the null kept", usage.advisor)
	}
}
