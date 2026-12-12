package controller

import (
	"reflect"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// A call's span says how big its request was, how many images it carried and how long it took to go out, so a
// screen can tell a slow upload from a slow model. An upload the proxy did not time is left out, not shown as 0.
func TestSessionWaterfall_RequestSizeAndUpload(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	upload := int64(19_000)
	call := func(id string, at time.Time) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: "s-img", Agent: ledger.AgentRoot, Turn: "1", Call: id, At: at,
			RequestModel: "claude-opus-5-5", ResponseModel: "claude-opus-5-5", Engine: "anthropic", TTFBMillis: 24_000, DurationMs: 30_000,
			Outcome: ledger.OutcomeOK}
	}
	timed, untimed := call("m1", now), call("m2", now.Add(time.Minute))
	timed.RequestBytes, timed.RequestSentBytes, timed.Images, timed.UploadMillis = 50_000_000, 36_500_000, 178, &upload
	untimed.Engine, untimed.RequestBytes, untimed.Images = "codex", 40_000, 1
	dir := meterLedger(t, timed, untimed)

	act, err := SessionWaterfall(dir, "s-img")
	if err != nil {
		t.Fatal(err)
	}
	if len(act.Spans) != 2 {
		t.Fatalf("spans %+v", act.Spans)
	}
	if s := act.Spans[0]; s.RequestBytes != 50_000_000 || s.Images != 178 || s.UploadMs == nil || *s.UploadMs != 19_000 {
		t.Errorf("timed span: %d bytes, %d images, upload %v; want 50000000, 178, 19000 ms", s.RequestBytes, s.Images, s.UploadMs)
	}
	if s := act.Spans[0]; s.Request != "request 50.0 MB (36.5 MB sent compressed), 178 images, uploaded in 19.0s" || s.SentBytes != 36_500_000 {
		t.Errorf("timed span's line %q", s.Request)
	}
	if s := act.Spans[1]; s.RequestBytes != 40_000 || s.Images != 1 || s.UploadMs != nil {
		t.Errorf("untimed span: %d bytes, %d images, upload %v; want 40000, 1, none", s.RequestBytes, s.Images, s.UploadMs)
	}

	report, err := Timeline(dir, "s-img")
	if err != nil {
		t.Fatal(err)
	}
	if e := report.Entries[0]; e.RequestBytes != 50_000_000 || e.Images != 178 || e.UploadMs == nil || *e.UploadMs != 19_000 {
		t.Errorf("timeline entry: %d bytes, %d images, upload %v", e.RequestBytes, e.Images, e.UploadMs)
	}
}

// A request that went out compressed says what it was and what was sent.
func TestRequestLine_Compressed(t *testing.T) {
	upload := int64(20_000)
	got := RequestLine(RequestSize{Bytes: 50_100_000, Sent: 36_600_000, Images: 178, UploadMs: &upload})
	if want := "request 50.1 MB (36.6 MB sent compressed), 178 images, uploaded in 20.0s"; got != want {
		t.Errorf("RequestLine = %q, want %q", got, want)
	}
}

func TestRequestLine(t *testing.T) {
	ms := func(n int64) *int64 { return &n }
	cases := []struct {
		name   string
		bytes  int64
		images int
		upload *int64
		want   string
	}{
		{"nothing recorded", 0, 0, nil, ""},
		{"small, no images, not timed", 900, 0, nil, "request 900 B"},
		{"kilobytes", 41_500, 0, ms(12), "request 41.5 KB, uploaded in 12ms"},
		{"one image", 2_000_000, 1, ms(950), "request 2.0 MB, 1 image, uploaded in 950ms"},
		{"two images", 2_000_000, 2, nil, "request 2.0 MB, 2 images"},
		{"the slow session", 50_100_000, 178, ms(27_400), "request 50.1 MB, 178 images, uploaded in 27.4s"},
		{"a timed upload of zero", 300, 0, ms(0), "request 300 B, uploaded in 0ms"},
		{"just under a kilobyte", 999, 0, nil, "request 999 B"},
		{"exactly a kilobyte", 1_000, 0, nil, "request 1.0 KB"},
		{"just under a megabyte", 999_999, 0, nil, "request 1000.0 KB"},
		{"exactly a megabyte", 1_000_000, 0, nil, "request 1.0 MB"},
		{"just under a second", 600, 0, ms(999), "request 600 B, uploaded in 999ms"},
		{"exactly a second", 600, 0, ms(1_000), "request 600 B, uploaded in 1.0s"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RequestLine(RequestSize{Bytes: c.bytes, Images: c.images, UploadMs: c.upload}); got != c.want {
				t.Errorf("RequestLine = %q, want %q", got, c.want)
			}
		})
	}
}

func uploadCall(session, call string, at time.Time, bytes int64, images int, uploadMs *int64) ledger.Line {
	return ledger.Line{Kind: ledger.KindModelCall, Session: session, Agent: ledger.AgentRoot, Turn: "1", Call: call, At: at,
		RequestModel: "claude-opus-5-5", ResponseModel: "claude-opus-5-5", Engine: "anthropic", Outcome: ledger.OutcomeOK,
		RequestBytes: bytes, Images: images, UploadMillis: uploadMs}
}

func sent(l ledger.Line, n int64) ledger.Line {
	l.RequestSentBytes = n
	return l
}

