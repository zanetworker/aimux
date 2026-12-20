package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tasks")
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func bug(issue int) NewTask {
	return NewTask{Repo: "zanetworker/aimux", Issue: issue, Title: "Esc clears a hidden filter", Kind: task.KindBug, Priority: task.P2,
		Outcome: "Esc in Costs acts on Costs, not the agent list"}
}

func TestOpen_CreatesTheFileOwnerOnly(t *testing.T) {
	_, dir := openTemp(t)
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("store file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 600", got)
	}
}

func TestOpen_TwiceKeepsWhatWasAdded(t *testing.T) {
	s, dir := openTemp(t)
	if _, err := s.Add(context.Background(), bug(347)); err != nil {
		t.Fatalf("Add: %v", err)
	}
	_ = s.Close()
	again, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = again.Close() }()
	got, err := again.List(context.Background(), Filter{})
	if err != nil || len(got) != 1 || got[0].Issue != 347 {
		t.Fatalf("after reopen: %+v, %v; want the one task #347", got, err)
	}
}

func TestAdd_StoresAPendingAimuxTaskWithAnEvent(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	got, err := s.Add(ctx, bug(347))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if got.ID == "" || got.Status != task.StatusPending || got.Location != task.LocationAimux {
		t.Fatalf("task = %+v; want an id, pending, location aimux", got)
	}
	if got.Repo != "zanetworker/aimux" || got.Issue != 347 || got.Kind != task.KindBug || got.Priority != task.P2 || got.Prompt != "Esc clears a hidden filter" {
		t.Fatalf("task fields = %+v", got)
	}
	events, err := s.Events(ctx, got.ID)
	if err != nil || len(events) != 1 || events[0].Kind != EventAdded {
		t.Fatalf("events = %+v, %v; want one %q", events, err, EventAdded)
	}
}

func TestAdd_IsStoredPendingAsListedBack(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	added, err := s.Add(ctx, bug(347))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	got, err := s.List(ctx, Filter{Status: task.StatusPending})
	if err != nil || len(got) != 1 || got[0].ID != added.ID {
		t.Fatalf("pending tasks = %+v, %v; want the one just added", got, err)
	}
	if got[0].Kind != task.KindBug || got[0].Priority != task.P2 || got[0].Outcome != "Esc in Costs acts on Costs, not the agent list" {
		t.Fatalf("stored fields = %+v", got[0])
	}
}

func TestAdd_RefusesASecondOpenTaskForTheSameIssue(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, bug(347)); err != nil {
		t.Fatalf("first Add: %v", err)
	}
	_, err := s.Add(ctx, bug(347))
	if !errors.Is(err, ErrAlreadyListed) {
		t.Fatalf("second Add err = %v, want ErrAlreadyListed", err)
	}
	other := bug(347)
	other.Repo = "zanetworker/highstakes"
	if _, err := s.Add(ctx, other); err != nil {
		t.Fatalf("same number in another repo: %v", err)
	}
}

func TestAdd_LocalOnlyTasksHaveNoIssueAndNeverCollide(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := s.Add(ctx, bug(0)); err != nil {
			t.Fatalf("local-only Add %d: %v", i, err)
		}
	}
}

