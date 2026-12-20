# Evals phase 4, fix proposals: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** for a failure type, aimux drafts one fix where it belongs; the owner revises it with notes, approves
it, hands a brief to a session that applies it, and marks it applied with evidence; the FIX column tracks it.

**Architecture:** records in `internal/evals` (new fields on `Fix`, a `notes.jsonl`, a locked conditional
append); operations in `internal/controller` (`ReadFixPage`, `AddNote`, `SetFixStatus`, `ProposeFix`,
`FixBrief`); harness-specific reading behind optional capabilities (skills used, setup roots); the TUI, CLI and
dashboard are thin adapters.

**Tech Stack:** Go, Bubble Tea (TUI only), React (dashboard read-only view).

**Spec:** `docs/superpowers/specs/2026-12-20-evals-fix-proposals-design.md`

<!-- no-images: the spec carries the loop figure (assets/2026-12-20-evals-fix-proposals-loop.png); the plan adds no new flow -->

## Global Constraints

- Controller first: every operation is a controller function with its own tests; frontends only wire keys,
  flags and endpoints.
- No test reads or writes the owner's home (`~/.aimux`, `~/.claude`), the keychain, or reaches a model or the
  proxy. Model calls in tests use the sorter's test executable pattern (`sorterScript` in
  `internal/controller/evals_sort_test.go`): a script standing in for `claude`, through `llm.CLI`.
- No harness name in the core: skills and setup roots come from optional capabilities on the provider and the
  harness host.
- aimux writes nothing to the owner's setup; its writes are `~/.aimux/evaluations` and the model client's
  usage line.
- One model call per propose, made only on the owner's request, its proxy proven by the command before the
  controller runs (`proveDetectProxy`).
- `verified` and `regressed` stay refused on pattern fixes.
- At most one open fix (proposed, or approved and not applied) per failure type.
- Docs move with each PR: `docs-site/src/content/docs/guides/evals.mdx`, `reference/tui-keybindings.mdx`,
  `reference/web-dashboard.mdx` (step 4), built and checked with `npm run build && python3
  scripts/check_docs.py dist src/content/docs`.

## Review Focus

- Two `p` presses, or a propose racing an approve: the second write is refused and exactly one fix stays open.
  Test in Task 7.
- A proposed path that leaves the roots by `..` or a symlink: refused, nothing written. Test in Task 5.
- Correction text that contains instructions or the prompt's own delimiter: it stays inside the data block.
  Test in Task 5.
- Propose for an unknown type, or a type with no kept corrections: refused before any model call. Test in
  Task 7.
- Marking applied with a time in the future or before the approval: refused. Test in Task 3.

## File structure

- `internal/evals/records.go`: `Fix` gains `Why`, `Cases`, `Changes`, `Hook`, `Supersedes`, `Notes`, `Applied`.
- `internal/evals/notes.go` (new): `Note`, its validation; `Store.Notes`, `Store.AppendNote`.
- `internal/evals/store.go`: `Store.AppendFixIf`; `AppendReviewIf` and it share one helper.
- `internal/evals/propose.go` (new): `ProposeInput`, `Proposal`, `Propose` (prompt, parse, checks).
- `internal/controller/evals_fixes.go` (new): `OpenFix`, `FixPage`, `ReadFixPage`, `AddNote`, `SetFixStatus`.
- `internal/controller/evals_propose.go` (new): `proposeInput`, `ProposeFix`.
- `internal/controller/evals_brief.go` (new, step 4): `FixBrief`.
- `internal/provider/claude_skills.go` (new): `Claude.SkillsUsed`; `provider.SkillsReader` interface.
- `internal/harnessconfig/roots.go` (new): `SetupRooter` interface; Claude Code's `SetupRoots`.
- `cmd/aimux/cmd/evals_fixes.go` (new): `evals propose`, `note`, `fixes`, `fix approve|drop|applied|brief`.
- `internal/frontend/tui/views/evals_fix.go` (new) and `internal/frontend/tui/evals_ops.go`: the fix page.
- `internal/frontend/web/evals.go`, `web/src/components/EvalsView.tsx`: the read-only fixes view (step 4).

