package controller

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRecordWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "windows.json")
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	see := func(session, model string, window, used int, at time.Time) (bool, error) {
		return RecordWindow(path, WindowSeen{Session: session, Model: model, Window: window, Used: used, At: at})
	}
	if none, err := ReadWindows(path); err != nil || len(none.Models) != 0 || len(none.Sessions) != 0 {
		t.Fatalf("no file: %+v %v", none, err)
	}
	if wrote, err := see("s1", "claude-opus-5-5[1m]", 1000000, 200000, now); err != nil || !wrote {
		t.Fatalf("first: %v %v", wrote, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", info, err)
	}
	// Nothing worth a write: the same model and window, under 1% more used, within a minute.
	if wrote, err := see("s1", "claude-opus-5-5[1m]", 1000000, 205000, now.Add(10*time.Second)); err != nil || wrote {
		t.Errorf("unchanged: %v %v", wrote, err)
	}
	// 1% of the window more, a minute passed, or another model: each is written.
	for i, s := range []struct {
		model        string
		window, used int
		at           time.Time
	}{
		{"claude-opus-5-5[1m]", 1000000, 215000, now.Add(20 * time.Second)},
		{"claude-opus-5-5[1m]", 1000000, 215500, now.Add(90 * time.Second)},
		{"claude-fable-5-2", 200000, 150000, now.Add(95 * time.Second)},
	} {
		if wrote, err := see("s1", s.model, s.window, s.used, s.at); err != nil || !wrote {
			t.Errorf("case %d: %v %v", i, wrote, err)
		}
	}
	// A report older than the one kept (two status lines racing) changes nothing.
	if wrote, err := see("s1", "claude-opus-5-5[1m]", 1000000, 1, now); err != nil || wrote {
		t.Errorf("older: %v %v", wrote, err)
	}
	// Another process holds the lock and does not let go: the report is dropped quickly, not waited for.
	held, err := os.OpenFile(path+".lock", os.O_RDWR, 0o600) // #nosec G304 -- a file in the test's temp folder
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a file descriptor
		t.Fatal(err)
	}
	began := time.Now()
	if wrote, err := see("s9", "claude-fable-5-2", 200000, 1, now.Add(3*time.Minute)); err == nil || wrote || time.Since(began) > 2*time.Second {
		t.Errorf("held lock: %v %v after %s", wrote, err, time.Since(began))
	}
	_ = held.Close()
	got, err := ReadWindows(path)
	if err != nil {
		t.Fatal(err)
	}
	if m := got.Models["claude-opus-5-5[1m]"]; m.Window != 1000000 || !m.At.Equal(now.Add(90*time.Second)) {
		t.Errorf("opus %+v", m)
	}
	if s := got.Sessions["s1"]; s.Model != "claude-fable-5-2" || s.Window != 200000 || s.Used != 150000 || len(got.Models) != 2 {
		t.Errorf("s1 %+v, models %d", s, len(got.Models))
	}
	// What cannot be a window is refused and nothing is written; a session seen over a day ago is dropped on the
	// next write, a model's window is kept.
	for _, bad := range []WindowSeen{{Session: "", Model: "m", Window: 5000, At: now}, {Session: "s2", Model: "", Window: 5000, At: now},
		{Session: "s2", Model: "m", Window: 0, At: now}, {Session: "s2", Model: "m", Window: 5000, Used: -1, At: now},
		{Session: "s2", Model: strings.Repeat("m", 300), Window: 5000, At: now}} {
		if wrote, err := RecordWindow(path, bad); err == nil || wrote {
			t.Errorf("%+v was taken", bad)
		}
	}
	if _, err := see("s3", "claude-fable-5-2", 200000, 1000, now.Add(26*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = ReadWindows(path)
	if _, kept := got.Sessions["s1"]; kept || len(got.Sessions) != 1 || len(got.Models) != 2 {
		t.Errorf("after a day: %+v", got)
	}
	// A file that is not ours is an error to read and is not written over.
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWindows(path); err == nil {
		t.Error("a broken file read without error")
	}
	if wrote, err := see("s4", "m", 5000, 1, now); err == nil || wrote {
		t.Error("a broken file was written over")
	}
}

// Sessions by how full their window is, the fullest first; only those seen lately.
func TestNearWindow(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	seen := SeenWindows{Sessions: map[string]SessionWindow{
		"full":  {Model: "claude-fable-5-2", Window: 200000, Used: 190000, At: now.Add(-time.Minute)},
		"half":  {Model: "codex:gpt-6.2-sol", Window: 475000, Used: 237500, At: now.Add(-2 * time.Minute)},
		"stale": {Model: "claude-fable-5-2", Window: 200000, Used: 199000, At: now.Add(-3 * time.Hour)},
	}}
	rows := NearWindow(seen, now, time.Hour)
	if len(rows) != 2 || rows[0].Session != "full" || rows[0].Percent != 95 || rows[0].Left != 10000 || rows[1].Session != "half" || rows[1].Percent != 50 {
		t.Errorf("%+v", rows)
	}
	if none := NearWindow(SeenWindows{}, now, time.Hour); none == nil || len(none) != 0 {
		t.Errorf("%+v", none)
	}
}
