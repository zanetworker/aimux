---
read: in-progress
---
# Evals view, review and CL history: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Review corrections (keep, drop, retype), give aimux its own failure types and pattern fixes, move continuous learning's history across once, and give evals a view of their own in the TUI (dashboard read only), patterns first.

**Architecture:** New records in `internal/evals` (reviews, failure types, pattern fixes), pure operations in `internal/controller` (Review, Patterns), a one-off migration that is never committed, then thin frontends: CLI subcommands of `aimux evals`, a new TUI view `viewEvals`, a dashboard tab. One PR per task.

**Tech Stack:** Go (Bubble Tea, lipgloss, cobra), React (Vite) for the dashboard.

**Spec:** `docs/superpowers/specs/2026-12-20-evals-view-and-review-design.md`

![Six tasks, each a PR: review, own types and pattern fixes, the one-time migration, patterns, then the TUI view and the dashboard tab](assets/evals-view-tasks.png)

## Global Constraints

- No test reads or writes the owner's home (`~/.aimux`, `~/.claude`), the keychain, or runs a command that sends anything to a model. Tests use `t.TempDir()` homes and pass every path in; a test that needs a frontend command calls the function behind it, never `cmd.Execute()` on a command that reaches the network.
- No committed code reads CL's files. The migration is a one-off, uncommitted script (Task 3) that never writes CL's files.
- Records are append only, 0600 files in the 0700 store folder; each append takes a short per-file lock; detection's run lock (`Store.Lock`) stays separate.
- Every transcript-derived text is made plain (control characters removed) before a terminal draws it.
- Wording: "applied · N since" for recurrence; "verified" and "regressed" never inferred from recurrence.
- Keys in the view: `y` keep, `x` drop, `t` type, space mark, `s` session, `r` review queue, `w` window (7d, 30d, 90d, all; 30d default), `j/k`, `J/K` detail scroll, `g/G`, PgUp/PgDn, `Esc` back, `/` filter. `E` opens the view (builder may move it if taken), `:evals` too.
- Controller first: no business logic in `cmd`, `tui` or `web` files.
- Docs in the same PR: `docs-site/src/content/docs/guides/evals.mdx`, `.claude/CLAUDE.md` operations table, the work log `docs/superpowers/plans/2026-12-19-evals-phase2.md`.

## Review Focus

1. Duplicate decisions: the same correction reviewed twice (keep, then drop, then keep) must end as the latest verdict, counted once, and visible again in the suite. Pinned in Task 1.
2. A correction kept in aimux and dropped in CL must end kept after the migration, and a second run must add nothing. Checked in Task 3's dry run.
3. A torn or unreadable line in any of the four record files must be counted and shown, never make a pattern vanish. Pinned in Task 4.
4. A terminal 70 columns wide must still show the correction text. Pinned in golden 70x30, Task 5.
5. A correction of kind preference with a failure type must count under "(preferences)" only, once. Pinned in Task 4.


### Task 1: The review record and `aimux evals review`

**Files:**
- Create: `internal/evals/review.go`, `internal/evals/review_test.go`
- Modify: `internal/evals/store.go` (reviews path, `AppendReview`, `Reviews`, per-file append lock shared with `AppendCorrections`)
- Create: `internal/controller/evals_review.go`, `internal/controller/evals_review_test.go`
- Modify: `cmd/aimux/cmd/evals.go` (subcommand `review`), `cmd/aimux/cmd/evals_test.go`

