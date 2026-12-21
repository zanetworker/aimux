# Evals phase 2: detection (plan and work log)

<!-- no-images: a plan and a log; the stages are a list -->

Approved direction (owner, 2026-12-19): `docs/superpowers/specs/2026-12-19-evals-reconcile.md`. aimux is the main
detector from the first day; continuous learning's hook keeps running silently beside it. The owner sees the
corrections in all three frontends from this phase on. The owner asked for this to be worked through overnight;
this file is the record if the working session goes stale.

## What gets built, in order

1. **aimux's own model calls are metered** (PR 1). A call aimux makes for itself (naming now, detection next) goes
   through the installed model proxy and says so in a header, `X-Aimux-Caller: <feature>`. The proxy records it on
   the ledger line (`aimux.caller`) with the role `aimux`, so `aimux cost --by role` shows what the eval engine costs.
2. **The digest** (PR 2). A finished Claude Code transcript becomes a list of turns: the owner's message, the agent's
   replies and tool calls, clipped, with secrets redacted by the existing rules where they exist. A turn's id is its
   number by the turn identity rule (`docs/superpowers/specs/2026-11-25-turn-identity.md`): the count of user prompts
   in the main conversation up to it.
3. **The detector** (PR 2). A versioned prompt (`detect/1`) asks a model, through the proxy as `detect`, where the
   owner corrected the agent; the answer becomes `evals.Correction` records (phase 1) with `case_key` from session,
   turn and ordinal, appended to `~/.aimux/evaluations/corrections.jsonl`, once per case key. A state file says which
   sessions were read, so a session is read again only when it changed.
4. **The corrections, everywhere** (PR 3). `controller.Corrections` reads the file; `aimux evals corrections` and
   `aimux evals detect` on the CLI, an Evals view in the TUI, an Evals section on the dashboard, an API endpoint with
   a smoke test, docs.
5. **What continuous learning found and aimux did not** (later in this phase): a line in the same places.

Not in this phase: installing a schedule (the owner decides; `aimux evals detect` is the command a job would run),
the review queue (phase 3), Codex transcripts in the digest (after Claude Code's works).

## Work log

- 2026-12-19: plan written; PR 1 started.
- PR 1: the proxy reads `X-Aimux-Caller` into the call's facts, role `aimux`, `aimux.caller` on the line; `internal/llm`'s `claude -p` path goes to a set `BaseURL` (the proxy) and adds the header from the client's label. The API-key path is left direct: whether the Anthropic engine accepts a request carrying neither the proxy key nor a Claude Code login was not checked, so the detector uses `claude -p` through the proxy, as continuous learning's detector already does.
- Local full suite, PR 1: two failures outside this change, `TestClaudeDiscover_SnapshotFactsInsteadOfPs` (fails on plain main as well: a real pid 4000 on the machine reaches the test) and `TestWorkWrapperInSandboxImage` (Podman could not mount container storage). Left for CI, which runs elsewhere.
- PR 1's review (two P1s fixed): the caller labels the ledger line only and never changes the role routing reads; pointed at the proxy, `claude -p` drops other routes' credentials and provider switches; a sandbox cannot name itself aimux. PR 1 is merged into PR 2's branch so the base URL lands with its first user. Left for its own fix (pre-existing, recorded on the owner's board): the API-key path may send the proxy's key to Anthropic directly.
- PR 2: digest, detector (`detect/1`), store, failure types from continuous learning, `controller.DetectCorrections` and `Corrections`, `aimux evals detect|corrections`, a guide page. Run on 3 real finished sessions: 25 s, 5 corrections, 4 of them real by the owner's words (one was a follow-up question taken for a preference), no refused findings. A correction's time is now when it was said (the first run stamped the detection time).
- Next: the corrections on the System screens of the TUI and the dashboard (a seventh page), then the "found by continuous learning, missed by aimux" line.

## Review round 1 (pre-push), fixed

- P1: detection proves the proxy (signed nonce, Anthropic engine on, ledger on) before any transcript is sent (`proveDetectProxy`, `detectProxyCheck`).
- P1: through the proxy, the environment's `ANTHROPIC_CUSTOM_HEADERS` are not passed on; only `X-Aimux-Caller`.
- P1: redaction covers fine-grained GitHub tokens and the 64-hex proxy key (`digest/2`); commit hashes are kept.
- P2 fixed: `--since all`, queued owner messages, `--limit` below 1 refused, transcript read errors, a missing `corrections` list, stable ordinals, one run at a time (`Store.Lock`), torn last line, failure types outside the list, exit 1 when every reading fails.
- Left open (P2): a single oversized turn can exceed the digest budget; `seen.json` is read once per session rather than once per run.
- Pre-existing P1 (not this change): the proxy key on direct Anthropic calls; board draft 348549417.

