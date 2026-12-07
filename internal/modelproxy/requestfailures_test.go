package modelproxy

import (
	"path/filepath"
	"testing"
	"time"
)

func TestReadRequestFailures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.jsonl")
	log, err := OpenRequestLog(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, r := range []Record{
		{At: now.Add(-50 * time.Minute), Outcome: "forwarded", Detail: "anthropic", Status: 429, Error: "upstream_error"},
		{At: now.Add(-10 * time.Minute), Outcome: "forwarded", Detail: "anthropic", Status: 429, Error: "upstream_error"},
		{At: now.Add(-5 * time.Minute), Outcome: "forwarded", Detail: "anthropic", Status: 200},
		{At: now.Add(-4 * time.Minute), Outcome: "new_session", Status: 200},
		{At: now.Add(-3 * time.Minute), Outcome: "new_session", Status: 502, Error: "codex_failed"},
		{At: now.Add(-3 * time.Hour), Outcome: "forwarded", Detail: "anthropic", Status: 401, Error: "upstream_error"}, // outside the window
	} {
		log.Record(r)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	total, failures, incomplete, err := ReadRequestFailures(path, time.Hour, now)
	if err != nil || incomplete || total != 5 || len(failures) != 2 {
		t.Fatalf("total %d, %+v, %v", total, failures, err)
	}
	if f := failures[0]; f.Engine != "anthropic" || f.Status != 429 || f.Count != 2 || !f.LastAt.Equal(now.Add(-10*time.Minute)) {
		t.Errorf("first = %+v", f)
	}
	if f := failures[1]; f.Engine != "codex" || f.Status != 502 || f.Error != "codex_failed" || f.Count != 1 {
		t.Errorf("second = %+v", f)
	}
	// A history that does not exist yet is said, as the stats command says it.
	if _, _, _, err := ReadRequestFailures(filepath.Join(t.TempDir(), "none.jsonl"), time.Hour, now); err == nil {
		t.Error("no file gave no error")
	}
}

// Failures with another error type or field are another kind of failure, so each is counted and said apart.
func TestReadRequestFailures_ByErrorTypeAndField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.jsonl")
	log, err := OpenRequestLog(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, r := range []Record{
		{At: now.Add(-3 * time.Minute), Outcome: "forwarded", Detail: "vertex", Status: 400, Error: "upstream_error", UpstreamType: "invalid_request_error", UpstreamAt: "messages.3.content.0"},
		{At: now.Add(-2 * time.Minute), Outcome: "forwarded", Detail: "vertex", Status: 400, Error: "upstream_error", UpstreamType: "invalid_request_error", UpstreamAt: "messages.3.content.0"},
		{At: now.Add(-1 * time.Minute), Outcome: "forwarded", Detail: "vertex", Status: 400, Error: "upstream_error", UpstreamType: "invalid_request_error", UpstreamAt: "tools.2"},
	} {
		log.Record(r)
	}
	_ = log.Close()
	_, failures, _, err := ReadRequestFailures(path, time.Hour, now)
	if err != nil || len(failures) != 2 {
		t.Fatalf("%+v %v", failures, err)
	}
	if f := failures[0]; f.Count != 2 || f.UpstreamType != "invalid_request_error" || f.UpstreamAt != "messages.3.content.0" {
		t.Errorf("first = %+v", f)
	}
	if f := failures[1]; f.Count != 1 || f.UpstreamAt != "tools.2" {
		t.Errorf("second = %+v", f)
	}
}

// An attempt the proxy sent again is not a failed request in the status or stats summaries: its request was
// answered by the next attempt. A refusal that reached the session still is.
func TestSummaries_RetriedAttemptsAreNotFailures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.jsonl")
	log, err := OpenRequestLog(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, r := range []Record{
		{At: now.Add(-3 * time.Minute), Outcome: "forwarded", Detail: "vertex", Status: 400, Error: "upstream_error", Retried: true},
		{At: now.Add(-3 * time.Minute), Outcome: "forwarded", Detail: "vertex", Status: 200},
		{At: now.Add(-2 * time.Minute), Outcome: "forwarded", Detail: "vertex", Status: 400, Error: "upstream_error"},
	} {
		log.Record(r)
	}
	_ = log.Close()
	passed, err := ReadPassedOn(path, now.Add(-time.Hour))
	if err != nil || len(passed) != 1 || passed[0].Count != 3 || passed[0].Failed != 1 {
		t.Errorf("passed on: %+v %v", passed, err)
	}
	stats, err := ReadRequestStats(path, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, o := range stats.Outcomes {
		failed += o.Failed
	}
	if failed != 1 {
		t.Errorf("stats count %d failed, want 1: %+v", failed, stats.Outcomes)
	}
}