**Interfaces:**
- Produces: `evals.ReviewSchema = "review/v1"`; `type evals.Review struct { Schema, CaseKey, Verdict string; FailureType *string; Kind *string; At time.Time; By string }` (json `schema, case_key, verdict, failure_type, kind, at, by`); verdicts `evals.VerdictKeep = "keep"`, `VerdictDrop = "drop"`, `VerdictRetype = "retype"`; `(Review) Validate() error`; `evals.LatestReviews([]Review) map[string]Review` (latest `At` wins; ties: later line wins); `(Store) AppendReview(Review) error`; `(Store) Reviews() ([]Review, []string, error)`.
- Produces: `controller.Review(store evals.Store, caseKey, verdict string, failureType, kind *string, now time.Time) error`; `controller.ReviewState(c evals.Correction, latest map[string]evals.Review) (verdict string, failureType *string, kind string)`: the correction as reviewed (type and kind overridden by the latest review that set them; verdict "" means new).
- Produces: `controller.ReviewQueue(store evals.Store, window time.Duration, now time.Time) (CorrectionList, error)`: corrections with no review, oldest pattern first.

- [ ] **Step 1: Write the failing tests**
  - `TestReview_Validate`: a keep with no type passes; an unknown verdict, an empty case key (not 12 hex digits) and a retype with neither type nor kind fail.
  - `TestLatestReviews`: keep then drop then keep for one case gives keep; a retype after a keep keeps the verdict keep and the new type (verdict and type independent).
  - `TestStore_AppendReview`: two appends read back in order; file mode 0600; a torn last line is reported as a problem, not an error.
  - `TestControllerReview_DropThenKeep`: after drop then keep, `ReviewQueue` does not list the case and `ReviewState` says keep.
  - `TestReviewLoop` (cmd): drives the review loop function (not the cobra command) with input `"y\nx\nt\n2\nq\n"` over three temp-store corrections; asserts verdicts keep, drop, retype to the second listed type, and that output contains no control characters.
- [ ] **Step 2: Run them; they fail**: `go test ./internal/evals/ ./internal/controller/ ./cmd/aimux/cmd/ -run 'Review' -count=1` fails on undefined names.
- [ ] **Step 3: Implement** the record and store methods; `controller.Review`; and in `cmd/aimux/cmd/evals.go` the subcommand `review [--since 30d]` whose loop is `reviewLoop(in io.Reader, out io.Writer, store evals.Store, list controller.CorrectionList, types evals.FailureTypes, now func() time.Time) error`, modelled on `aimux tools review`: each correction shows project, type, what you asked, the agent's excerpt and what you said (plain text), then `y keep · x drop · t type · s skip · q quit`.
- [ ] **Step 4: Run them; they pass**, then `go test ./... -timeout 300s` (only `TestClaudeDiscover_SnapshotFactsInsteadOfPs` and `TestWorkWrapperInSandboxImage` may fail, as on main).
- [ ] **Step 5: Docs and commit**: `evals.mdx` gains "Reviewing"; CLAUDE.md operations table gains "Review a correction | `Review()`"; commit `feat(evals): review corrections (keep, drop, retype)`.

### Task 2: aimux's own failure types, and the pattern fix

**Files:**
- Modify: `internal/evals/records.go` (`KindPattern = "pattern"` for `Fix`: a `failure_type`, no `case_key`, statuses proposed, approved, dropped, applied), `internal/evals/records_test.go`
- Modify: `internal/evals/store.go` (`failure-types.json` path; `(Store) FailureTypes() (FailureTypes, error)`, missing file is an empty list; `(Store) AddFailureType(FailureType) error`; `(Store) AppendFix(Fix) error`; `(Store) Fixes() ([]Fix, []string, error)`)
- Modify: `internal/controller/evals_review.go` (keeping or retyping to a `new:<name>` adds it to the list)
- Modify: `cmd/aimux/cmd/evals.go` (detection reads `Store.FailureTypes`; delete `detectFailureTypes`; subcommand `types`)
- Delete: `internal/evals/types.go`, `internal/evals/types_test.go` (`FailureTypesFromCL`: no runtime code reads CL)

**Interfaces:**
- Produces: `evals.KindPattern`; `Store.FailureTypes`, `Store.AddFailureType`, `Store.AppendFix`, `Store.Fixes`.