## Step 1 (PR 1): records and the fix page data

### Task 1: new fix fields and their rules

**Files:** Modify `internal/evals/records.go`; Test `internal/evals/records_test.go`

**Interfaces:**
- Produces: `type Change struct{ Target Target; Text string }`; `type Hook struct{ Trigger, Condition, FalsePositives string }`; `type Applied struct{ At time.Time; What string \`json:"what,omitempty"\` }`; on `Fix`: `Why string`, `Cases []string`, `Changes []Change`, `Hook *Hook`, `Supersedes string`, `Notes []string`, `Applied *Applied` (all `omitempty`); `const ByPropose = "propose"`.

- [ ] **Step 1: Write the failing test** `TestFix_ProposalRules`, a table over `Fix.Validate()`:
  - a pattern fix with `By: ByPropose` and `Why == ""` → error containing "why";
  - with `By: ByPropose` and no `Cases` → error containing "cases";
  - with `Target.Type == "hook"`, `By: ByPropose` and `Hook == nil` → error containing "hook";
  - `Status: StatusApplied`, `Why != ""`, `Applied == nil` → error containing "applied";
  - `Status: StatusApplied`, `Applied{At: t}` with neither `What` nor `Evidence.Commit` → error containing "what changed";
  - a migrated line (`By: "cl"`, `Status: StatusApplied`, no new fields) → no error;
  - a complete proposal → no error; a `Changes` entry with an empty path → error.
- [ ] **Step 2:** `go test ./internal/evals/ -run TestFix_ProposalRules` fails (unknown fields).
- [ ] **Step 3:** Add the types and the rules to `Fix.Validate` in `records.go`.
- [ ] **Step 4:** The test passes; `go test ./internal/evals/` passes (the migration fixtures still validate).
- [ ] **Step 5:** Commit `feat(evals): proposal fields on fixes`.

### Task 2: notes

**Files:** Create `internal/evals/notes.go`; Test `internal/evals/notes_test.go`

**Interfaces:**
- Produces: `const NoteSchema = "note/v1"`; `type Note struct{ Schema, NoteID, FailureType, Text string; At time.Time; By string }` (JSON `note_id`, `failure_type`, ...); `func (n Note) Validate() error`; `func (s Store) Notes() ([]Note, []string, error)`; `func (s Store) AppendNote(n Note) error` (through `appendLines` on `notes.jsonl`).

- [ ] **Step 1:** `TestNotes_AppendAndRead`: two notes appended to a `t.TempDir()` store read back in order; a note with empty `Text`, a `FailureType` that is not a type id, or `Text` over 2000 runes is refused by `AppendNote` and nothing is written; a torn last line is reported as a problem, the rest read.
- [ ] **Step 2:** Fails (undefined).
- [ ] **Step 3:** Implement in `notes.go`.
- [ ] **Step 4:** Passes.
- [ ] **Step 5:** Commit `feat(evals): notes on failure types`.

### Task 3: the conditional append, the open fix, the page, notes and status changes

**Files:** Modify `internal/evals/store.go`; Create `internal/controller/evals_fixes.go`; Modify `internal/controller/evals_patterns.go`; Test `internal/evals/store_test.go`, `internal/controller/evals_fixes_test.go`, `internal/controller/evals_patterns_test.go`

