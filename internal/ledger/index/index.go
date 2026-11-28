// Package index keeps a small database beside the ledger's files: the one place a reader asks. The files are the
// truth and stay append-only text; the index is built from them, follows them as they grow, and can be deleted
// at any time. It applies ledger.Count's rules as it folds lines in, so a chart is one grouped query and no read
// scans a year of lines.
package index

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the SQLite driver

	"github.com/zanetworker/aimux/internal/ledger"
)

const (
	// Name is the index's file in the ledger folder. It carries the schema's version: two builds of aimux run at
	// once on a machine (a dashboard left open, a newer command line), and with one file each would drop and
	// rebuild the other's tables on every read.
	Name = "index-v" + schemaVersion + ".db"
	// headLen is how much of a file's start is remembered, to tell a file that grew from one that was replaced.
	headLen = 4096
	// chunkLines is how many lines one transaction folds, so a first build of a large ledger commits as it goes.
	chunkLines = 50_000
)

// Index is an open index. Open one per process; Refresh before reading.
type Index struct {
	dir string
	db  *sql.DB
}

// Open opens the index of the ledger folder dir, creating it (and the folder) when there is none. An index left
// by another version of aimux is emptied; the next Refresh builds it again.
func Open(dir string) (*Index, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, Name)
	// The file is made first so that it is the owner's alone; SQLite gives its side files the same mode.
	if file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil { // #nosec G304 -- the index in the owner's ledger folder
		_ = file.Close()
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// Several processes may open a new index in the same instant, and the switch to write-ahead logging does not
	// wait for a lock the way a statement does: try again for a few seconds before giving up.
	for wait := 5 * time.Millisecond; ; wait *= 2 {
		err = ensureSchema(db)
		if err == nil {
			return &Index{dir: dir, db: db}, nil
		}
		if wait > 2*time.Second || !strings.Contains(err.Error(), "SQLITE_BUSY") {
			_ = db.Close()
			return nil, fmt.Errorf("ledger index %s: %w", path, err)
		}
		time.Sleep(wait)
	}
}

// Rebuild empties the index of dir and builds it again from the files. The database file is kept and emptied
// under its own lock, never deleted: another process may have it open.
func Rebuild(dir string) error {
	ix, err := Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = ix.Close() }()
	return ix.refresh(true)
}

// Close closes the database.
func (ix *Index) Close() error { return ix.db.Close() }

// DB is the database, for reading. Its tables and views are the package's contract: sessions, agents,
// model_calls (one with no session is kept with an empty one: a reader that counts leaves those out, as
// ledger.Count does), tool_calls (the calls that count), tool_reports, asks and facts.
func (ix *Index) DB() *sql.DB { return ix.db }

// Stats is what the index could not use, and what the files are missing.
type Stats struct {
	Files     int
	Torn      int    // whole lines that are not JSON
	Skipped   int    // lines of a schema this build does not know
	Unmatched int    // lines that can be tied to nothing: a cross-check with no call id, a fact with no session
	Missing   uint64 // sequence numbers absent between each writer's lowest and highest
}

// Stats reads the counts as of the last Refresh.
func (ix *Index) Stats() Stats {
	var s Stats
	_ = ix.db.QueryRow(`SELECT count(*), COALESCE(sum(torn),0), COALESCE(sum(skipped),0), COALESCE(sum(unmatched),0) FROM files`).
		Scan(&s.Files, &s.Torn, &s.Skipped, &s.Unmatched)
	_ = ix.db.QueryRow(`SELECT COALESCE(sum(max_seq - min_seq + 1 - n), 0) FROM writers`).Scan(&s.Missing)
	return s
}

type fileState struct {
	offset   int64
	headLen  int64
	headHash string
}

// Refresh folds in what the files hold that the index does not: each file from where it was last read to its
// last whole line. A file that is shorter than what was read, or starts differently, or is gone, was replaced:
// the index is then emptied and built again from all of them. Processes may call it at once; each part is folded
// by one of them.
func (ix *Index) Refresh() error { return ix.refresh(false) }

// refresh is Refresh, emptying the index first when empty is set.
func (ix *Index) refresh(empty bool) error {
	for {
		done, err := ix.refreshChunk(empty)
		empty = false
		if err != nil {
			return fmt.Errorf("ledger index: %w", err)
		}
		if done {
			return nil
		}
	}
}

