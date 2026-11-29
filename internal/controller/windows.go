package controller

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// The context window of a session, as its harness reports it. Codex writes its models' windows to a file; Claude
// Code decides a Claude model's window itself and writes it nowhere, but it tells its status line each session's
// window and how much of it is used. The status line hands that on (`aimux model proxy route --window --used`)
// and it is kept here: the last window seen per model, and how full each session was when last seen.

// WindowSeen is one report: a session on a model, the tokens its window takes and how many are used.
type WindowSeen struct {
	Session, Model string
	Window, Used   int
	At             time.Time
}

// ModelWindow is the window last seen for a model.
type ModelWindow struct {
	Window int       `json:"window"`
	At     time.Time `json:"at"`
}

// SessionWindow is how full a session was when last seen.
type SessionWindow struct {
	Model  string    `json:"model"`
	Window int       `json:"window"`
	Used   int       `json:"used"`
	At     time.Time `json:"at"`
}

// SeenWindows is the file.
type SeenWindows struct {
	Models   map[string]ModelWindow   `json:"models"`
	Sessions map[string]SessionWindow `json:"sessions"`
}

// A session not seen for this long is dropped from the file on the next write.
const sessionWindowKept = 24 * time.Hour

// ReadWindows reads the file. A missing file is nothing seen.
func ReadWindows(path string) (SeenWindows, error) {
	seen := SeenWindows{Models: map[string]ModelWindow{}, Sessions: map[string]SessionWindow{}}
	data, err := os.ReadFile(path) // #nosec G304 -- aimux's own file under the owner's home
	if errors.Is(err, os.ErrNotExist) {
		return seen, nil
	}
	if err != nil {
		return seen, err
	}
	if err := json.Unmarshal(data, &seen); err != nil {
		return seen, fmt.Errorf("%s is not a windows file: %w", path, err)
	}
	if seen.Models == nil {
		seen.Models = map[string]ModelWindow{}
	}
	if seen.Sessions == nil {
		seen.Sessions = map[string]SessionWindow{}
	}
	return seen, nil
}

// RecordWindow keeps a report. It is called on every draw of a status line, so it writes only when there is
// something new: another model or window for the session, 1% of the window more or less used, or a minute passed.
// wrote says whether it did.
func RecordWindow(path string, w WindowSeen) (wrote bool, err error) {
	if w.Session == "" || w.Model == "" || len(w.Session) > 128 || len(w.Model) > 200 || w.Window <= 0 || w.Used < 0 {
		return false, errors.New("not a window report: it needs a session, a model, a window above 0 and tokens used of 0 or more")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- beside aimux's own file
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Close() }()
	// A status line waits on this, so a lock another process holds is tried for a quarter of a second and then
	// the report is dropped: the next draw brings another.
	for try := 0; ; try++ {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) // #nosec G115 -- a file descriptor
		if err == nil {
			break
		}
		if try == 10 {
			return false, fmt.Errorf("%s is locked by another process: %w", path, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	seen, err := ReadWindows(path)
	if err != nil {
		return false, err
	}
	if last, ok := seen.Sessions[w.Session]; ok && w.At.Before(last.At) {
		return false, nil // two status lines raced; the newer report stays
	}
	if last, ok := seen.Sessions[w.Session]; ok && last.Model == w.Model && last.Window == w.Window &&
		w.At.Sub(last.At) < time.Minute && abs(w.Used-last.Used)*100 < w.Window {
		return false, nil
	}
	seen.Models[w.Model] = ModelWindow{Window: w.Window, At: w.At}
	seen.Sessions[w.Session] = SessionWindow{Model: w.Model, Window: w.Window, Used: w.Used, At: w.At}
	for id, s := range seen.Sessions {
		if w.At.Sub(s.At) > sessionWindowKept {
			delete(seen.Sessions, id)
		}
	}
	data, err := json.Marshal(seen)
	if err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// WindowRow is a session and how full its window was when last seen.
type WindowRow struct {
	Session string    `json:"session"`
	Model   string    `json:"model"`
	Window  int       `json:"window"`
	Used    int       `json:"used"`
	Left    int       `json:"left"`
	Percent int       `json:"percent"`
	At      time.Time `json:"at"`
}

// NearWindow is the sessions seen within a stretch before now, the fullest first.
func NearWindow(seen SeenWindows, now time.Time, within time.Duration) []WindowRow {
	rows := []WindowRow{}
	for id, s := range seen.Sessions {
		if s.Window <= 0 || now.Sub(s.At) > within {
			continue
		}
		rows = append(rows, WindowRow{Session: id, Model: s.Model, Window: s.Window, Used: s.Used, Left: max(s.Window-s.Used, 0),
			Percent: min(s.Used*100/s.Window, 100), At: s.At})
	}
	slices.SortFunc(rows, func(a, b WindowRow) int {
		return cmp.Or(cmp.Compare(b.Percent, a.Percent), cmp.Compare(a.Session, b.Session))
	})
	return rows
}
