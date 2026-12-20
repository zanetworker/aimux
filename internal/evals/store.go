package evals

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
func (s Store) reviewsPath() string     { return filepath.Join(s.Dir, "reviews.jsonl") }
func (s Store) fixesPath() string       { return filepath.Join(s.Dir, "fixes.jsonl") }
func (s Store) typesPath() string       { return filepath.Join(s.Dir, "failure-types.json") }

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
	var lines [][]byte
	for _, c := range cs {
		if seen[c.CaseKey] {
			continue
		}
		line, err := json.Marshal(c)
		if err != nil {
			return 0, fmt.Errorf("encode correction %s: %w", c.CaseKey, err)
		}
		lines = append(lines, line)
		seen[c.CaseKey] = true
	}
	if err := s.appendLines(s.correctionsPath(), lines); err != nil {
		return 0, fmt.Errorf("write corrections: %w", err)
	}
	return len(lines), nil
}

// Reviews reads every valid review in file order, with a problem for each line that is not one. No file is none.
func (s Store) Reviews() ([]Review, []string, error) {
	f, err := os.Open(s.reviewsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read reviews: %w", err)
	}
	defer func() { _ = f.Close() }()
	got, problems := ReadLines[Review](f)
	return got, problems, nil
}

// AppendReview appends one valid review.
func (s Store) AppendReview(r Review) error {
	if err := r.Validate(); err != nil {
		return fmt.Errorf("review of %s: %w", r.CaseKey, err)
	}
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode review: %w", err)
	}
	if err := s.appendLines(s.reviewsPath(), [][]byte{line}); err != nil {
		return fmt.Errorf("write review: %w", err)
	}
	return nil
}