## Review round 2 (pre-push, the last), fixed without a third round

- P1: the key in any `/k/<key>` proxy address is redacted whatever its shape (`digest/3`).
- P1: the proxy is proved again before each session's call (`DetectOptions.BeforeCall`). Residual: within one session's call, `claude -p` still connects to the address on its own; binding that connection to the proof would need the proxy to hand out a per-run token.
- P3: the excerpt assertion checks the sorted error finding.
- Left open (P2): proving the installed proxy supports `X-Aimux-Caller` (an older proxy meters these calls as ordinary ones); keys can shift when a later run finds a different set of findings for a session; queued corrections stored as attachments; automated sessions counted as read; the report is dropped on total failure; dropped failure types listed with rejections; one oversized turn can pass the digest budget; `seen.json` read once per session.

## Mutation gate

- Boundary tests added for `--since`, `--idle`, `--limit` and the corrections window, and for the list writer's edges; checked by flipping each by hand: 8 of 9 caught. The ninth (`len(todo) >= Limit`) is equivalent: at exactly the limit both forms keep the same sessions and leave none.
- Second gate pass, `internal/evals`: tests for clip, the digest budget, excerpts, a tool error before any turn, version 0; 11 of 12 caught by hand. Equivalent survivors: `from >= 1` in the budget loop (it runs only when the digest is over budget), `end <= start` in parseFindings (one index cannot hold both braces), `st.Size() >= 0` in the torn-line check (ReadAt at -1 fails either way).
- Found a real bug through it: a turn could be recorded as correcting its own reply; a correction must name an earlier turn.

## Incident: a test ran a real detection

