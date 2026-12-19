# Evals: reconciled (phase 0)

<!-- no-images: the eval design's 11-stage figure is the picture; this file reconciles text -->

Status: approved by the owner on 2026-12-19. Phase 0 of the eval design's build plan: one eval section that the main
design and the eval design agree on, with the open decisions settled.

The two documents:

- The eval design: `research/wiki/agentic-evals/my-eval-loop/aimux-eval-engine-design.md` (written 2026-11-24 by the
  aimux-eval session, paused the same day "until the main aimux programme ... is done", line 10). It has the goals,
  the 11 stages, the contracts, the fix lifecycle, the build plan (phases 0 to 6) and its own decisions.
- The main design: `docs/superpowers/specs/2026-11-23-aimux-governance-metering-and-evals-design.md`, whose eval
  parts are the catalog's signals (lines 647 to 658), what it promises evals (733 to 752) and open question 3 (905).

From here the eval design is the authority for how evals work; the main design keeps only pointers to it. Where they
disagreed, this file says which way it went.

## Decided by the owner (2026-12-19)

1. **Evals resume now.** Their precondition, a turn id on every ledger line, has held since stage 1 (2026-12-01).
2. **Track A first; track B is its own track.** A: the owner's corrections improve his own setup (a fix lands in his
   rules, skills, hooks, tools or knowledge, and a case checks it keeps holding). B: model validation inside
   harnesses (Harbor with OpenClaw on OpenShift against RHOAI models, GAIA2 as a baseline), which the aimux-eval
   session already runs. This programme builds A, phases 0 to 5. Phase 6 (compare models) and B meet later, through
   portable cases exported by `session-to-evals`. This answers the aimux-eval session's question of 2026-11-28
   (keep A, B and the LoRA harness adapters, C, apart): yes, and C is outside this programme.
3. **No hand labels.** The owner never rates turns. Failures come from corrections, which a detector finds in
   finished transcripts and the owner approves or rejects in review. Successes come from keep-or-change: the result
   was kept (merged, not redone, no correction followed, no model switch straight after). The owner's review of the
   detector's findings is the only judgment asked of him.

## Where the two documents disagreed

| Topic | Main design | Eval design | Reconciled |
|---|---|---|---|
| Hand labels | the catalog learns from "labels (good, bad, wasteful, and the correction kind)" (line 653) | "I don't label turns" (line 238) | No hand labels (decision 3). The catalog learns from corrections and keep-or-change; this file supersedes the main design's line 653 (the main design is not edited) |
| `case_key` | "a Go port must match it byte for byte" with `cl_regression.py` (line 748) | the key comes from ids (session, turn, ordinal), computed once at Detect; the old text key is kept as `legacy_key` (lines 82 to 96) | The eval design's rule. Matching the old key byte for byte is kept only for `legacy_key`, so CL's exclusions and regression history carry over |
| When the correction format is set | after step 1 (line 750) | already proposed: `corrections.jsonl` and four more contracts (lines 98 to 149) | Step 1 is done, so the proposals stand, to be fixed in phase 1 with tests |
| Replacing continuous learning | open question 3 (line 905) | decided: aimux replaces CL, CL's Python becomes backends, only the reader, the contracts, `case_key` and the digest move to Go (line 236) | The eval design's decision; question 3 is closed |
| What gets compared | the owner's models (Fable, Opus, GPT) in his harness (lines 597 to 603, 654) | phase 6: RHOAI models with OpenClaw on OpenShift | Two tracks (decision 2): the catalog's comparison is A's phase 6 on the owner's own cases; RHOAI and OpenClaw is B |
| Where evals start | the roadmap said "starting from stage 6a's labelled sets" | from the owner's corrections | Corrections. 6a's labels say what kind of work a task was, not whether it went wrong; they may later tag cases by kind. The roadmap line is fixed |

## The eval design's open decisions, answered (owner, 2026-12-19)

