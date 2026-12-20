# Evals: a view of its own, review, and the move from continuous learning

Status: approved by the owner on 2026-12-20, revised the same day: continuous learning (CL) is migrated once, and
nothing aimux ships keeps reading or knowing CL ("don't create commands that will be outdated"). Builds phase 3 of
the eval design (research wiki, `wiki/agentic-evals/my-eval-loop/aimux-eval-engine-design.md`; reconciled in
`2026-12-19-evals-reconcile.md`).

## Intent

The eval engine's first goal, in the owner's words: "When I correct an agent, the fix lands in my rules, skills,
hooks, tools or knowledge, and a test checks it keeps holding." What the owner acts on is therefore a pattern, not a
single correction: 37 corrections of `verify_before_concluding` call for one fix, not 37 decisions.

Today aimux detects corrections (`aimux evals detect`, 175 recorded) and lists them on page 7 of the System screens.
The owner found that page cramped ("the TUI UI is not great") and expected a view of its own, designed for reading
many corrections over time. CL, which aimux replaces, holds the owner's history: 1,012 sessions analysed, 840
corrections, 174 kept and 69 dropped in review, 253 fixes logged, 21 failure types. That history moves into aimux's
own records once; from then on the loop is aimux's alone:

```
detect → review (keep, drop, type) → patterns → fix proposals → a check that the fix holds
└────────────── this design ──────────────┘    └──────── next: phase 4 ────────┘
```