`TestEvalsDetect_RefusesBadFlags` ran the `detect` command. When a mutation of the `--limit` check (the pre-push gate's, and a by-hand check) let `--limit 0` through, the command used the real home, proved the real proxy with the real key and ran detection with no limit over the last 7 days: 709 sessions read, 175 corrections from 50 sessions, about 100 Sonnet calls on the Claude plan (list price about $10). Fixed: the flags are checked by `detectFlags`, which the test calls directly; no test runs the command.
## PR B: corrections on the System screens

- Page 7 (Evals) on the TUI System view and the dashboard's System tab, over `controller.Corrections`; `GET /api/evals/corrections?since=` (handler and smoke tests).
- Verified in a browser against this branch's binary with a temporary home and two seeded corrections: the overview line, key 7, the table.
- Caught while checking: the Go `Said` field is serialized as `correction`, so the dashboard reads `correction.text`.

## PR B review round 1, fixed

- P1: correction text, project and failure type are made plain before the TUI draws them (escape sequences cannot reach the terminal).
- P2: the overview warns when correction lines cannot be read (none read is not "none recorded"); both readers refuse an unknown home instead of reading the working folder's `.aimux`; dashboard rows keyed by case key, ages from the fetch time.
- Left open (P2/P3): the corrections read does not observe the System reader's deadline; on terminals under about 90 columns the WHAT YOU SAID column is cut; the smoke test does not configure a corrections reader.

## PR B review round 2 (the last), fixed without a third round

- P1 (pre-existing, cheap): the CLI table strips control characters; `--json` is unchanged.
- P2: no test calls the full `SystemReader`, which reads the real proxy key and config; the corrections read is tested alone (`readCorrections`).
- Mutation gate: the page's unreadable note and `clipRunes` at exactly its length, caught by hand.
- Left open: P1 on access. The dashboard trusts any local account on loopback for every endpoint, and `/api/history` already serves full transcripts; owner-only access is a dashboard-wide change, not this endpoint's. P2: the corrections read does not observe the System reader's deadline; narrow terminals cut the WHAT YOU SAID column. P3: the smoke test does not configure a corrections reader.
- From CodeRabbit on #416, fixed: the corrections are read to the side with the caller's deadline (a stalled store costs the corrections, not the System screen); "no readable corrections" when lines could not be read (TUI and dashboard); the shared window parser refuses non-positive day counts (`-200000d` wrapped into a positive window). Still open: narrow terminals.
- Gate on the parser: the 36500-day ceiling pinned; `n >= 0` is equivalent (a 0-day window is refused by `back <= 0`).

## Evals view plan, Task 1 review round 1, fixed

- P1: the review queue shows each correction as reviewed so far (a retype of a still-new correction moves it).
- P2: failure-type overrides validated; preferences grouped together in the queue; unreadable lines said before review starts; with no types, `t` says so; read errors returned; `--json` refused; the guide says only what this release does.
- Mutation survivors pinned: the header count, the preference label, type numbering and its bound, a kind kept after a keep.
- Left open: P3, the partial append count on a write failure.

## Evals view plan, Tasks 1-2 review round 2 (the last), fixed

- P1: a proposed type is added before the keep is recorded, so a failed addition records nothing and can be retried.
- P2: retyping a kept correction to `new:<name>` adds the type; a preference's proposed type is not added; types added during a review are offered at the next `t`; with no types, `t` keeps the same correction; `aimux evals types --json`; pattern fixes validate their type id; records longer than the reader takes are refused on write.
- Mutation survivors pinned and checked by hand (5 of 5 caught).
- Left open: P3, pointing unreadable-record warnings at a command that names the lines.

## Evals view plan, Tasks 4 to 6

- Task 4, patterns: `controller.Patterns`, `PatternCorrections`, the shared wording (`WeekStrip`, `FixLine`, `Ago`, `SaidText`); `aimux evals patterns`.
- Task 5, the TUI view: `E` or `:evals`, patterns first, a pattern's corrections with the selected one whole, the queue (`r`), `y`/`x`/`t`, space marks, `w` window; golden screens at 120, 90 and 70 columns on a fixed clock. Checked by hand in tmux on the dry-run copy (342 corrections in 30 days).
- Task 6, the dashboard tab (read only) and the reminder on the System overview's Evals line; checked in a headless browser on the dry-run copy. Found and fixed while looking: a zero time shown as "739969d", paste wrappers cut off before their closing tag.
- Task 3, the move from CL, is waiting for the owner's approval of the dry run.
- CodeRabbit on #425, fixed: two findings of one message both kept (the words check is against the store, not within a reading); a slow reading for another pattern or window is dropped; the two date tests follow the local day; dashboard rows reachable by keyboard. Its minors are left open.

## Sorting the untyped (after phase 3)

- `aimux evals sort`: 586 corrections had no type after the move from CL. `controller.SortUntyped` sends the untyped, undecided errors to the model in batches with aimux's types; each proposal is a retype by `sort`, so the correction stays new for the owner to confirm (`y`) or correct (`t`); the TUI marks it "(proposed)". Guards flipped by hand: 5 caught, 1 equivalent (removed).
- Review round 1 on sort, fixed: a decision made while a call runs wins (reviews re-read before recording); unreadable review lines stop the run; an unplaceable correction is set aside per prompt version so older ones get their turn; corrections sent are counted even when the reply is unusable; a null answer counts as answered; the queue marks proposals. Survivors pinned; one equivalent (exactly the limit).
- Review round 2 on sort (the last), fixed: the proposal is checked and written under the reviews file's lock (`Store.AppendReviewIf`), so a decision can never land in between; a correction whose only review was a kind change is sorted (compared with the state the run read, not "any review"); a skip file holding null or broken JSON no longer crashes or loses progress. Left open (P2/P3): a missing type field is read as null; one review snapshot for the queue and its marks; batches that never reached the model counted as read; the error does not name the unreadable review lines.
- Mutation gate on sort: the torn-line repair in `AppendReviewIf` and the stop on a failed proxy check pinned. Left: `MarkSortSkipped`'s error returns (marshalling a map, making the folder, writing the temp file: not reachable on a healthy disk) and two equivalents (exactly the limit; `end < start`). Pushed past the gate for these.
- First real sort run: 586 read, 536 typed; 41 answers came back as the word "null" and were taken for unknown types. Fixed: a spelled-out null or none means not placeable (set aside).
- Evals view clarity: CORRECTIONS and REVIEWED (kept of total) replace ALL and NEW; a sentence under the table says what the selected row means (`controller.PatternSentence`); colour for state (REVIEWED amber while some wait, FIX red while corrections keep coming after the last fix, green when none have); the CLI table and the dashboard say the same. Two review rounds; open P2s: the recurrence sentence still reads as the same mistake, the untyped sentence should name only undecided ones, a short-screen boundary test, the header's end is cut at 70 columns.
- Reading a correction in context (#461): Enter opens a correction full screen with its turn read from the transcript (asked, the whole answer as Markdown with its tools, what was said, the agent's reply); `aimux evals review` prints the same.
- Phase 4, fix proposals (#459, #463, #464, #465): fix records with reason, cases, coordinated changes, hook spec and applied evidence; notes per type; `aimux evals propose` and `p` on the TUI fix page (`f`); approve, drop, applied with a commit or a line; the brief (`c`, `aimux evals fix brief`); the FIX column neutral for a fix's first week; the dashboard's read-only fixes. Not yet done: the hand check of proposals on the four recurring types, which needs kept corrections.