1. **Detect: aimux is the main detector from the first day.** The owner reviews aimux's findings from the start. The
   continuous-learning `SessionEnd` hook (`learnings.py enqueue` in `~/.claude/settings.json`) keeps running
   silently as a backstop, and a weekly line names the corrections it found that aimux missed. When that line shows
   no misses for a couple of weeks, the hook is removed. This replaces the eval design's shadow phase (phase 2), in
   which CL stayed authoritative first. It needs archive retention (prerequisite 4), so a transcript can be read
   again when the detector improves.
2. **Failure types travel with every exported case**, as tags in whatever framework track B uses, so track B's
   results come back per failure type. The list starts as CL's 21 types.
3. **`session-to-evals` is the export layer.** aimux finds corrections, takes the owner's review, applies fixes and
   replays cases; `session-to-evals` turns approved cases into the formats of the eval frameworks track B uses, and
   keeps its extract and labels for people without aimux.
4. **The main programme gets the design now**, through this file.
5. **The weekly run stays local**; comparisons on other models and clusters run on demand (track B).

**Track B's frameworks are not chosen.** The eval design names Harbor, EvalHub and MLflow; Inspect AI and others are
candidates too. Track B starts with a survey of the current tools and picks on evidence; nothing in track A depends on
the choice, since the cases are kept in aimux's own contracts and exported per framework.

## What the eval design needs from the main programme, as of 2026-12-19

| # | Prerequisite (eval design, "Prerequisites") | State | Evidence |
|---|---|---|---|
| 1 | Run, session, turn and call ids | done | the ledger line's `Turn` and `Call` (`internal/ledger/line.go`); stage 1 |
| 2 | One shared session reader: live, archived and Codex transcripts, subagents folded in, tool calls with arguments, an automated-session flag, one redaction list, each turn's user and assistant text | partial | `internal/history` and `internal/catalog` read Claude Code's transcripts and flag automated sessions; Codex transcripts and redaction are not in them |
| 3 | The export rule: secrets redacted, and the owner's approval per project before transcript text goes somewhere new | missing | no transcript redaction exists (the only redaction is the MCP proxy's own secrets) |
| 4 | Archive retention: a transcript stays readable until its cases are compiled | partial | `~/.aimux/archive` exists and the search index reads it; nothing keeps a transcript for a case |
| 5 | aimux's own model calls (Detect, Cluster) in the ledger with their cost | missing | `internal/llm` records calls in `~/.aimux/data/usage.jsonl`, not the ledger |
| 6 | A scheduled run | missing | no scheduler in aimux (roadmap 8a); CL's Sunday job is a launchd job outside aimux |

Phase 1 (contracts) needs only 1. Detection (phase 2) needs 2 (Claude Code's part is enough to start; Codex follows),
4 and 5. With aimux the main detector from the first day (decision 1), archive retention (4) comes right after phase 1. The
weekly run (phase 5) needs 6, or keeps calling an aimux command from the existing launchd job. Exports (phase 4) need 3.

## The owner's experience

As the eval design's "The loop as I use it" table says: nothing while working; after each session the detector runs;
when he chooses, he reviews a pre-sorted queue (`/review-fixes`: approve, drop or reword each proposed fix) in
minutes; an approved fix is applied as a diff he checks; on Sunday the cases replay locally and a report arrives only
when something needs him. Added here: a review queue that has waited a week shows as a needs-you item on the System
screens (TUI `M`, dashboard System tab), so it is seen without a separate habit. The fix lifecycle (proposed,
approved, applied, verified when its case passes, regressed when it fails) is the eval design's.

## Next: phase 1, contracts

Go types and validators for the eval design's five contracts (`corrections.jsonl` and the others it lists), with
`case_key` from session id, turn id and ordinal, and contract tests: a written correction, a correction that refers
to a step, a clipped text that keeps its key, a legacy case with no turn id keeping its `legacy_key`. Nothing runs
yet; CL keeps running as it is.

## Not verified

- That the eval design's five contracts are complete for track A: read, not yet built against.
- How a correction's turn id is found for a session that did not pass the model proxy (its turns are numbered by the
  proxy); phase 1 has to say what such a correction carries.
