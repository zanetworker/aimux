---
read: in-progress
---
# Evals phase 4: fix proposals

## Intent

The evals loop so far finds where the owner corrected an agent (detect), lets the owner judge each correction
(review), and groups them by failure type with a FIX column that counts corrections since the last fix
(patterns). Phase 4 closes the loop: for a failure type, aimux proposes one fix in the place it belongs, the
owner revises it with notes until it is right, approves it, and hands it to a Claude Code session to apply. The
FIX column then shows whether it holds.

The owner's attention is the scarce part. aimux does the drafting; the owner reads one proposal at a time,
writes a note when it is wrong, and says yes or no.

## Why now, and what the data says

Four failure types keep coming back after their fixes (counts since the last applied fix, from the FIX
column): `dont_overstate_or_assume_facts` 30, `scope_to_what_was_given` 16, `match_audience_and_depth` 16,
`wrong_names_or_concepts` 14.

What the records show about why, read on 2026-12-20 from `~/.aimux/evaluations`:

- The 13 fixes recorded for `dont_overstate_or_assume_facts` (all migrated from CL) landed in 12 different
  skills, one skill at a time (humanizer, poc-program, voice-orosz, issue-preview, and others).
- Its 129 kept corrections come from 13 projects; the other three types span 13, 14 and 7 projects.
- The `skills` field is empty on every correction: detection never fills it, so aimux cannot yet say which
  skill was in use when the agent went wrong.

So these are habits that cross every kind of task, and each past fix covered only the skill in use that day.
A proposal has to see the spread of a pattern and the fixes that did not hold, and say why its target is the
right level.

## Goals

- One proposal per failure type at a time, with its target (type and path), the change itself, and a short
  reason that names the corrections it answers and why earlier fixes did not hold.
- Notes on a failure type, written by the owner at any time and kept, that the next revision must answer.
- A revision from the notes on request, replacing the open proposal.
- Approve or drop. An approved fix is handed to a Claude Code session as a brief; aimux does not edit the
  owner's hooks, rules, skills, tools or knowledge itself.
- Marking a fix applied, after which the FIX column counts corrections since it.
- The same operations from the TUI, the CLI and (read-only first) the dashboard.

## Non-goals

- Applying fixes. The session the owner pastes the brief into does that, and the owner checks its diff.
- Proving a fix works by replay ("verified", "regressed"). Pattern fixes have no case to replay; the FIX
  column's count is recurrence, not proof, as the patterns page already says.
- Proposing fixes for single corrections (`kind: fix` with a `case_key`) or tips.
- Proposing in the background. A proposal costs a model call and is made only when the owner asks.

## Anti-goals

- aimux writing to `~/.claude`, the marketplace or any repo on its own. That would make a wrong proposal a
  change to the owner's setup without review.
- A proposal that repeats a fix already on record for the type, or lands in one more skill when the pattern
  spans many projects, without saying why that is enough this time.
- A queue of proposals the owner has to work through. There is one open proposal per type, at most.

## Approaches

**A. aimux drafts the proposal with one model call; a Claude Code session applies it (recommended).** aimux
gathers the type's definition, its kept corrections (newest first, at most 30, each with what was asked, what
the agent said and what the owner said, its project, and the skills its session invoked), the fixes on record
for it with each one's target, text and corrections since, the owner's notes, and the owner's target order.
One call through the model proxy, proven first as detect and sort already do, returns the proposal as JSON.
Applying is a hand-off: the approved fix becomes a brief the owner pastes into a session. Trades off: the model
sees file paths and past fix text but not the current contents of the target files, so a proposal can be
stale against a file changed since; the applying session reads the file and the brief says to.

**B. A Claude Code session drafts the proposal too.** aimux writes a brief per type and the session reads the
target files, then proposes. Richer proposals, because it reads the files; but each one takes a session, the
proposal does not come back to aimux as a record unless the session writes it, and revising from notes means
another session. Too heavy for "one proposal, a note, revise".

**C. aimux drafts and applies.** Rejected by the anti-goal above.

## The design

![The proposal loop for one failure type](assets/2026-12-20-evals-fix-proposals-loop.png)

### Records

- **Proposals are fixes.** A proposal is a `fix/v1` line with `kind: pattern`, the type in `failure_type`, its
  `target`, the change in `text`, `status: proposed`, `by: propose`. The statuses already exist (proposed,
  approved, dropped, applied); the latest line for a `fix_id` is its state, as with reviews.
