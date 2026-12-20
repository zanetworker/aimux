// Package store keeps the tasks aimux owns: what to do, who is working on it, and what happened, in one SQLite
// file the task service recovers from. Unlike the ledger index, it is authoritative: it is never rebuilt, and
// its schema changes only through forward migrations. Cost is not stored here; the ledger has it.
//
// This is a core package: it must not import bubbletea, lipgloss or any frontend package.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite" // the SQLite driver

	"github.com/zanetworker/aimux/internal/task"
)

// FileName is the store's file inside its folder (~/.aimux/tasks by default).
const FileName = "tasks-v1.db"

var (
	// ErrInvalid is a task aimux cannot run: a field is missing or out of range.
	ErrInvalid = errors.New("task is not valid")
	// ErrAlreadyListed is an open task for the same repository and issue.
	ErrAlreadyListed = errors.New("an open task for this issue is already listed")
)

// EventAdded is the event a new task is written with.
const EventAdded = "task.added"

// NewTask is what is needed to add a task.
type NewTask struct {
	Repo     string
	Issue    int // 0 for a local-only task
	Title    string
	Kind     task.Kind
	Priority task.Priority
	Outcome  string
	Run      string
	// Description is what the work is, such as the issue's text; the session reads it in its prompt.
	Description string
}

// Filter narrows List; zero fields match everything.
type Filter struct {
	Status task.Status
	Run    string
}

// Event is one entry in a task's history.
type Event struct {
	TaskID string
	At     time.Time
	Kind   string
	Data   string
}

// Store is an open task store. Open one per process.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// migrations are applied in order; their index plus one is the schema version. Never edit a released one: add
// another. The store is authoritative, so a migration must keep every row.
var migrations = []string{
	`CREATE TABLE task (
		id TEXT PRIMARY KEY, repo TEXT NOT NULL, issue INTEGER NOT NULL, title TEXT NOT NULL,
		kind TEXT NOT NULL, priority TEXT NOT NULL, priority_rank INTEGER NOT NULL, outcome TEXT NOT NULL,
		run TEXT NOT NULL, status TEXT NOT NULL, created_at INTEGER NOT NULL, closed_at INTEGER NOT NULL);
	 CREATE UNIQUE INDEX task_open_issue ON task(repo COLLATE NOCASE, issue)
		WHERE issue > 0 AND status NOT IN ('completed', 'failed', 'dead');
	 CREATE TABLE event (
		seq INTEGER PRIMARY KEY AUTOINCREMENT, task TEXT NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL,
		data TEXT NOT NULL);
	 CREATE INDEX event_task ON event(task, seq);
	 CREATE TABLE attempt (
		id TEXT PRIMARY KEY, task TEXT NOT NULL, step TEXT NOT NULL, session TEXT NOT NULL,
		generation INTEGER NOT NULL, started_at INTEGER NOT NULL, ended_at INTEGER NOT NULL, end_reason TEXT NOT NULL);
	 CREATE UNIQUE INDEX attempt_active ON attempt(task) WHERE ended_at = 0;`,
	`ALTER TABLE task ADD COLUMN description TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE attempt ADD COLUMN model TEXT NOT NULL DEFAULT '';
	 CREATE TABLE review (
		attempt TEXT PRIMARY KEY, task TEXT NOT NULL, round INTEGER NOT NULL, model TEXT NOT NULL,
		verdict TEXT NOT NULL, findings TEXT NOT NULL, blocking INTEGER NOT NULL, at INTEGER NOT NULL);
	 CREATE INDEX review_task ON review(task, round);`,
	`ALTER TABLE attempt ADD COLUMN head TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE attempt ADD COLUMN vendor TEXT NOT NULL DEFAULT '';
	 ALTER TABLE review ADD COLUMN head TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE attempt ADD COLUMN detail TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE review ADD COLUMN stop TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE attempt ADD COLUMN runner_pid INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE attempt ADD COLUMN session_group INTEGER NOT NULL DEFAULT 0`,
	`CREATE TABLE acceptance (
		task TEXT PRIMARY KEY, head TEXT NOT NULL, pr INTEGER NOT NULL DEFAULT 0, merge TEXT NOT NULL DEFAULT '',
		started_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0)`,
	// Reviews from here on ran with git replace refs off (worktree.CleanGitEnv); older rows did not, and accept
	// does not take their approvals.
	`ALTER TABLE review ADD COLUMN replace_free INTEGER NOT NULL DEFAULT 0`,
}

