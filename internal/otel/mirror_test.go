package otel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	collectorlogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
)

func sessionEvents(session string, at time.Time, n int) []*logspb.LogRecord {
	var out []*logspb.LogRecord
	for i := range n {
		out = append(out, logRecord("api_request", at.Add(time.Duration(i)*time.Millisecond), map[string]any{"session.id": session, "model": "claude-opus-5-5", "input_tokens": 100 + i}))
	}
	return out
}

// tokenPath is one token file per test, in its own folder.
var tokenPaths = map[string]string{}

func tokenPath(t *testing.T) string {
	t.Helper()
	if tokenPaths[t.Name()] == "" {
		tokenPaths[t.Name()] = filepath.Join(t.TempDir(), "aimux", "collector-replay.token")
	}
	return tokenPaths[t.Name()]
}

func startCollector(t *testing.T, keep int) (*Receiver, *SpanStore) {
	t.Helper()
	store := NewSpanStore()
	r := NewReceiverWithVersion(store, freePort(t), "test")
	if keep > 0 {
		if err := r.KeepForReplay(keep, tokenPath(t)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Stop)
	time.Sleep(50 * time.Millisecond)
	return r, store
}

// One receiver, shared: what the collector received is replayed into a reader's own store, and the reader then
// holds what it would have held had it received the events itself.
func TestMirror_AReaderHoldsWhatTheCollectorReceived(t *testing.T) {
	collector, collected := startCollector(t, 1<<20)
	now := time.Now()
	postLogs(t, collector.Port(), sessionEvents("s-before", now, 3)...)

	// A reader that opens later still gets what came before it.
	readerStore := NewSpanStore()
	reader := NewReceiver(readerStore, 0)
	mirror := &Mirror{URL: CollectorURL(collector.Port()), Into: reader, TokenPath: tokenPath(t)}
	if !mirror.Available(context.Background()) {
		t.Fatal("the collector keeps its requests and the mirror says it is not available")
	}
	if n, err := mirror.Poll(context.Background()); err != nil || n != 1 {
		t.Fatalf("first poll: %d requests, %v", n, err)
	}
	postLogs(t, collector.Port(), sessionEvents("s-after", now.Add(time.Second), 2)...)
	if n, err := mirror.Poll(context.Background()); err != nil || n != 1 {
		t.Fatalf("second poll: %d requests, %v; want only what is new", n, err)
	}
	if n, _ := mirror.Poll(context.Background()); n != 0 {
		t.Errorf("a third poll replayed %d requests again", n)
	}
	for _, session := range []string{"s-before", "s-after"} {
		want, got := collected.GetSpans(session), readerStore.GetSpans(session)
		if len(want) == 0 || len(got) != len(want) {
			t.Fatalf("%s: the collector holds %d spans, the reader %d", session, len(want), len(got))
		}
		for i := range want {
			if got[i].Name != want[i].Name || !got[i].Start.Equal(want[i].Start) || !reflect.DeepEqual(got[i].Attrs, want[i].Attrs) {
				t.Errorf("%s span %d: %+v\nwant %+v", session, i, got[i], want[i])
			}
		}
	}
	// The reader counts what it was given, as it counts what it receives.
	if _, logs, _ := reader.Stats(); logs != 2 {
		t.Errorf("the reader counted %d log requests, want 2", logs)
	}
	// What is replayed into a reader is not kept by it for anyone else, and reads are not themselves replayed.
	if _, logs, _ := collector.Stats(); logs != 2 {
		t.Errorf("the collector counted %d log requests after being read, want 2", logs)
	}
}

func TestMirror_ACollectorThatRestartedIsReadFromItsStart(t *testing.T) {
	first, _ := startCollector(t, 1<<20)
	port := first.Port()
	postLogs(t, port, sessionEvents("s-one", time.Now(), 1)...)
	readerStore := NewSpanStore()
	mirror := &Mirror{URL: CollectorURL(port), Into: NewReceiver(readerStore, 0), TokenPath: tokenPath(t)}
	if n, err := mirror.Poll(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	first.Stop()
	// While it is down a poll fails and says so; the reader keeps what it has.
	if _, err := mirror.Poll(context.Background()); err == nil {
		t.Error("a poll of a collector that is down reported no error")
	}
	second := NewReceiverWithVersion(NewSpanStore(), port, "test")
	if err := second.KeepForReplay(1<<20, tokenPath(t)); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ { // the port may take a moment to be free
		if err := second.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if resp, err := http.Get(CollectorURL(port) + "/health"); err == nil {
			_ = resp.Body.Close()
			break
		}
		if i > 20 {
			t.Fatal("the second collector never answered")
		}
	}
	defer second.Stop()
	postLogs(t, port, sessionEvents("s-two", time.Now(), 1)...)
	// The new collector numbers from one again: the reader must not wait for a number past its old place.
	if n, err := mirror.Poll(context.Background()); err != nil || n != 1 {
		t.Fatalf("after the restart: %d requests, %v", n, err)
	}
	if len(readerStore.GetSpans("s-one")) != 1 || len(readerStore.GetSpans("s-two")) != 1 {
		t.Errorf("the reader holds %d and %d spans", len(readerStore.GetSpans("s-one")), len(readerStore.GetSpans("s-two")))
	}
}

func TestReplay_BoundedAndForThisMachineOnly(t *testing.T) {
	// A receiver that was not asked to keep requests offers none: an older collector, or a TUI's own receiver.
	plain, _ := startCollector(t, 0)
	if (&Mirror{URL: CollectorURL(plain.Port()), Into: NewReceiver(NewSpanStore(), 0), TokenPath: tokenPath(t)}).Available(context.Background()) {
		t.Error("a receiver that keeps nothing is reported as available to read")
	}
	if (&Mirror{URL: CollectorURL(freePort(t)), Into: NewReceiver(NewSpanStore(), 0), TokenPath: tokenPath(t)}).Available(context.Background()) {
		t.Error("nothing listens there and the mirror says it is available")
	}

	// Kept up to a size: the oldest go first, and a reader that fell behind gets what is left.
	collector, _ := startCollector(t, 2000)
	for i := range 30 {
		postLogs(t, collector.Port(), sessionEvents(fmt.Sprintf("s-%02d", i), time.Now(), 1)...)
	}
	readerStore := NewSpanStore()
	mirror := &Mirror{URL: CollectorURL(collector.Port()), Into: NewReceiver(readerStore, 0), TokenPath: tokenPath(t)}
	n, err := mirror.Poll(context.Background())
	if err != nil || n == 0 || n >= 30 {
		t.Fatalf("%d requests kept within 2000 bytes, %v", n, err)
	}
	if len(readerStore.GetSpans("s-29")) != 1 || len(readerStore.GetSpans("s-00")) != 0 {
		t.Errorf("the newest is kept and the oldest dropped: s-29 %d, s-00 %d", len(readerStore.GetSpans("s-29")), len(readerStore.GetSpans("s-00")))
	}

	// What was received may hold prompts. It is handed to this machine only, whatever address the receiver
	// listens on, and only to a reader that holds the token: a file the owner alone can read.
	token, err := os.ReadFile(tokenPath(t)) //nolint:gosec // G304: the test's temp folder
	if info, statErr := os.Stat(tokenPath(t)); err != nil || statErr != nil || len(token) != 64 || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %d bytes, err %v %v", len(token), err, statErr)
	}
	for name, given := range map[string]string{"no token": "", "a wrong token": strings.Repeat("0", 64)} {
		req := httptest.NewRequest(http.MethodGet, "/v1/replay?after=0", nil)
		req.RemoteAddr = "127.0.0.1:5555"
		req.Header.Set(ReplayTokenHeader, given)
		rec := httptest.NewRecorder()
		collector.handleReplay(rec, req)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "epoch") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	// A reader that cannot read the token file is not served, and says the receiver is not available to it.
	stranger := &Mirror{URL: CollectorURL(collector.Port()), Into: NewReceiver(NewSpanStore(), 0), TokenPath: filepath.Join(t.TempDir(), "none")}
	if _, err := stranger.Poll(context.Background()); err == nil || stranger.Available(context.Background()) {
		t.Errorf("a reader with no token: err %v", err)
	}
	for addr, want := range map[string]int{"127.0.0.1:5555": http.StatusOK, "[::1]:5555": http.StatusOK, "192.168.1.20:5555": http.StatusForbidden, "10.0.0.7:5555": http.StatusForbidden} {
		req := httptest.NewRequest(http.MethodGet, "/v1/replay?after=0", nil)
		req.RemoteAddr = addr
		req.Header.Set(ReplayTokenHeader, string(token))
		rec := httptest.NewRecorder()
		collector.handleReplay(rec, req)
		if rec.Code != want {
			t.Errorf("a read from %s: %d, want %d", addr, rec.Code, want)
		}
		var page replayPage
		if want == http.StatusOK && (json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Epoch == "" || len(page.Requests) == 0) {
			t.Errorf("a read from %s: %s", addr, rec.Body.String())
		}
	}
	if h := receiverHealth(t, collector.Port()); !h.Replay {
		t.Errorf("health %+v does not say requests are kept", h)
	}
}

// A request too large to keep is still received whole by the collector itself.
func TestReplay_ALargeRequestIsStillReceivedWhole(t *testing.T) {
	collector, collected := startCollector(t, 1<<20)
	big := logRecord("user_prompt", time.Now(), map[string]any{"session.id": "s-big", "prompt": strings.Repeat("x", maxReplayBody+1024)})
	body, err := proto.Marshal(&collectorlogspb.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{big}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(CollectorURL(collector.Port())+"/v1/logs", "application/x-protobuf", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(collected.GetSpans("s-big")) != 1 {
		t.Fatalf("status %d, %d spans: the collector lost a request it could not keep for readers", resp.StatusCode, len(collected.GetSpans("s-big")))
	}
	mirror := &Mirror{URL: CollectorURL(collector.Port()), Into: NewReceiver(NewSpanStore(), 0), TokenPath: tokenPath(t)}
	if n, err := mirror.Poll(context.Background()); err != nil || n != 0 {
		t.Errorf("a reader was handed %d requests (err %v); the large one is not kept", n, err)
	}
}