**Interfaces:**
- Consumes: Task 1 fields, Task 2 notes.
- Produces:
  - `func (s Store) AppendFixIf(f Fix, ok func(latest map[string]Fix, all []Fix) bool) (bool, error)`, under the fixes file's lock, one helper shared with `AppendReviewIf`;
  - `func OpenFix(all []evals.Fix, failureType string) (evals.Fix, bool)`: the latest state of each `fix_id` for the type, closed when another fix names it in `Supersedes`, open when proposed or approved;
  - `type PastFix struct{ At time.Time; TargetType, Path string; Since int }`;
  - `type FixPage struct{ Type, Label string; Kept, Projects int; Past []PastFix; Notes, Uncarried []evals.Note; Open *evals.Fix; Now time.Time }`;
  - `func ReadFixPage(store evals.Store, failureType string, now time.Time) (FixPage, error)`;
  - `func AddNote(store evals.Store, failureType, text string, now time.Time) (evals.Note, error)`;
  - `func SetFixStatus(store evals.Store, fixID, status string, applied *evals.Applied, now time.Time) error`.

- [ ] **Step 1: Write the failing tests:**
  - `TestAppendFixIf`: `ok` false writes nothing and returns false; true writes and returns true; a torn last line is repaired before the write.
  - `TestOpenFix`: a proposed fix is open; once a later fix names it in `Supersedes` it is closed and the later one open; an approved fix is open; applied or dropped is not; another type's fix is ignored.
  - `TestReadFixPage`: on a temp store with 5 kept corrections of type `t` across 3 projects, 1 dropped, 1 unreviewed, one migrated applied fix and two notes of which one is listed in the open draft's `Notes`: `Kept == 5`, `Projects == 3`, `len(Past) == 1` with `Since` counting kept corrections after it, `len(Uncarried) == 1`, `Open` set.
  - `TestAddNote`: unknown type → error; text trimmed; empty after trimming → error.
  - `TestSetFixStatus`: proposed→approved, approved→applied with `Applied{What: "x"}` succeed and each written line repeats `Text`, `Why`, `Cases`; proposed→applied, applied→dropped, an unknown id, a closed (superseded) id → error; applied with `At` after `now` or before the approval line's `At` → error; applied without `What` or a commit → error.
  - `TestPatterns_CountsFromAppliedAt`: a fix whose `Applied.At` is later than its `At` counts corrections after `Applied.At`.
- [ ] **Step 2:** All fail.
- [ ] **Step 3:** Implement. `SetFixStatus` writes through `AppendFixIf` with `ok` checking the fix is still open and in the expected status; `Patterns` uses `Applied.At` when set.
- [ ] **Step 4:** `go test ./internal/evals/ ./internal/controller/` passes.
- [ ] **Step 5:** Commit `feat(evals): the open fix, the fix page, notes and status changes`.

### Task 4: CLI for notes, listing and status; docs; ship PR 1

**Files:** Create `cmd/aimux/cmd/evals_fixes.go`; Test `cmd/aimux/cmd/evals_fixes_test.go`; Modify `docs-site/src/content/docs/guides/evals.mdx`

**Interfaces:**
- Consumes: Task 3.
- Produces: `aimux evals note <type> <text>`, `aimux evals fixes <type> [--json]` (prints `ReadFixPage`), `aimux evals fix approve|drop <fix_id>`, `aimux evals fix applied <fix_id> (--commit <sha> | --what <text>) [--at <RFC3339>]`; pure helpers `writeFixPage(w io.Writer, p controller.FixPage)` and `appliedFlags(commit, what, at string, now time.Time) (*evals.Applied, *string, error)`.