- [ ] **Step 1: Write the failing tests:** `TestFix_PatternKind` (valid with a type and no case; invalid with a case, without a type, or with status verified); `TestStore_FailureTypes` (missing file is empty, add twice keeps one, file 0600); `TestReview_KeepsNewType` (keeping a correction typed `new:claims_unseen_output` adds `claims_unseen_output` to the list); `TestEvalsTypes` (the writer prints the list, plain text).
- [ ] **Step 2: Run them; they fail.**
- [ ] **Step 3: Implement**; `grep -rn 'cl-failure\|FailureTypesFromCL\|\.claude' internal/evals cmd/aimux/cmd/evals.go` returns nothing.
- [ ] **Step 4: Run them; they pass;** full suite.
- [ ] **Step 5: Docs and commit:** `evals.mdx` "Failure types"; `feat(evals): aimux's own failure types and pattern fixes`.

### Task 3: The one-off migration from CL (no code committed)

Not a code task: nothing from it enters the repository.

- [ ] **Step 1:** In the session scratchpad, write a throwaway script that reads CL's files (spec Part 3) and builds aimux records through `internal/evals` types (a `go run` file outside the module's committed tree, or Python writing the same JSON); store path and CL folder passed in.
- [ ] **Step 2: Dry run** into a temp store; report the counts (corrections, matched, ambiguous, kept, dropped, unmatched, fixes, types, CL only, aimux only) and three sample records of each kind.
- [ ] **Step 3: The owner approves** the report.
- [ ] **Step 4: Back up** `~/.aimux/evaluations`, run for real, read every file back with `aimux evals patterns --since all` and `ReadLines` (0 unreadable lines), and compare the counts with the dry run.
- [ ] **Step 5: Delete the script;** record the counts in the work log.

### Task 4: Patterns

**Files:**
- Create: `internal/controller/evals_patterns.go`, `internal/controller/evals_patterns_test.go`
- Modify: `cmd/aimux/cmd/evals.go` (subcommand `patterns`)

**Interfaces:**
- Consumes: `ReviewState`, `LatestReviews`, `Store.Fixes`.
- Produces: `controller.Patterns(store evals.Store, window time.Duration, now time.Time) (PatternReport, error)`; `PatternReport{Patterns []Pattern; Total, New, Unreadable int}`; `Pattern{ID, Label string; All, New int; Weeks [13]int; Newest time.Time; Fixes []PatternFix}`; `PatternFix{At time.Time; Where string; Since int}`. IDs: a failure type, `"preferences"`, `"untyped"`. Rows sorted by New, then All.
- Produces: `controller.PatternCorrections(store evals.Store, id string, window time.Duration, now time.Time) (CorrectionList, map[string]evals.Review, error)`, newest first.

- [ ] **Step 1: Write the failing tests:** `TestPatterns_Counts` (two types; a preference with a type counts only under preferences; one untyped; `Weeks` boundary of week 13 in the oldest bucket); `TestPatterns_ReviewsApply` (a dropped correction leaves the counts, a retyped one moves); `TestPatterns_FixSince` (a pattern fix on Dec 1 and one correction after: `Since == 1`); `TestPatterns_Unreadable` (a torn line in corrections and one in reviews: `Unreadable == 2`, other patterns still listed).
- [ ] **Step 2: Run them; they fail.**
- [ ] **Step 3: Implement**; `aimux evals patterns [--since 30d] [--json]` prints the spec's first sketch as plain text.
- [ ] **Step 4: Run them; they pass;** full suite.
- [ ] **Step 5: Docs and commit:** `feat(evals): patterns`.

### Task 5: The TUI Evals view

