package controller

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const oldJob = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.azaalouk.aimux-collect</string>
	<key>ProgramArguments</key>
	<array>
		<string>/Users/me/.aimux/services/collector/aimux</string>
		<string>collect</string>
	</array>
</dict>
</plist>
`

// A job under a former name is moved: the file under the new name holds the new label and the same program,
// the new job answers, and the old one is stopped and its file removed.
func TestMoveJob_MovesAndRestarts(t *testing.T) {
	dir := t.TempDir()
	from, to := &fileJob{path: filepath.Join(dir, "old.plist")}, &fileJob{path: filepath.Join(dir, "new.plist")}
	if err := os.WriteFile(from.path, []byte(oldJob), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = from.Reload()
	moved, err := MoveJob(context.Background(), from, to, "com.aimux.collector", to.probe(), time.Second)
	if err != nil || !moved {
		t.Fatalf("moved %v, err %v", moved, err)
	}
	got, err := os.ReadFile(to.path)
	if err != nil || !strings.Contains(string(got), "<string>com.aimux.collector</string>") || !strings.Contains(string(got), "<string>collect</string>") {
		t.Fatalf("the new job file: %v\n%s", err, got)
	}
	if loaded, _ := to.Loaded(); !loaded {
		t.Error("the moved job is not running")
	}
	if _, err := os.Stat(from.path); !os.IsNotExist(err) {
		t.Errorf("the old job file is still there: %v", err)
	}
	if loaded, _ := from.Loaded(); loaded {
		t.Error("the old job still runs")
	}
}

// A moved job that does not answer is taken away again and the old one runs as before.
func TestMoveJob_PutsTheOldOneBack(t *testing.T) {
	dir := t.TempDir()
	from, to := &fileJob{path: filepath.Join(dir, "old.plist")}, &fileJob{path: filepath.Join(dir, "new.plist")}
	// "broken=" keeps the service a job starts from coming up, as an engine it cannot start with would.
	if err := os.WriteFile(from.path, []byte(strings.Replace(oldJob, "<string>collect</string>", "<string>collect</string>\n\t\t<string>--x=broken=</string>", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	moved, err := MoveJob(context.Background(), from, to, "com.aimux.collector", to.probe(), 300*time.Millisecond)
	if err == nil || moved {
		t.Fatalf("a move whose job does not answer: moved %v, err %v", moved, err)
	}
	if _, err := os.Stat(to.path); !os.IsNotExist(err) {
		t.Errorf("the job under the new name was left behind: %v", err)
	}
	if data, err := os.ReadFile(from.path); err != nil || !strings.Contains(string(data), "com.azaalouk.aimux-collect") {
		t.Errorf("the old job file was not kept: %v", err)
	}
	if from.count() == 0 {
		t.Error("the old job was not started again")
	}
}

// Nothing is moved when there is no job under the former name, or a job under the new name already: the new
// one is never written over.
func TestMoveJob_LeavesWhatItShould(t *testing.T) {
	dir := t.TempDir()
	from, to := &fileJob{path: filepath.Join(dir, "old.plist")}, &fileJob{path: filepath.Join(dir, "new.plist")}
	if moved, err := MoveJob(context.Background(), from, to, "com.aimux.collector", to.probe(), time.Second); moved || err != nil {
		t.Errorf("with nothing to move: %v %v", moved, err)
	}
	if err := os.WriteFile(from.path, []byte(oldJob), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to.path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if moved, err := MoveJob(context.Background(), from, to, "com.aimux.collector", to.probe(), time.Second); moved || err != nil {
		t.Errorf("with a job under the new name: %v %v", moved, err)
	}
	if data, _ := os.ReadFile(to.path); string(data) != "mine" {
		t.Errorf("the job under the new name was written over: %q", data)
	}
}