func TestAdd_RefusesWhatItCannotRun(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	cases := map[string]NewTask{
		"no repo":      {Title: "x", Kind: task.KindBug, Priority: task.P2},
		"no title":     {Repo: "r", Kind: task.KindBug, Priority: task.P2},
		"unknown kind": {Repo: "r", Title: "x", Kind: "feature", Priority: task.P2},
		"bad priority": {Repo: "r", Title: "x", Kind: task.KindBug, Priority: "p9"},
		"bad issue":    {Repo: "r", Title: "x", Kind: task.KindBug, Priority: task.P2, Issue: -1},
	}
	for name, nt := range cases {
		if _, err := s.Add(ctx, nt); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestList_HighestPriorityFirstThenOldest(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	add := func(issue int, p task.Priority) {
		nt := bug(issue)
		nt.Priority = p
		if _, err := s.Add(ctx, nt); err != nil {
			t.Fatalf("Add #%d: %v", issue, err)
		}
	}
	add(1, task.P3)
	add(2, task.P1)
	add(3, task.P2)
	add(4, task.P1)
	got, err := s.List(ctx, Filter{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var order []int
	for _, x := range got {
		order = append(order, x.Issue)
	}
	want := []int{2, 4, 3, 1}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestList_FiltersByStatusAndRun(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	a := bug(1)
	a.Run = "bugs-dec-17"
	if _, err := s.Add(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(ctx, bug(2)); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(ctx, Filter{Run: "bugs-dec-17"})
	if err != nil || len(got) != 1 || got[0].Issue != 1 {
		t.Fatalf("run filter = %+v, %v; want only #1", got, err)
	}
	got, err = s.List(ctx, Filter{Status: task.StatusCompleted})
	if err != nil || len(got) != 0 {
		t.Fatalf("status filter = %+v, %v; want none", got, err)
	}
}

func TestOpen_AFailingMigrationIsReportedAndNothingIsRecorded(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A table of that name already there makes the first migration fail.
	if _, err := s.db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	_, err = Open(dir)
	if err == nil || !strings.Contains(err.Error(), "migration 1") {
		t.Fatalf("Open over a half-migrated file: err = %v, want a migration 1 error", err)
	}
}

func TestOpen_RefusesAStoreFromANewerAimux(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "newer aimux") {
		t.Fatalf("err = %v, want a newer-aimux refusal", err)
	}
}

func TestAdd_TheSameIssueInDifferentlyCasedRepoNamesIsOneTask(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, bug(347)); err != nil {
		t.Fatal(err)
	}
	again := bug(347)
	again.Repo = "ZaNetworker/Aimux" // GitHub treats owner and repository names case-insensitively
	if _, err := s.Add(ctx, again); !errors.Is(err, ErrAlreadyListed) {
		t.Fatalf("err = %v, want ErrAlreadyListed", err)
	}
}

func TestOpen_AFolderNameWithURICharactersGetsItsOwnStore(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	a, err := Open(filepath.Join(base, "part?tail"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = a.Close() }()
	if _, err := a.Add(ctx, bug(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "part?tail", FileName)); err != nil {
		t.Fatalf("the store is not in its own folder: %v", err)
	}
	b, err := Open(filepath.Join(base, "part"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = b.Close() }()
	if got, _ := b.List(ctx, Filter{}); len(got) != 0 {
		t.Fatalf("another folder's store sees %d tasks, want 0", len(got))
	}
}

func TestOpen_ManyFirstOpensAtOnceAllSucceed(t *testing.T) {
	for round := 0; round < 10; round++ {
		dir := filepath.Join(t.TempDir(), "tasks")
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			go func() {
				s, err := Open(dir)
				if err == nil {
					_ = s.Close()
				}
				errs <- err
			}()
		}
		for i := 0; i < 8; i++ {
			if err := <-errs; err != nil {
				t.Fatalf("round %d: a concurrent first Open failed: %v", round, err)
			}
		}
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		var mode string
		if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
			t.Fatalf("journal mode = %q (%v), want wal", mode, err)
		}
		_ = s.Close()
	}
}

func TestAdd_TheDescriptionIsKeptAndListedBack(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	nt := bug(347)
	nt.Description = "Steps: open Costs, type a filter, press Esc.\nExpected: Esc acts on Costs."
	added, err := s.Add(ctx, nt)
	if err != nil || added.Description != nt.Description {
		t.Fatalf("Add = %q, %v; want the description back", added.Description, err)
	}
	got, _ := s.List(ctx, Filter{})
	if len(got) != 1 || got[0].Description != nt.Description {
		t.Fatalf("description = %q, want %q", got[0].Description, nt.Description)
	}
}

func TestOpen_AStoreFromBeforeDescriptionsGainsTheColumnAndKeepsItsTasks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	// A file as the first aimux with tasks left it: schema 1 only, with a task in it.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{migrations[0], `PRAGMA user_version = 1`,
		`INSERT INTO task (id, repo, issue, title, kind, priority, priority_rank, outcome, run, status, created_at, closed_at)
		VALUES ('t-old', 'zanetworker/aimux', 1, 'old', 'bug', 'p2', 2, '', '', 'pending', 1, 0)`} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open after the migration: %v", err)
	}
	defer func() { _ = s.Close() }()
	got, _ := s.List(context.Background(), Filter{})
	if len(got) != 1 || got[0].ID != "t-old" || got[0].Description != "" {
		t.Fatalf("after the migration: %+v", got)
	}
}

// A store some build left at schema 3, before the fix's commit was recorded, gains the column and keeps working.
func TestOpen_AStoreAtSchema3GainsTheFixHead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(migrations[:3]), `PRAGMA user_version = 3`) {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	if _, err := s.Add(ctx, bug(1)); err != nil {
		t.Fatal(err)
	}
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndFix(ctx, a.ID, a.Generation, "abc"); err != nil {
		t.Fatalf("EndFix on a migrated store: %v", err)
	}
}

// A store at schema 5 gains where an attempt says why it ended as it did, and keeps what it held.
func TestOpen_AStoreAtSchema5GainsTheEndDetail(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(migrations[:5]), `PRAGMA user_version = 5`) {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndAttemptWith(ctx, a.ID, a.Generation, EndBlocked, "the worktree has changes no attempt made (notes.txt)"); err != nil {
		t.Fatalf("EndAttemptWith on a migrated store: %v", err)
	}
	h, err := s.History(ctx, tk.ID)
	if err != nil || len(h) != 1 || h[0].Detail != "the worktree has changes no attempt made (notes.txt)" || h[0].EndReason != EndBlocked {
		t.Fatalf("History = %+v, %v", h, err)
	}
}

// A store at schema 6 gains why a review loop stopped, and keeps what it held.
func TestOpen_AStoreAtSchema6GainsTheStop(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(migrations[:6]), `PRAGMA user_version = 6`) {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	readyBranch(t, s)
	roundAt(t, s, 1)
	if r := roundAt(t, s, 5); r.Stop != StopStuck {
		t.Fatalf("EndReview on a migrated store = %+v", r)
	}
}

// A store at schema 7 gains the runner of an attempt, and keeps what it held.
func TestOpen_AStoreAtSchema7GainsTheRunner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(migrations[:7]), `PRAGMA user_version = 7`) {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	n := next
	n.RunnerPID = 99
	if _, _, err := s.ClaimNext(ctx, n); err != nil {
		t.Fatal(err)
	}
	var asked int
	if _, err := s.ReleaseAbandoned(ctx, tk.ID, func(c Claim) bool { asked = c.PID; return true }); err != nil || asked != 99 {
		t.Fatalf("on a migrated store: asked about %d, %v", asked, err)
	}
}

// A store at schema 8 (runner_pid, no group) gains the session's group in migration 9.
func TestOpen_AStoreAtSchema8GainsTheGroup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(migrations[:8]), `PRAGMA user_version = 8`) {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroup(ctx, a.ID, 77); err != nil {
		t.Fatalf("SetGroup on a migrated store: %v", err)
	}
	var got Claim
	if _, err := s.ReleaseAbandoned(ctx, tk.ID, func(c Claim) bool { got = c; return true }); err != nil || got.Group != 77 {
		t.Errorf("on a migrated store: group %d, %v", got.Group, err)
	}
}