**Files:**
- Create: `internal/frontend/tui/views/evals.go`, `internal/frontend/tui/views/evals_test.go`
- Modify: `internal/frontend/tui/app.go` (`viewEvals`, `E`, `:evals`, a reader set like `SetSystemReader`), `internal/frontend/tui/render.go` (`viewKeysHint` for the view), `internal/frontend/tui/views/system.go` (page 7 line opens the view)
- Create: golden screens `internal/frontend/tui/testdata/screens/evals-patterns-120x30.golden`, `evals-pattern-90x30.golden`, `evals-pattern-70x30.golden`, `evals-queue-120x30.golden`
- Modify: `cmd/aimux/main.go` (wire the reader: Patterns, PatternCorrections, Review, FailureTypes over the real home, in `cmd` only)

**Interfaces:**
- Consumes: Task 1, 2 and 4 controller functions, passed in as a reader struct `views.EvalsReader{Patterns, Corrections, Review, Types func(...)}` so tests supply temp-store versions.
- Produces: `views.NewEvalsView(r EvalsReader) *EvalsView`, with `SetSize`, `SetNow`, `Update(tea.KeyMsg)`, `View() string`.

- [ ] **Step 1: Write the failing tests**
  - `TestEvalsView_Patterns`: rows, the week strip, "applied · 1 since", "none" where a type has no fix.
  - `TestEvalsView_OpenAndReview`: Enter opens a pattern; `y` records keep through the reader; `x` drop; space then `y` keeps two marked rows; `t` offers the types.
  - `TestEvalsView_Scroll`: 40 corrections on a 30-line screen: the selection stays visible at the bottom; `J` scrolls the detail and moving resets it.
  - `TestEvalsView_Window`: `w` cycles 7d, 30d, 90d, all and the header says it.
  - `TestEvalsView_Plain`: escape sequences in what you said never reach the screen.
  - The four golden screens; `TestScreens_EveryViewHasAGoldenScreen` passes.
- [ ] **Step 2: Run them; they fail.**
- [ ] **Step 3: Implement** the view per the spec's screens, "Time and scrolling". Reading is off the UI thread, as the System view does.
- [ ] **Step 4: Run them; they pass** (`go test ./internal/frontend/tui/... -count=1`, then `-update` only for the new goldens, read the diff); full suite.
- [ ] **Step 5: Look at it like a user:** build to a scratch path, run the TUI with `HOME` set to a temp home seeded by `aimux evals import-cl --from <fixture>`, open `E`, review a few, check 70 columns. Then docs (`tui-keybindings.mdx`, `evals.mdx`) and commit `feat(evals): a view of its own in the TUI`.

### Task 6: The dashboard Evals tab (read only) and the week-old reminder

**Files:**
- Modify: `internal/frontend/web/server.go`, `internal/frontend/web/handlers.go`, `internal/frontend/web/evals_test.go`, `internal/frontend/web/smoke_test.go` (with a configured reader backed by a temp store)
- Create: `web/src/components/EvalsView.tsx`, `web/src/components/evals.ts`, `web/src/components/evals.test.ts`
- Modify: `internal/controller/system_overview.go` (reminder), its test; `.claude/CLAUDE.md` parity table (dashboard reviewing recorded as a gap until owner-only access)

**Interfaces:**
- Consumes: `Patterns`, `PatternCorrections`.
- Produces: `GET /api/evals/patterns?since=`, `GET /api/evals/corrections?type=&since=`.

- [ ] **Step 1: Write the failing tests:** handler tests for each endpoint (temp store); smoke entries that assert 200 and JSON; `evals.test.ts` for the week strip and the fix wording; `TestSystemOverview_EvalsWaiting`: new corrections older than 7 days make the line say "N corrections waiting since <date>".
- [ ] **Step 2: Run them; they fail.**
- [ ] **Step 3: Implement**; the tab follows the System tab's components and keys, no write actions.
- [ ] **Step 4: Run them; they pass;** `npm run build`, `node --test web/src/components/*.test.ts`, full Go suite; check in a browser against a temp home.
- [ ] **Step 5: Docs and commit**: `web-dashboard.mdx`; `feat(evals): the dashboard Evals tab, read only`.