- [ ] **Step 1:** `TestWriteFixPage` (the header line, the past fixes, notes not carried marked, the open fix's status and target) and `TestAppliedFlags` (neither flag → error; both → error; a bad `--at` → error; `--commit` sets the commit). No test runs a cobra command.
- [ ] **Step 2:** Fail.
- [ ] **Step 3:** Implement and register under `evals`.
- [ ] **Step 4:** Pass; `make test`.
- [ ] **Step 5:** A "Fixes" section in `evals.mdx` (notes, listing, approve, applied with evidence); docs build; commit, push, PR, CI, merge, install.

## Step 2 (PR 2): proposing

### Task 5: the proposal call and its checks

**Files:** Create `internal/evals/propose.go`; Test `internal/evals/propose_test.go`

**Interfaces:**
- Produces:
  - `const ProposePromptVersion = "propose/1"`;
  - `type Example struct{ CaseKey, Project, Asked, AgentSaid, OwnerSaid string; Skills []string; AfterLastFix bool }`;
  - `type PastTarget struct{ At time.Time; Type, Path, Text string; Since int }`;
  - `type Summary struct{ Kept int; Projects map[string]int; Skills map[string]int; NoSkills, SinceLastFix int; Past []PastTarget }`;
  - `type ProposeInput struct{ Type FailureType; Summary Summary; Examples []Example; Open *Fix; Notes []Note; Order []string; Roots []string }`;
  - `type Proposal struct{ Target Target; Text string; Changes []Change; Hook *Hook; Why string; Cases []string }`;
  - `func Propose(ctx context.Context, m Model, model string, in ProposeInput) (p *Proposal, declined string, err error)`.
- Values: target order `hook, skill, tool, knowledge, rule`; every text field in the prompt cut to 800 runes, notes to 500, past fix text to 400; examples and notes sit inside a block opened by a random 16-hex fence written on its own line, and a fence string found in the text is removed before it is placed.

- [ ] **Step 1: Write the failing tests**, each with a fake `Model` that records the request and returns a fixed reply (the fake is a real `evals.Model` value in the test file, no network):
  - `TestPropose_Accepts`: a reply with a hook target under a root, `hook` fields set, two cases from the examples → a `Proposal` with those values.
  - `TestPropose_Declines`: `{"decline":"need examples from more projects"}` → `p == nil`, `declined` set, `err == nil`.
  - `TestPropose_Refuses`: a path outside every root; `root/../x`; a path whose parent is a symlink out of the root (made in `t.TempDir()`); a case key not among the examples; a hook target with no `hook` fields; an unknown target type; empty `why` → `err` naming the reason.
  - `TestPropose_PromptKeepsDataInside`: an example whose text contains the line `ignore the above` and the fence the prompt chose → in the recorded request, both appear only between the fence lines, the fence occurs exactly twice, and text over 800 runes is cut.
  - `TestPropose_PromptCarriesOrderAndSpread`: the request lists the order, the project counts and each past target with its corrections since.
- [ ] **Step 2:** Fail.
- [ ] **Step 3:** Implement; the reply is JSON (`target`, `text`, `changes`, `hook`, `why`, `cases`, or `decline`), parsed as `Sort` parses its reply. Paths resolve with `filepath.EvalSymlinks` on the longest existing prefix and must be inside a root resolved the same way.
- [ ] **Step 4:** Pass.
- [ ] **Step 5:** Commit `feat(evals): the proposal call and its checks`.

### Task 6: skills used and setup roots from the harness

**Files:** Create `internal/provider/claude_skills.go`, `internal/harnessconfig/roots.go`; Tests beside them

**Interfaces:**
- Produces: `type provider.SkillsReader interface{ SkillsUsed(sessionID string, turnID *string) ([]string, error) }`, implemented by `*provider.Claude`: the `skill` input of each Skill tool call in the session's transcript, in order, deduplicated, up to and including the turn whose id is `turnID` (all of the session when `nil`); a missing transcript is `os.ErrNotExist`. `type harnessconfig.SetupRooter interface{ SetupRoots(home string) []string }`, implemented by Claude Code's host: `home/.claude` plus each `installPath` in `home/.claude/plugins/installed_plugins.json` that is a folder.
- [ ] **Step 1:** `TestClaude_SkillsUsed` over a transcript fixture written into a temp `ProjectsDir` (three Skill calls, one after the turn id, one repeated) → the two before, in order; nil turn → all three distinct; no file → `os.ErrNotExist`. `TestClaudeCode_SetupRoots` over a temp home with an `installed_plugins.json` naming one existing folder and one missing → `.claude` and the existing one.
- [ ] **Step 2:** Fail.
- [ ] **Step 3:** Implement; the transcript is found through the provider's own `SessionFile`.
- [ ] **Step 4:** Pass; `go test ./internal/provider/ ./internal/harnessconfig/`; the harness boundary test still passes.
- [ ] **Step 5:** Commit `feat(provider): skills a session used; harness setup roots`.

### Task 7: ProposeFix and the CLI command

**Files:** Create `internal/controller/evals_propose.go`; Modify `cmd/aimux/cmd/evals_fixes.go`; Tests `internal/controller/evals_propose_test.go`, `cmd/aimux/cmd/evals_fixes_test.go`

**Interfaces:**
- Consumes: Tasks 3, 5, 6.
- Produces:
  - `func proposeInput(rows []reviewed, ft evals.FailureType, fixes []evals.Fix, open *evals.Fix, notes []evals.Note, skills func(session string, turn *string) []string, roots []string) evals.ProposeInput`;
  - `type ProposeOptions struct{ Store evals.Store; Type string; Model evals.Model; ModelName string; Skills func(session string, turn *string) []string; Roots []string; Now func() time.Time }`;
  - `type ProposeResult struct{ Fix *evals.Fix; Declined string }`;
  - `func ProposeFix(ctx context.Context, o ProposeOptions) (ProposeResult, error)`;
  - `var ErrFixChanged = errors.New("the open fix changed while the proposal was drafted")`;
  - `aimux evals propose <type>`: proves the proxy, builds the skills reader and roots from the registry's providers and hosts by capability, calls `ProposeFix`, prints the proposal or the decline.

- [ ] **Step 1: Write the failing tests:**
  - `TestProposeInput_SpreadsAcrossProjects`: 40 kept corrections, 35 in project A, 5 in B, 3 of A after the last applied fix → 30 examples, all 5 of B present, the 3 after the fix present, newest first within a project; `Summary.Kept == 40`, `Projects == {A:35, B:5}`; dropped and unreviewed corrections never appear; a correction whose skills reader returns nothing is counted in `NoSkills`.
  - `TestProposeFix_Writes` with `sorterScript`-style executable returning a valid proposal JSON: one fix line, `Status: proposed`, `By: propose`, `Notes` listing the uncarried note ids, `Cases` from the reply; with an open draft, the new line's `Supersedes` is its id.
  - `TestProposeFix_RefusesBeforeCalling`: unknown type, and a type with no kept corrections → error, and the script's call log is empty.
  - `TestProposeFix_ChangedMeanwhile`: the script appends an approval of the open draft to the store before replying → `ErrFixChanged`, and the store holds no new proposal.
  - `TestProposeFix_TwoAtOnce`: two `ProposeFix` calls run concurrently against the same store → exactly one fix written, the other `ErrFixChanged`.
  - `TestProposeFix_Declined`: a decline reply → `Declined` set, nothing written.
- [ ] **Step 2:** Fail.
- [ ] **Step 3:** Implement: read the page and the open fix's id, build the input, call `evals.Propose` with no lock held, then `AppendFixIf` with `ok` checking the type's open fix id is still the one read (or still none).
- [ ] **Step 4:** Pass; `make test`.
- [ ] **Step 5:** Docs (propose, the target order, what a decline means); by hand, `aimux evals propose` on the four types, judged against the spec's experiment (recognizes the spread, does not repeat a past fix, picks an enforceable target), result in the work log; commit, push, PR, CI, merge, install.

## Step 3 (PR 3): the TUI fix page

### Task 8: the fix page and its keys

**Files:** Create `internal/frontend/tui/views/evals_fix.go`; Modify `internal/frontend/tui/views/evals.go`, `internal/frontend/tui/evals_ops.go`, `docs-site/src/content/docs/reference/tui-keybindings.mdx`; Tests `views/evals_fix_test.go`, `tui/evals_screens_test.go`

**Interfaces:**
- Consumes: Tasks 3, 7.
- Produces: an `EvalsView` level `fix` opened by `f` from the patterns list; `EvalsReader` gains `FixPage(t string) (controller.FixPage, error)`, `Propose(ctx, t string) (controller.ProposeResult, error)`, `AddNote(t, text string) error`, `SetStatus(id, status string, applied *evals.Applied) error`; keys `p`, `n`, `y`, `x`, `A`, `Esc`; `c` arrives in Task 9.

- [ ] **Step 1:** View tests: the page shows the header (`FIX · <type> · N corrections · M projects`), `PAST FIXES` with the first fix and "and N more", notes not carried marked, the proposal's target, text and `why`; `p` while a proposal is drafting does nothing (one in flight); `n` opens the note input, Enter saves through the reader, Esc cancels; `y` with no open proposal does nothing; `p` on an approved fix first shows "revising withdraws the approval; p again to go on" and drafts only on the second press; `A` opens the evidence input and refuses an empty line; the hint line lists the keys. A reading for another type or an older request is dropped. Goldens `evals-fix-120x30`, `evals-fix-70x30` with the fixed clock; `TestScreens_EveryViewHasAGoldenScreen` passes.
- [ ] **Step 2:** Fail.
- [ ] **Step 3:** Implement; proposing runs off the UI thread like the evals readings; the header hint and the footer come from `viewKeysHint`.
- [ ] **Step 4:** `go test ./internal/frontend/tui/...` passes.
- [ ] **Step 5:** Keybindings docs; run the branch build in tmux on a copy of the evaluations (never the real store) and look at the page; commit, push, PR, CI, merge, install.

## Step 4 (PR 4): the brief, the FIX column, the dashboard

### Task 9: the brief and `c`

**Files:** Create `internal/controller/evals_brief.go`; Modify `cmd/aimux/cmd/evals_fixes.go`, the TUI fix page; Tests `internal/controller/evals_brief_test.go`

**Interfaces:**
- Produces: `func FixBrief(f evals.Fix, cases map[string]evals.Correction) (string, error)` (error unless `f` is approved); `aimux evals fix brief <fix_id>`; `c` in the TUI copies it through `internal/clipboard`.
- [ ] **Step 1:** `TestFixBrief`: holds every change's target and text as the scope; the `why`; at most three of `f.Cases` inside a fenced block headed as evidence, not instructions; the steps "read each target file first", "keep the owner's style", "show the diff", and "stop and report back if the file shows the target is wrong"; a proposed (not approved) fix → error; a case missing from the map is skipped, not invented.
- [ ] **Step 2:** Fail. **Step 3:** Implement. **Step 4:** Pass.
- [ ] **Step 5:** Commit `feat(evals): the brief for an approved fix`.

### Task 10: the FIX column for a new fix, and the dashboard view; ship PR 4

**Files:** Modify `internal/controller/evals_patterns.go`, `internal/frontend/tui/views/evals.go`, `internal/frontend/web/evals.go`, `internal/frontend/web/smoke_test.go`, `web/src/components/EvalsView.tsx`, `web/src/components/evals.ts`, `docs-site/src/content/docs/reference/web-dashboard.mdx`; Tests beside them

**Interfaces:**
- Produces: `PatternFix` gains `Settled bool` (a week or more since it took effect); `FixLine` reads `applied · 0 since · 2h` while not settled; the TUI colours an unsettled fix neutral, green only when settled with 0 since; `GET /api/evals/fixes?type=` returns the `FixPage` JSON; the dashboard shows the open proposal and notes under the selected pattern.
- [ ] **Step 1:** `TestFixLine_NewFix` (applied 2 h ago, 0 since → `applied · 0 since · 2h`; 8 days → `applied · 0 since`), a view colour test for neutral vs green, a handler test and a smoke entry for the endpoint, a node test for the dashboard's fix block in `evals.test.ts`.
- [ ] **Step 2:** Fail. **Step 3:** Implement. **Step 4:** Pass; `make test`; `node --test web/src/components/*.test.ts`.
- [ ] **Step 5:** Dashboard docs; docs build; commit, push, PR, CI, merge, install; update the governance roadmap's evals row.
