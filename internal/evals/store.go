package evals

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Store is the folder that holds the eval engine's files (~/.aimux/evaluations): corrections.jsonl, and seen.json,
// which sessions the detector has read. Everything is the owner's alone: the folder 0700, the files 0600.
type Store struct {
	Dir string
}

// DefaultStoreDir is ~/.aimux/evaluations under home.
func DefaultStoreDir(home string) string {
	return filepath.Join(home, ".aimux", "evaluations")
}

func (s Store) correctionsPath() string { return filepath.Join(s.Dir, "corrections.jsonl") }
func (s Store) seenPath() string        { return filepath.Join(s.Dir, "seen.json") }

// Corrections reads every valid correction, with a problem for each line that is not one. No file is no corrections.
func (s Store) Corrections() ([]Correction, []string, error) {
	f, err := os.Open(s.correctionsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read corrections: %w", err)
	}
	defer func() { _ = f.Close() }()
	got, problems := ReadLines[Correction](f)
	return got, problems, nil
}

// AppendCorrections appends the corrections whose case key the file does not hold yet, each once, and returns how
// many were added.
func (s Store) AppendCorrections(cs []Correction) (int, error) {
	have, _, err := s.Corrections()
	if err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	for _, c := range have {
		seen[c.CaseKey] = true
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return 0, fmt.Errorf("create %s: %w", s.Dir, err)
	}
	f, err := os.OpenFile(s.correctionsPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, fmt.Errorf("open corrections: %w", err)
	}
	defer func() { _ = f.Close() }()
	// A crash mid-write can leave a last line without its line break: start on a new line so a new correction is
	// never glued to the torn one.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if r, err := os.Open(s.correctionsPath()); err == nil {
			_, rerr := r.ReadAt(last, st.Size()-1)
			_ = r.Close()
			if rerr == nil && last[0] != '\n' {
				if _, err := f.Write([]byte{'\n'}); err != nil {
					return 0, fmt.Errorf("end the torn last line: %w", err)
				}
			}
		}
	}
	added := 0
	for _, c := range cs {
		if seen[c.CaseKey] {
			continue
		}
		line, err := json.Marshal(c)
		if err != nil {
			return added, fmt.Errorf("encode correction %s: %w", c.CaseKey, err)
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			return added, fmt.Errorf("write correction %s: %w", c.CaseKey, err)
		}
		seen[c.CaseKey] = true
		added++
	}
	return added, nil
}

// Seen reports whether the detector already read this session's transcript at this size and modification time.
func (s Store) Seen(session string, size int64, modified time.Time) bool {
	return s.readSeen()[session] == mark(size, modified)
}

// MarkSeen records that the detector read this session's transcript at this size and modification time. The file
// is replaced whole, through a temporary file beside it.
func (s Store) MarkSeen(session string, size int64, modified time.Time) error {
	seen := s.readSeen()
	seen[session] = mark(size, modified)
	data, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", s.Dir, err)
	}
	tmp, err := os.CreateTemp(s.Dir, ".seen-*.json")
	if err != nil {
		return fmt.Errorf("write seen sessions: %w", err)
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write seen sessions: %w", errors.Join(werr, cerr))
	}
	if err := os.Rename(tmp.Name(), s.seenPath()); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("replace seen sessions: %w", err)
	}
	return nil
}

func (s Store) readSeen() map[string]string {
	seen := map[string]string{}
	if data, err := os.ReadFile(s.seenPath()); err == nil {
		_ = json.Unmarshal(data, &seen) // an unreadable file reads as nothing seen: sessions are read again, never lost
	}
	return seen
}

func mark(size int64, modified time.Time) string {
	return strconv.FormatInt(size, 10) + "@" + strconv.FormatInt(modified.UnixNano(), 10)
}

// ErrBusy says another detection run holds the store.
var ErrBusy = errors.New("another detection run is using the corrections store; try again when it ends")

// Lock takes the store for one detection run, so two runs never read the same session or write the same file at
// once. The returned function lets it go; the lock also ends with the process.
func (s Store) Lock() (func(), error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", s.Dir, err)
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, "detect.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the detection lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { // #nosec G115 -- a file descriptor
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("take the detection lock: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) // #nosec G115 -- a file descriptor
		_ = f.Close()
	}, nil
}