- **New optional fields on a fix**, all empty on the 253 migrated lines and required on a new proposal:
  `why` (why this target, and why earlier fixes did not hold), `cases` (the case keys of the examples it
  answers, checked against the examples it was given, so the brief's examples never change later),
  `changes` (further target and text pairs when one fix needs several coordinated changes, such as a hook and
  its settings entry; `target` and `text` stay the primary one), `supersedes` (the fix it replaces), `notes`
  (the note ids its prompt carried), and `applied` (`at`, when the change took effect, and either
  `Evidence.Commit` or a line from the owner saying what changed).
- **Every status line repeats the whole proposal**, since the latest line for a `fix_id` replaces the earlier
  ones (`LatestFixes`); a status change never loses the text or the reason.
- **Open means proposed or approved and not yet applied.** At most one per type.
- **Revising is one line.** A revision is a new proposal with a new `fix_id` and `supersedes` set; the replaced
  draft is closed by reading, not by a second line, so a crash cannot leave two open drafts or none. The write
  happens under the fixes lock after checking that the open fix is still the one the revision started from
  (as `AppendReviewIf` checks a review), and refuses otherwise: two `p` presses, or a revision that would
  replace a draft the owner approved meanwhile. The model call runs before the lock is taken. Revising an
  approved fix withdraws its approval, and the page says so before `p` runs.
- **Notes** live in `notes.jsonl`, `note/v1`: `note_id`, `failure_type`, `text`, `at`, `by`. A note belongs to
  the type, not to a draft, so notes carry to the next draft. A draft records the note ids its prompt carried,
  and the page shows the notes no draft has carried yet; whether a draft answered a note is the owner's
  judgement, not aimux's.
- Every write goes through the store's `appendLines` under its file lock, as every evals write does.

### The target order

The owner's order: a hook first, then a skill's learned rules, a tool, knowledge, a rule. The prompt gives the
order and the rule for leaving it: take the earliest target that can carry the fix for every project the
corrections come from. A skill's learned rules fit only when the corrections share that skill; a pattern across
many projects needs a hook or a global rule. The reason must say which.

A hook proposal names its trigger (the event and tool), the condition it checks that can be observed in what
the agent sends, and the false positives it expects. Where no observable condition separates the mistake from
good work (`match_audience_and_depth` may be such a type), the hook is not the earliest target that can carry
it, and the proposal says so. The model may decline to propose when the evidence is too thin, and says what it
would need; a decline writes nothing.

### Proposing

`controller.ProposeFix(ctx, ProposeOptions{Store, Type, Model, Transcripts, Roots, Now})` gathers its inputs,
makes one call through `evals.Model` (production: the client detect and sort use, its proxy proven by the
command before the controller runs; tests: the sorter's test executable pattern, never a model), checks the
answer and writes the proposal. A refused answer writes nothing and says why.

The inputs, built from the reviewed corrections only (kept, errors, after retyping; never the dropped or
unreviewed ones that `Patterns` counts):

- **A summary computed by aimux over every kept correction of the type**: how many, the projects and how many
  each, the skills seen and how many corrections have none known, the corrections since the last applied fix,
  and each past fix's target, date and corrections since.
- **Up to 30 examples, chosen across projects**, preferring corrections after the last applied fix, each with
  what was asked, what the agent said and what the owner said, its project and the skills of its turn. All
  correction text, past fix text and notes are cut to a fixed length and marked as data in the prompt.
- **The open draft**, when revising, and the notes no draft has carried yet.
- **The target order and the roots a fix may land under.**

`Transcripts` and `Roots` come from the harness (`harnessconfig.HostFor`, `harness.SessionStore`): the
transcript of each correction's session, to read the skills invoked up to the corrected turn (the whole session
for a migrated correction with no turn id, marked as such), and the folders the harness keeps its setup in
(Claude Code: `~/.claude` and the marketplace). A proposed path must resolve, symlinks included, inside one of
the roots. 868 of the 919 corrections (94%) still have their transcript, live or in the aimux archive (counted
on 2026-12-20); the rest go with no skills known, counted in the summary.

### The fix page (TUI)

From the patterns list, `f` opens the selected type's fix page. It holds, top to bottom:

```
FIX · dont_overstate_or_assume_facts · 43 corrections in the last 30 days · 13 projects
PAST FIXES   Dec 06 skill writing-foundations  30 since      (and 12 more, all skills)
NOTES        2 since this draft
  Dec 20  "a hook, not another skill: it happens in every project"
PROPOSAL     proposed Dec 20 · hook · ~/.claude/hooks/verify-claims.py
  <the change>
  why: <the reason>
p revise from notes   n note   y approve   x drop   c copy brief   A applied   Esc back
```

- `p` drafts the first proposal, or revises from the notes when one is open. It runs off the UI thread with
  the same stale-reading rules as the evals readings.
- `n` opens a one-line note input, as the trace view's `n` does; Enter saves, Esc cancels.
- `y` approves the open proposal; `x` drops it.
- `c` copies the brief of an approved fix to the clipboard: the changes as the scope of the work, the reason,
  three of its `cases` marked as evidence and not as instructions, and the steps: read each target file first,
  keep the owner's style, show the diff, and stop and report back when the file shows the target is wrong
  instead of making a different change. What the session reports comes back as a note and a revision.
- `A` asks for the evidence before it marks a fix applied: a commit, or a line saying what changed, and when it
  took effect (now by default; a commit's own time when one is given). The FIX column counts corrections after
  that time, and shows `0 since · 2h` in a neutral colour until the fix has had a week; green only after a
  week with none.

Two keys for notes and revising, `n` and `p`, because notes build up over time (one now, one after reading a
few corrections) and a revision costs a model call, so the owner chooses when to spend it.

### CLI and dashboard

- `aimux evals propose <type>` drafts or revises; `aimux evals note <type> "<text>"`; `aimux evals fixes
  [--type <type>] [--json]` lists open and recent fixes with their notes; `aimux evals fix approve|drop|applied
  <fix_id>`; `aimux evals fix brief <fix_id>` prints the brief.
- The dashboard's Evals tab shows each type's open proposal and notes, read-only, from `GET
  /api/evals/fixes?type=`. Writing from the dashboard waits, as reviewing does.

### Cost and safety

- One model call per `p`, never in the background, never in a test. The call is proven to reach the owner's
  model proxy before it is made, as detect's is.
- The prompt carries correction text, which is the owner's own transcript text, to the owner's own model
  proxy; nothing goes elsewhere.
- aimux writes nothing to the owner's setup. Its writes are the evaluations folder and the usage line the
  model client adds to `~/.aimux/data/usage.jsonl` for each call. Applying is the owner's session's work.
- No harness is named in the core. The brief is plain text any harness's session can take; the target types
  and the places a setup keeps them come from the harness (Claude Code's `~/.claude` and the marketplace
  today), so Codex can add its own later.

## Constraints

- Controller first: `ProposeFix`, `AddNote`, `SetFixStatus`, `FixBrief`, `FixPage` in `internal/controller`;
  TUI, CLI and web are thin adapters.
- No test reads or writes the owner's home, the keychain, or reaches a model or the proxy.
- The validation in `internal/evals/records.go` keeps refusing `verified` and `regressed` on pattern fixes.

## Second opinion

Codex (gpt-6.3-astra) reviewed this design on 2026-12-20 and kept approach A. Its four P1 findings are folded in
above: inputs from every kept correction rather than the newest 30, hook proposals that must be enforceable and
may decline, revision as one locked line, and evidence before "applied". Of its P2s, the design takes several
changes in one proposal, the note ids per draft, the stored `cases`, the brief that marks examples as data and
sends a wrong target back, the harness-supplied transcripts and roots, and the usage line. The dashboard stays
read-only and its endpoint goes into the smoke test.

## Left to the builder

- The prompt's wording and the JSON shape of the answer, inside the fields above.
- How many past fixes the page lists before "and N more".
- The brief's exact text, inside what it must say.

## Build order

1. Records: `why` on fixes, `notes.jsonl`, the one-open-proposal rule; `AddNote`, `SetFixStatus`, `FixPage`.
2. `ProposeFix` with the test proposer, the answer checks and the transcript skill reader; `aimux evals
   propose`, `note`, `fixes`, `fix`.
3. The TUI fix page with its keys; goldens.
4. The brief and `c`; `A` and the FIX column reading it; the dashboard's read-only view.

## Not verified

- That the model proxy's default model writes good proposals at this input size; checked by hand on the four
  types above before the TUI step.
- How often the applying session finds the proposed target wrong. If it is often, that is the evidence to move
  toward approach B (a session drafts too).