![Data flow: a one-off migration and detection fill aimux's store; Review and Patterns feed every frontend](assets/evals-view-flow.png)

## Goals

1. See the patterns: which failure types recur, how often, when, and what has happened since each fix (proof that
   a fix works comes from replays, phase 4).
2. Review in place: keep a correction, drop it, or change its type, without leaving the view.
3. Read a correction whole: what you asked, what the agent did, what you said (up to 2,000 characters).
4. One answer on every frontend: the TUI view, the dashboard and the CLI read the same controller functions.
5. aimux owns its records: corrections, reviews, fixes and failure types all live in `~/.aimux/evaluations`.
6. CL's history moves across once, so patterns and fixes start from everything already known.

## Non-goals

- A standing CL import or comparison command. The migration runs once and is removed at the switch-over.
- Proposing fixes (phase 4).
- The weekly replay and scoring (phases 4 and 5).
- Detection in Codex sessions.
- Owner-only access to the dashboard (a dashboard-wide item of its own).

## Anti-goals

- Code in the `aimux` binary that reads CL's files, so nothing goes stale when CL is retired.
- Busywork: a review that asks one decision per correction when one per pattern would do. The queue is a mode, not
  the front door.
- A table that only scrolls: a long correction must be readable without leaving the list.
- Anything that touches the owner's real data from a test (see the incident in `2026-12-19-evals-phase2.md`).
- Writing to CL's files.

## Approaches

| Approach | What it is | Trade |
|---|---|---|
| **A. Patterns first (chosen)** | Opens on failure types with counts, a week strip and fix state; Enter opens a pattern's corrections; review happens in place; the review queue is a mode (`r`) | Matches the goal (one fix per pattern); one more level than a flat list |
| B. Inbox first | One correction at a time, newest first, keep or drop, next | Fast to clear, blind to patterns |
| C. Timeline first | Corrections grouped by day | A diary, equally blind to patterns |

For the migration: a one-off data move (chosen), a throwaway script that is never committed, over an
`aimux evals import-cl` command or a program kept in the repo (both code that goes stale once CL is gone) or reading
CL in place (aimux would depend on CL forever).

## Part 1: the review record

Phase 1's contracts cover a drop (`Exclusion`) and a fix (`Fix`). A keep and a change of type have no record, so
one is added: `reviews.jsonl`, one line per decision, append only.

```
{"schema":"review/v1","case_key":"…","verdict":"keep|drop|retype","failure_type":"…","kind":"…","at":"…","by":"owner"}
```

Reviews are authoritative: the latest review of a case wins, so a keep after a drop brings the case back. Exclusions
are derived from reviews, never written twice. Verdict and type are independent: a retype keeps the verdict, and a
keep keeps the type. Kind is a field of its own: "(preferences)" counts corrections of kind preference whatever
their type, and a review may change the kind. A correction with no review is "new".

All writers (detection, review, the migration) append to the same folder; each append takes a short per-file lock,
and detection's run lock stays its own, so a review is never blocked by a running detection.

`controller.Review(store, caseKey, verdict, type, kind)` is the one function the TUI and the CLI call. The dashboard
reads only, until owner-only access exists.

## Part 2: aimux's own failure types and pattern fixes

- **Failure types** live in the store, `failure-types.json` (the `failure-types/v1` contract). Detection reads it
  from there and from nowhere else. Detection may propose a new type (`new:<name>`); keeping a correction with a
  proposed type, or choosing "add as a new type" in a retype, adds it to the list. `aimux evals types` prints it.
- **Pattern fixes.** A fix usually answers a pattern, not one case, and one pattern can have several. The `Fix`
  contract gains a kind `pattern`: a fix with a `failure_type` and no `case_key` (statuses proposed, approved,
  dropped, applied; "verified" and "regressed" stay for case fixes checked by a replay). Phase 4 writes these when
  it proposes fixes; the migration writes CL's.

## Part 3: the one-time migration from CL

A one-off data move, not code in the repository: a throwaway script, kept out of the repo, runs once after Task 2
(aimux's own records exist). It runs as a dry run first; the owner reads its report and approves; then it runs for
real, its output is checked against the dry run's counts, and the script is deleted. It reads CL's files and
appends aimux records through the formats aimux already validates (`ReadLines` reads every line back after the
move); it never writes CL's files.

| CL file | Becomes |
|---|---|
| `pending-learnings/*.json`, `test_cases` | corrections, `detector.model: "cl"`, `legacy_key` = CL's case key |
| `cl-kept-lessons.jsonl` | reviews, verdict keep, `by: "cl"` |
| `cl-dropped-lessons.jsonl` | reviews, verdict drop, `by: "cl"` |
| `cl-fix-log.jsonl` | pattern fixes, status applied, target from `where` (as CL wrote it when it names none of the five) |
| `cl-failure-clusters.json` | `failure-types.json` |

CL's records, as read on 2026-12-20 (fields only): a `pending-learnings` file has `session_id`, `timestamp`,
`test_cases` (each `user_prompt`, `wrong_response`, `correction`, `correction_msg_index`, `context`,
`skills_invoked`, `tools_used`), `proposals`, `cluster_hits`; a kept lesson `uid`, `session_id`, `cluster`, `fix`,
`summary`, `date`; a dropped lesson `uid`, `session_id`, `cluster`, `reason`, `date`; a fix-log line `cluster`,
`where`, `note`, `checks`, `date`.

Identity: an imported correction and an aimux correction are the same when they share the session and the owner's
words (whitespace folded, the first 200 characters equal); session and turn alone are not enough. An ambiguous match
is reported and both are kept. The migration never overrides a review the owner made in aimux.

Its report is also the one comparison of the two detectors, per correction: for sessions both read, how many each
found that the other did not. A first count (2026-12-20): aimux missed one session CL caught, and found corrections
in 17 where CL found none.

## Part 4: the Evals view

`controller.Patterns(store, window, now)` returns, per failure type (plus "preferences" and "no type yet"):
corrections in the window, how many are new, counts per week for the last 13 weeks, the newest, and the pattern
fixes for that type, each with what has happened since: "applied · 0 since (14d)" or "applied · 3 since". That is
recurrence, not proof: no new correction can mean no relevant work or a missed detection, and a new one may be
another problem of the same type.

### Screens (TUI)

Opened with `E` from anywhere, or `:evals`. Page 7 of the System screens stays as a one-line summary that opens
this view.

Patterns (the front door):

```
EVALS   1,015 corrections · 22 new · window 30d (w)

  PATTERN                         ALL  NEW  13 WEEKS        LAST    FIX
❯ verify_before_concluding         37    9  ▁▂▁▃▅▇▆         2h ago  applied · 0 since
  dont_overstate_or_assume_facts   28    6  ▁▁▂▂▄▆▅         1d ago  none
  match_audience_and_depth         15    2  ▂▁▁▂▃▂▃         1d ago  applied · 3 since
  (preferences)                    41    4  ▁▂▂▃▄▅▄         3h ago  -
  (no type yet)                    44   44                          -
 Enter open · r review new · w window · / filter · ? help
```

A pattern (list on top, the selected correction whole below):

```
verify_before_concluding · 37 · 9 new                       y keep · x drop · t type · s session · Esc back
  Dec 19 23:01  research   I don't see the ten sessions as short phase timelines   new
❯ Dec 18 14:12  aimux      you said it passed, but you never ran the e2e tests     new
  Dec 16 09:40  research   check the doc before claiming it says that              kept
 ──────────────────────────────────────────────────────────────────────────────────────
 YOU ASKED   run the suite and tell me if the branch is ready
 AGENT SAID  All tests pass, the branch is ready to merge.
 YOU SAID    you said it passed, but you never ran the e2e tests …
```

The review queue (`r`): the same two panes over every new correction, oldest pattern first, so keeping or dropping
moves to the next one; the header counts down ("9 of 22").

### Time and scrolling

- Window `w` cycles 7d, 30d, 90d, all; 30d by default. The week strip always shows 13 weeks.
- Times are relative in lists ("2h ago", "Dec 18" past a week) and absolute in the detail.
- Keep is `y` and drop is `x` (k moves the cursor). Several rows can be marked (space) and reviewed together.
- The list scrolls with the selection (j/k, PgUp/PgDn, g/G); the detail pane scrolls on its own (J/K) and resets
  when the selection moves.
- Under 100 columns the list drops PROJECT and the week strip shrinks; under 70 the detail pane takes the full width
  below the list. No row is cut before its text starts.
- Every text from a transcript is made plain (no control characters) before it is drawn.

### Dashboard and CLI

- Dashboard: an Evals tab with the same two levels, read only, over `GET /api/evals/patterns` and
  `GET /api/evals/corrections?type=&since=`. Reviewing there waits for owner-only access; the gap is recorded.
- The week-old reminder the reconcile agreed: when new corrections have waited a week, the System overview's Evals
  line says so ("12 corrections waiting since Dec 13").
- CLI: `aimux evals patterns`, `aimux evals review` (a keep, drop, type, skip loop like `aimux tools review`),
  `aimux evals types`.

## Build order

The owner chose this order over Codex's (one case end to end first): review and the view come first so the
corrections can be worked through; the FIX column stays thin so phase 4 can grow fixes without reworking screens.

1. The review record, `controller.Review`, `aimux evals review`.
2. aimux's own failure types and the pattern fix kind; detection stops reading CL's list.
3. The one-off migration (not committed): dry run, the owner approves, the move, a read-back check.
4. `controller.Patterns`; `aimux evals patterns`.
5. The TUI view (golden screens at 120x30, 90x30, 70x30).
6. The dashboard tab (read only) and the week-old reminder.

Each step is its own PR, test first, and no test reads the owner's home.

## Reviews

- Builder check (2026-12-20): six questions, settled above (CL's record shapes, type-level fixes, identity, drop
  then keep, preferences and proposed types, writers and locks).
- Codex (gpt-6.3-astra, 2026-12-20): approved patterns first; asked to separate recurrence from verification, to
  derive exclusions from reviews, to match identities strictly, to compare per correction, to defer dashboard
  writes, to restore the week-old reminder, and to fix the `k` clash. All taken. Its disagreement on order is the
  owner's decision (see Build order).

## Left to the builder

- The key, if `E` turns out to be taken.
- Sparkline glyphs and colours, within the System view's styles.

## Not verified

- That every kept lesson names a correction it can be matched to (the migration reports the match rate).
- The comparison counts above were taken once, on 2026-12-20, from the files as they were.