func TestSlowUploads(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ms := func(n int64) *int64 { return &n }
	dir := meterLedger(t,
		uploadCall("54c6c510-slow", "m1", now.Add(-30*time.Minute), 50_000_000, 177, ms(26_000)),
		sent(uploadCall("54c6c510-slow", "m2", now.Add(-20*time.Minute), 50_100_000, 178, ms(27_400)), 36_600_000), // the slowest, not the first
		uploadCall("b70a5086-fast", "m3", now.Add(-10*time.Minute), 3_500_000, 0, ms(1_200)),
		uploadCall("a1000000-edge", "m6", now.Add(-9*time.Minute), 9_000_000, 0, ms(5_000)),  // exactly the line: slow
		uploadCall("a2000000-edge", "m7", now.Add(-8*time.Minute), 9_000_000, 0, ms(4_999)),  // just under: not
		uploadCall("c0dex000-none", "m4", now.Add(-5*time.Minute), 40_000, 1, nil),           // not timed: not counted
		uploadCall("01d00000-old", "m5", now.Add(-2*time.Hour), 90_000_000, 300, ms(60_000)), // before the window
		uploadCall("7ie00000-same", "m8", now.Add(-4*time.Minute), 1_000, 0, ms(27_400)),     // as slow as m2, later: m2 stays
	)
	report, err := SlowUploads(dir, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := UploadReport{Timed: 6, Slow: 4, Slowest: UploadCall{Session: "54c6c510-slow", Bytes: 50_100_000, Sent: 36_600_000, Images: 178, UploadMs: 27_400}}
	if report != want {
		t.Fatalf("report %+v\nwant   %+v", report, want)
	}
}

func TestSlowUploads_NoLedger(t *testing.T) {
	report, err := SlowUploads(t.TempDir(), time.Time{})
	if err != nil || report != (UploadReport{}) {
		t.Fatalf("report %+v, err %v; want an empty report", report, err)
	}
}

func TestUploadFinding(t *testing.T) {
	slowest := UploadCall{Session: "54c6c510-8c95-449c-bd55-f2c771073d63", Bytes: 50_100_000, Images: 178, UploadMs: 27_400}
	cases := []struct {
		name   string
		report *UploadReport
		want   []ProxyFinding
	}{
		{"not read", nil, nil},
		{"nothing timed", &UploadReport{}, nil},
		{"all quick", &UploadReport{Timed: 40, Slowest: UploadCall{Session: "b70a5086", Bytes: 3_500_000, UploadMs: 1_200}},
			[]ProxyFinding{{ID: "uploads", Level: FindingOK, Detail: "requests go out quickly: the slowest of 40 in the last hour took 1.2s"}}},
		{"some slow", &UploadReport{Timed: 40, Slow: 2, Slowest: slowest},
			[]ProxyFinding{{ID: "uploads", Level: FindingWarn,
				Detail: "2 of 40 requests in the last hour took 5s or more to send; the slowest, session 54c6c510-8c95: request 50.1 MB, 178 images, uploaded in 27.4s",
				Fix:    "images are sent again with every call of a conversation: /compact that session, or paste smaller screenshots"}}},
		// No images: what made it slow is not known, so no remedy is offered.
		{"slow without images", &UploadReport{Timed: 3, Slow: 1, Slowest: UploadCall{Session: "b70a5086", Bytes: 900_000, UploadMs: 6_000}},
			[]ProxyFinding{{ID: "uploads", Level: FindingWarn,
				Detail: "1 of 3 requests in the last hour took 5s or more to send; the slowest, session b70a5086: request 900.0 KB, uploaded in 6.0s"}}},
		{"compressed", &UploadReport{Timed: 1, Slow: 1, Slowest: UploadCall{Session: "b70a5086", Bytes: 50_100_000, Sent: 36_600_000, Images: 178, UploadMs: 20_000}},
			[]ProxyFinding{{ID: "uploads", Level: FindingWarn,
				Detail: "1 of 1 requests in the last hour took 5s or more to send; the slowest, session b70a5086: request 50.1 MB (36.6 MB sent compressed), 178 images, uploaded in 20.0s",
				Fix:    "images are sent again with every call of a conversation: /compact that session, or paste smaller screenshots"}}},
		{"slowest has no session", &UploadReport{Timed: 1, Slow: 1, Slowest: UploadCall{Bytes: 50_100_000, Images: 3, UploadMs: 27_400}},
			[]ProxyFinding{{ID: "uploads", Level: FindingWarn,
				Detail: "1 of 1 requests in the last hour took 5s or more to send; the slowest, a call with no session: request 50.1 MB, 3 images, uploaded in 27.4s",
				Fix:    "images are sent again with every call of a conversation: /compact that session, or paste smaller screenshots"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := uploadFinding(ProxyFacts{Uploads: c.report})
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("finding\n%+v\nwant\n%+v", got, c.want)
			}
		})
	}
	// A check that could not be read says so, rather than passing for one that found nothing.
	got := uploadFinding(ProxyFacts{UploadsError: "database is locked"})
	want := []ProxyFinding{{ID: "uploads", Level: FindingWarn, Detail: "how long requests took to go out could not be checked: database is locked"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read error: %+v", got)
	}
	// DiagnoseProxy carries it.
	found := false
	for _, f := range DiagnoseProxy(ProxyFacts{Answers: ProxyNoAnswer, Uploads: &UploadReport{Timed: 1, Slow: 1, Slowest: slowest}}) {
		found = found || f.ID == "uploads"
	}
	if !found {
		t.Error("DiagnoseProxy left out the uploads finding")
	}
}