// refreshChunk folds up to chunkLines lines in one transaction and reports whether nothing is left.
func (ix *Index) refreshChunk(empty bool) (done bool, err error) {
	tx, err := ix.db.Begin() // immediate: the write lock is held from here, so what is read below is current
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	known := map[string]fileState{}
	rows, err := tx.Query(`SELECT name, offset, head_len, head_hash FROM files`)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var name string
		var st fileState
		if err := rows.Scan(&name, &st.offset, &st.headLen, &st.headHash); err != nil {
			_ = rows.Close()
			return false, err
		}
		known[name] = st
	}
	if err := rows.Close(); err != nil {
		return false, err
	}

	names, err := ledgerFiles(ix.dir)
	if err != nil {
		return false, err
	}
	replaced := empty
	for name := range known {
		if !slices.Contains(names, name) {
			replaced = true
		}
	}
	for _, name := range names {
		if st, ok := known[name]; ok && !replaced {
			same, err := sameFile(filepath.Join(ix.dir, name), st)
			if err != nil {
				return false, err
			}
			replaced = !same
		}
	}
	if replaced {
		for _, table := range []string{"files", "writers", "sessions", "agents", "facts", "model_calls", "tool_rows", "asks"} {
			if _, err := tx.Exec("DELETE FROM " + table); err != nil { // #nosec G202 -- a fixed list of table names
				return false, err
			}
		}
		known = map[string]fileState{}
	}

	fold, err := newFolder(tx)
	if err != nil {
		return false, err
	}
	budget, done := chunkLines, true
	for _, name := range names {
		st := known[name]
		var counts fileCounts
		read, whole, err := foldFile(filepath.Join(ix.dir, name), st.offset, budget, fold, &counts)
		if err != nil {
			return false, err
		}
		budget -= read.lines
		done = done && whole
		if read.bytes == 0 && known[name].headHash != "" {
			continue
		}
		st.offset += read.bytes
		if st.headLen < headLen {
			if st.headLen, st.headHash, err = fileHead(filepath.Join(ix.dir, name), min(st.offset, headLen)); err != nil {
				return false, err
			}
		}
		if _, err := tx.Exec(`INSERT INTO files (name, offset, head_len, head_hash, torn, skipped, unmatched) VALUES (?,?,?,?,?,?,?)
			ON CONFLICT(name) DO UPDATE SET offset = excluded.offset, head_len = excluded.head_len, head_hash = excluded.head_hash,
				torn = torn + excluded.torn, skipped = skipped + excluded.skipped, unmatched = unmatched + excluded.unmatched`,
			name, st.offset, st.headLen, st.headHash, counts.torn, counts.skipped, counts.unmatched); err != nil {
			return false, err
		}
		if budget <= 0 {
			done = false
			break
		}
	}
	if err := fold.flush(); err != nil {
		return false, err
	}
	return done, tx.Commit()
}

func ledgerFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".jsonl" {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// fileHead is the hash of a file's first n bytes.
func fileHead(path string, n int64) (int64, string, error) {
	file, err := os.Open(path) // #nosec G304 -- a file in the owner's ledger folder
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	got, err := io.CopyN(sum, file, n)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, "", err
	}
	return got, hex.EncodeToString(sum.Sum(nil)), nil
}

// sameFile reports whether the file at path is the one st was read from: at least as long, with the same start.
func sameFile(path string, st fileState) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, nil //nolint:nilerr // gone between the listing and now: treated as replaced
	}
	if info.Size() < st.offset {
		return false, nil
	}
	n, hash, err := fileHead(path, st.headLen)
	if err != nil {
		return false, err
	}
	return n == st.headLen && hash == st.headHash, nil
}

type readCount struct {
	bytes int64
	lines int
}

// foldFile folds the whole lines of path from offset, up to limit of them. A last line with no newline is left
// for the next call: its writer has not finished it. whole is false when the limit stopped the read.
func foldFile(path string, offset int64, limit int, fold *folder, counts *fileCounts) (read readCount, whole bool, err error) {
	file, err := os.Open(path) // #nosec G304 -- a file in the owner's ledger folder
	if errors.Is(err, os.ErrNotExist) {
		return read, true, nil
	}
	if err != nil {
		return read, false, err
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return read, false, err
	}
	reader := bufio.NewReaderSize(file, 1<<20)
	for read.lines < limit {
		raw, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return read, true, nil // raw, if any, is a line still being written
		}
		if err != nil {
			return read, false, err
		}
		read.bytes += int64(len(raw))
		read.lines++
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var line ledger.Line
		// A number past what the database holds is a corrupt line, and must not stop every line after it.
		if json.Unmarshal(raw, &line) != nil || line.Schema != ledger.Schema || line.Seq > math.MaxInt64 {
			var head struct {
				Schema string `json:"schema"`
			}
			if json.Unmarshal(raw, &head) == nil && head.Schema != ledger.Schema {
				counts.skipped++
			} else {
				counts.torn++
			}
			continue
		}
		if err := fold.line(line, counts); err != nil {
			return read, false, err
		}
	}
	return read, false, nil
}