// Open opens the store in dir, creating the folder and the file (owner-only) when there is none, and applies
// any migration not yet applied.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("task store folder %s: %w", dir, err)
	}
	path := filepath.Join(dir, FileName)
	// The file is made first so that it is the owner's alone; SQLite gives its side files the same mode.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- the store in the owner's folder
	if err != nil {
		return nil, fmt.Errorf("task store %s: %w", path, err)
	}
	_ = file.Close()
	// Opening takes a lock beside the store: switching a new file to WAL takes a lock SQLite's busy timeout does
	// not wait for, so two first opens at once would otherwise fail.
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- beside the store
	if err != nil {
		return nil, fmt.Errorf("task store lock %s: %w", path, err)
	}
	defer func() { _ = lock.Close() }() // closing releases the lock
	fd := int(lock.Fd())                // #nosec G115 -- a file descriptor fits in int
	if err := syscall.Flock(fd, syscall.LOCK_EX); err != nil {
		return nil, fmt.Errorf("task store lock %s: %w", path, err)
	}
	// An escaped file: URI, so a folder name with ? or # cannot address another file.
	dsn := (&url.URL{Scheme: "file", Path: path,
		RawQuery: "_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_txlock=immediate"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("task store %s: %w", path, err)
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("task store %s: %w", path, err)
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close closes the store.
func (s *Store) Close() error { return s.db.Close() }

func migrate(db *sql.DB) error {
	for {
		done, err := migrateOne(db)
		if err != nil || done {
			return err
		}
	}
}

// migrateOne applies the next migration, if any, in one write transaction. The version is read inside it, after
// the write lock is taken, so a process opening the store at the same moment never repeats a migration.
func migrateOne(db *sql.DB) (done bool, err error) {
	tx, err := db.Begin() // _txlock=immediate: takes the write lock now
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var version int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return false, err
	}
	switch {
	case version > len(migrations):
		return false, fmt.Errorf("written by a newer aimux (schema %d, this one knows %d)", version, len(migrations))
	case version == len(migrations):
		return true, nil
	}
	if _, err := tx.Exec(migrations[version]); err != nil {
		return false, fmt.Errorf("migration %d: %w", version+1, err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version+1)); err != nil {
		return false, err
	}
	return false, tx.Commit()
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "t-" + hex.EncodeToString(b), nil
}

// Add stores a new pending task and its EventAdded event in one transaction. It refuses a task it cannot run
// (ErrInvalid) and a second open task for the same repository and issue (ErrAlreadyListed); local-only tasks
// (issue 0) never collide.
func (s *Store) Add(ctx context.Context, nt NewTask) (task.Task, error) {
	switch {
	case strings.TrimSpace(nt.Repo) == "":
		return task.Task{}, fmt.Errorf("%w: no repository", ErrInvalid)
	case strings.TrimSpace(nt.Title) == "":
		return task.Task{}, fmt.Errorf("%w: no title", ErrInvalid)
	case !nt.Kind.Valid():
		return task.Task{}, fmt.Errorf("%w: kind %q is not bug, ux, chore, security, research or spike", ErrInvalid, nt.Kind)
	case !nt.Priority.Valid():
		return task.Task{}, fmt.Errorf("%w: priority %q is not p0 to p3", ErrInvalid, nt.Priority)
	case nt.Issue < 0:
		return task.Task{}, fmt.Errorf("%w: issue %d is negative", ErrInvalid, nt.Issue)
	}
	id, err := newID()
	if err != nil {
		return task.Task{}, err
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task.Task{}, err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `INSERT INTO task (id, repo, issue, title, kind, priority, priority_rank, outcome, run,
		status, created_at, closed_at, description) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		id, nt.Repo, nt.Issue, nt.Title, string(nt.Kind), string(nt.Priority), nt.Priority.Rank(), nt.Outcome, nt.Run,
		string(task.StatusPending), now.UnixNano(), nt.Description)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return task.Task{}, fmt.Errorf("%w: %s#%d", ErrAlreadyListed, nt.Repo, nt.Issue)
		}
		return task.Task{}, err
	}
	if err := addEvent(ctx, tx, id, now, EventAdded, ""); err != nil {
		return task.Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return task.Task{}, err
	}
	return task.Task{ID: id, Status: task.StatusPending, Prompt: nt.Title, CreatedAt: now, Location: task.LocationAimux,
		Repo: nt.Repo, Issue: nt.Issue, Kind: nt.Kind, Priority: nt.Priority, Outcome: nt.Outcome, Run: nt.Run, Description: nt.Description}, nil
}

func addEvent(ctx context.Context, tx *sql.Tx, id string, at time.Time, kind, data string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO event (task, at, kind, data) VALUES (?, ?, ?, ?)`, id, at.UnixNano(), kind, data)
	return err
}

// List returns the tasks matching f, highest priority first, then oldest first.
func (s *Store) List(ctx context.Context, f Filter) ([]task.Task, error) {
	q := `SELECT ` + taskColumns + ` FROM task WHERE 1=1`
	var args []any
	if f.Status != "" {
		q += ` AND status = ?`
		args = append(args, string(f.Status))
	}
	if f.Run != "" {
		q += ` AND run = ?`
		args = append(args, f.Run)
	}
	q += ` ORDER BY priority_rank, created_at, id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []task.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// taskColumns are the columns scanTask reads, in its order.
const taskColumns = `id, repo, issue, title, kind, priority, outcome, run, status, created_at, description`

// scanTask reads one row of taskColumns.
func scanTask(row interface{ Scan(...any) error }) (task.Task, error) {
	var t task.Task
	var kind, priority, status string
	var created int64
	if err := row.Scan(&t.ID, &t.Repo, &t.Issue, &t.Prompt, &kind, &priority, &t.Outcome, &t.Run, &status, &created, &t.Description); err != nil {
		return task.Task{}, err
	}
	t.Kind, t.Priority, t.Status, t.Location = task.Kind(kind), task.Priority(priority), task.Status(status), task.LocationAimux
	t.CreatedAt = time.Unix(0, created).UTC()
	return t, nil
}

// Events returns a task's history, oldest first.
func (s *Store) Events(ctx context.Context, taskID string) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task, at, kind, data FROM event WHERE task = ? ORDER BY seq`, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Event
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.TaskID, &at, &e.Kind, &e.Data); err != nil {
			return nil, err
		}
		e.At = time.Unix(0, at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}