// appendLines appends lines to one of the store's files (0600, in a 0700 folder) under a short lock on that file,
// so writers never interleave; detection's run lock (Lock) is separate and never blocks this. A crash mid-write can
// leave a last line without its line break: a new line is started first, so a new record is never glued to it.
func (s Store) appendLines(path string, lines [][]byte) error {
	if len(lines) == 0 {
		return nil
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", s.Dir, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600) // #nosec G304 -- a file of the store
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a file descriptor
		return fmt.Errorf("lock %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }() // #nosec G115 -- a file descriptor
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			if _, err := f.Write([]byte{'\n'}); err != nil {
				return fmt.Errorf("end the torn last line: %w", err)
			}
		}
	}
	for _, line := range lines {
		if len(line) > maxLine {
			return fmt.Errorf("a record of %d bytes is longer than the reader takes (%d)", len(line), maxLine)
		}
	}
	for _, line := range lines {
		if _, err := f.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return nil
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

// Fixes reads every valid fix line in file order, with a problem for each line that is not one. No file is none.
func (s Store) Fixes() ([]Fix, []string, error) {
	f, err := os.Open(s.fixesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read fixes: %w", err)
	}
	defer func() { _ = f.Close() }()
	got, problems := ReadLines[Fix](f)
	return got, problems, nil
}

// AppendFix appends one valid fix line.
func (s Store) AppendFix(fix Fix) error {
	if err := fix.Validate(); err != nil {
		return fmt.Errorf("fix %s: %w", fix.FixID, err)
	}
	line, err := json.Marshal(fix)
	if err != nil {
		return fmt.Errorf("encode fix: %w", err)
	}
	if err := s.appendLines(s.fixesPath(), [][]byte{line}); err != nil {
		return fmt.Errorf("write fix: %w", err)
	}
	return nil
}

// FailureTypes is aimux's own failure-type list, failure-types.json in the store. No file is an empty list.
func (s Store) FailureTypes() (FailureTypes, error) {
	empty := FailureTypes{Schema: FailureTypesSchema, Version: 1, Types: []FailureType{}}
	data, err := os.ReadFile(s.typesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, fmt.Errorf("read failure types: %w", err)
	}
	var types FailureTypes
	if err := json.Unmarshal(data, &types); err != nil {
		return empty, fmt.Errorf("failure types: %w", err)
	}
	if err := types.Validate(); err != nil {
		return empty, fmt.Errorf("failure types: %w", err)
	}
	return types, nil
}

// AddFailureType adds a type to the list unless its id is there already. The file is rewritten whole, under a lock,
// through a temporary file renamed over it, so a reader never sees half a list.
func (s Store) AddFailureType(t FailureType) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", s.Dir, err)
	}
	lock, err := os.OpenFile(s.typesPath()+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a file descriptor
		return fmt.Errorf("lock the failure types: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }() // #nosec G115 -- a file descriptor
	types, err := s.FailureTypes()
	if err != nil {
		return err
	}
	if types.Has(t.ID) {
		return nil
	}
	types.Types = append(types.Types, t)
	if err := types.Validate(); err != nil {
		return fmt.Errorf("failure type %q: %w", t.ID, err)
	}
	data, err := json.MarshalIndent(types, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, "failure-types-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.typesPath())
}

func (s Store) sortSkippedPath() string { return filepath.Join(s.Dir, "sort-skipped.json") }

// SortSkipped is the corrections the sorter answered it could not place, with the prompt version that answered.
// A missing file is none; a file that cannot be read or decoded is an error, so progress is never silently lost.
func (s Store) SortSkipped() (map[string]string, error) {
	out := map[string]string{}
	data, err := os.ReadFile(s.sortSkippedPath())
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sort-skipped.json: %w", err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("sort-skipped.json: %w", err)
	}
	if out == nil { // the file held null
		out = map[string]string{}
	}
	return out, nil
}

// MarkSortSkipped records corrections the sorter could not place under a prompt version, so the next run with the
// same prompt moves on to others. Written whole through a temporary file.
func (s Store) MarkSortSkipped(keys []string, version string) error {
	if len(keys) == 0 {
		return nil
	}
	skipped, err := s.SortSkipped()
	if err != nil {
		return err
	}
	for _, k := range keys {
		skipped[k] = version
	}
	data, err := json.Marshal(skipped)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, "sort-skipped-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.sortSkippedPath())
}

// AppendReviewIf appends r only when ok holds for the standing reviews, checked and written under the reviews file's
// lock, the lock every review write takes: no decision can land between the check and the write. It says whether it
// wrote.
func (s Store) AppendReviewIf(r Review, ok func(latest map[string]Review) bool) (bool, error) {
	if err := r.Validate(); err != nil {
		return false, fmt.Errorf("review of %s: %w", r.CaseKey, err)
	}
	line, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	return s.appendIf(s.reviewsPath(), line, func(f io.ReaderAt) (bool, error) {
		reviews, _ := ReadLines[Review](io.NewSectionReader(f, 0, 1<<62))
		return ok(LatestReviews(reviews)), nil
	})
}

// Unreadable is a line of fixes.jsonl that is not a valid fix: its line number, the fix id and failure type it
// names when it is whole JSON (decoded, so escapes cannot hide them), and the raw text otherwise. A status change
// on a fix it may name is refused, since it may be a later decision on that fix.
type Unreadable struct {
	Line        int
	FixID       string
	FailureType string
	Raw         string
}

// FixHistory reads fixes.jsonl as status changes need it: every valid fix line within the reader's size limit, and
// every other non-empty line as Unreadable.
func (s Store) FixHistory() (all []Fix, unreadable []Unreadable, err error) {
	data, err := os.ReadFile(s.fixesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read fixes: %w", err)
	}
	all, unreadable = fixHistory(data)
	return all, unreadable, nil
}

func fixHistory(data []byte) (all []Fix, unreadable []Unreadable) {
	for i, line := range bytes.Split(data, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var f Fix
		if len(line) <= maxLine && json.Unmarshal(line, &f) == nil && f.Validate() == nil {
			all = append(all, f)
			continue
		}
		u := Unreadable{Line: i + 1}
		var ids struct {
			FixID       string `json:"fix_id"`
			FailureType string `json:"failure_type"`
		}
		if json.Unmarshal(line, &ids) == nil {
			u.FixID, u.FailureType = ids.FixID, ids.FailureType
		} else {
			u.Raw = string(line)
		}
		unreadable = append(unreadable, u)
	}
	return all, unreadable
}

// AppendFixIf appends f only when ok holds for the fixes on file (each fix at its latest line, every line, and the
// complete lines that are not valid fixes, as FixHistory reads them), checked and written under the fixes file's
// lock, the lock every fix write takes. It says whether it wrote.
func (s Store) AppendFixIf(f Fix, ok func(latest map[string]Fix, all []Fix, unreadable []Unreadable) bool) (bool, error) {
	if err := f.Validate(); err != nil {
		return false, fmt.Errorf("fix %s: %w", f.FixID, err)
	}
	line, err := json.Marshal(f)
	if err != nil {
		return false, err
	}
	return s.appendIf(s.fixesPath(), line, func(r io.ReaderAt) (bool, error) {
		data, err := io.ReadAll(io.NewSectionReader(r, 0, 1<<62))
		if err != nil {
			return false, fmt.Errorf("reread fixes: %w", err)
		}
		all, unreadable := fixHistory(data)
		return ok(LatestFixes(all), all, unreadable), nil
	})
}

// appendIf appends line to path only when ok holds for the file as it stands, under the file's lock; a torn last
// line is ended first.
func (s Store) appendIf(path string, line []byte, ok func(io.ReaderAt) (bool, error)) (bool, error) {
	if len(line) > maxLine {
		return false, fmt.Errorf("a record of %d bytes is longer than the reader takes (%d)", len(line), maxLine)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600) // #nosec G304 -- a file of the store
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a file descriptor
		return false, fmt.Errorf("lock %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }() // #nosec G115 -- a file descriptor
	if pass, err := ok(f); err != nil || !pass {
		return false, err
	}
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			if _, err := f.Write([]byte{'\n'}); err != nil {
				return false, err
			}
		}
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return false, err
	}
	return true, nil
}
