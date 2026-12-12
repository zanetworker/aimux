package controller

import (
	"reflect"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func compressedCall(call string, at time.Time, engine, how string, bytes, sent int64) ledger.Line {
	return ledger.Line{Kind: ledger.KindModelCall, Session: "s", Agent: ledger.AgentRoot, Turn: "1", Call: call, At: at,
		Engine: engine, Outcome: ledger.OutcomeOK, RequestBytes: bytes, RequestSentBytes: sent, Compression: how}
}

func TestCompressionSince(t *testing.T) {
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)
	dir := meterLedger(t,
		compressedCall("m1", now.Add(-50*time.Minute), "anthropic", "compressed", 2_000_000, 1_000_000),
		compressedCall("m2", now.Add(-40*time.Minute), "anthropic", "compressed", 2_000_000, 1_200_000),
		compressedCall("m3", now.Add(-30*time.Minute), "vertex", "retried_plain", 3_000_000, 0),
		compressedCall("m4", now.Add(-20*time.Minute), "vertex", "refused", 3_000_000, 0),
		compressedCall("m5", now.Add(-10*time.Minute), "anthropic", "no_gain", 1_500_000, 0),
		compressedCall("m6", now.Add(-5*time.Minute), "anthropic", "", 400_000, 0), // small: nothing to say
		// Compressed, but the upload never finished (an early refusal): counted, and kept out of the ratio.
		compressedCall("m8", now.Add(-4*time.Minute), "anthropic", "compressed", 3_000_000, 0),
		compressedCall("m7", now.Add(-2*time.Hour), "anthropic", "retried_plain", 9_000_000, 0), // before the window
	)
	got, err := CompressionSince(dir, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := CompressionReport{Large: 6, Compressed: 3, Bytes: 4_000_000, Sent: 2_200_000,
		Plain: map[string]int{"retried_plain": 1, "refused": 1, "no_gain": 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("report %+v\nwant   %+v", got, want)
	}
	if empty, err := CompressionSince(t.TempDir(), time.Time{}); err != nil || empty.Large != 0 {
		t.Errorf("no ledger: %+v, %v", empty, err)
	}
}

func TestCompressionFinding(t *testing.T) {
	at := time.Date(2026, 12, 12, 14, 2, 0, 0, time.UTC)
	fine := &CompressionReport{Large: 42, Compressed: 42, Bytes: 100_000_000, Sent: 52_000_000}
	cases := []struct {
		name  string
		facts ProxyFacts
		want  []ProxyFinding
	}{
		{"nothing read", ProxyFacts{}, nil},
		{"no large requests", ProxyFacts{Compression: &CompressionReport{}}, nil},
		{"all compressed", ProxyFacts{Compression: fine},
			[]ProxyFinding{{ID: "compression", Level: FindingOK, Detail: "requests of 1 MB or more in the last hour: 42 of 42 went compressed, to 52% of their size"}}},
		{"some went as they came", ProxyFacts{Compression: &CompressionReport{Large: 10, Compressed: 7, Bytes: 20_000_000, Sent: 10_000_000, Plain: map[string]int{"client": 2, "no_gain": 1}}},
			[]ProxyFinding{{ID: "compression", Level: FindingOK, Detail: "requests of 1 MB or more in the last hour: 7 of 10 went compressed, to 50% of their size; the rest as they came (client 2, no_gain 1)"}}},
		{"rounds to the nearest percent", ProxyFacts{Compression: &CompressionReport{Large: 3, Compressed: 3, Bytes: 3_000_000, Sent: 2_000_000}},
			[]ProxyFinding{{ID: "compression", Level: FindingOK, Detail: "requests of 1 MB or more in the last hour: 3 of 3 went compressed, to 67% of their size"}}},
		// Off in the ledger, and no live answer to say it still is: the history, not a verdict.
		{"off, nothing live", ProxyFacts{Compression: &CompressionReport{Large: 3, Plain: map[string]int{"off": 3}}},
			[]ProxyFinding{{ID: "compression", Level: FindingOK, Detail: "requests of 1 MB or more in the last hour: 0 of 3 went compressed; the rest as they came (off 3)"}}},
		{"turned off", ProxyFacts{Compression: &CompressionReport{Large: 3, Plain: map[string]int{"off": 3}}, CompressionStates: []CompressionState{{Engine: "anthropic", Off: true}}},
			[]ProxyFinding{{ID: "compression", Level: FindingOK, Detail: "compression is turned off (request_gzip: false): 3 requests of 1 MB or more in the last hour went as they came"}}},
		{"an upstream refused", ProxyFacts{Compression: &CompressionReport{Large: 4, Compressed: 2, Bytes: 4_000_000, Sent: 2_000_000, Plain: map[string]int{"retried_plain": 1, "refused": 1}},
			CompressionStates: []CompressionState{{Engine: "anthropic"}, {Engine: "vertex", RefusedAt: at}}},
			[]ProxyFinding{{ID: "compression", Level: FindingWarn,
				Detail: "vertex refused a compressed request at 14:02 UTC and gets requests as they came until the proxy restarts; in the last hour 1 request was refused compressed and retried as it came and 1 went uncompressed because of the refusal; requests of 1 MB or more in the last hour: 2 of 4 went compressed, to 50% of their size; the rest as they came (refused 1, retried_plain 1)",
				Fix:    "if that upstream should take compressed requests, restart the model proxy; if it never will, set request_gzip: false under inference-proxy"}}},
		{"could not read", ProxyFacts{CompressionError: "database is locked"},
			[]ProxyFinding{{ID: "compression", Level: FindingWarn, Detail: "how requests were compressed could not be checked: database is locked"}}},
		// The live refusal is still said when the ledger cannot be read.
		{"refused, ledger unreadable", ProxyFacts{CompressionError: "database is locked", CompressionStates: []CompressionState{{Engine: "vertex", RefusedAt: at}}},
			[]ProxyFinding{{ID: "compression", Level: FindingWarn,
				Detail: "vertex refused a compressed request at 14:02 UTC and gets requests as they came until the proxy restarts; how requests were compressed in the last hour could not be checked: database is locked",
				Fix:    "if that upstream should take compressed requests, restart the model proxy; if it never will, set request_gzip: false under inference-proxy"}}},
		// A refusal with no request since: nothing to count.
		{"refused, nothing since", ProxyFacts{Compression: &CompressionReport{}, CompressionStates: []CompressionState{{Engine: "vertex", RefusedAt: at}}},
			[]ProxyFinding{{ID: "compression", Level: FindingWarn,
				Detail: "vertex refused a compressed request at 14:02 UTC and gets requests as they came until the proxy restarts",
				Fix:    "if that upstream should take compressed requests, restart the model proxy; if it never will, set request_gzip: false under inference-proxy"}}},
		// Large requests, none compressed: no ratio to give.
		{"none compressed", ProxyFacts{Compression: &CompressionReport{Large: 2, Plain: map[string]int{"client": 2}}},
			[]ProxyFinding{{ID: "compression", Level: FindingOK, Detail: "requests of 1 MB or more in the last hour: 0 of 2 went compressed; the rest as they came (client 2)"}}},
		// Off in the last hour but on now (health says so): not "turned off".
		{"off then, on now", ProxyFacts{Compression: &CompressionReport{Large: 3, Plain: map[string]int{"off": 3}}, CompressionStates: []CompressionState{{Engine: "anthropic"}}},
			[]ProxyFinding{{ID: "compression", Level: FindingOK, Detail: "requests of 1 MB or more in the last hour: 0 of 3 went compressed; the rest as they came (off 3)"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := compressionFinding(c.facts); !reflect.DeepEqual(got, c.want) {
				t.Errorf("finding\n%+v\nwant\n%+v", got, c.want)
			}
		})
	}
	found := false
	for _, f := range DiagnoseProxy(ProxyFacts{Answers: ProxyNoAnswer, Compression: fine}) {
		found = found || f.ID == "compression"
	}
	if !found {
		t.Error("DiagnoseProxy left out the compression finding")
	}
}
