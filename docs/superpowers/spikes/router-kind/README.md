# Router spike: what kind of work is a call?

Stage 6a (choose a task classifier from real examples). The router must tell the kind of work a call does before it
can send it to another model. This folder measures how well rules and decision models predict that kind on the
owner's own sessions. Nothing here is part of aimux's commands.

Kinds: `implement` (edits code or runs a build, test or commit), `write` (edits prose), `review` (reads a diff or
a pull request, or runs a reviewer), `look_up` (web, Slack, Jira, Google, Granola, session search), `understand`
(reads code or files on this machine). A turn's kind comes from the tools it used, first match in that order.

## Scripts

All run with `python3 -I` from this folder; tests run as `python3 -I test_<name>.py`. Datasets hold the owner's
prompts: they are written to `~/.aimux/router-kind/` with mode 0600 and never committed.

| Script | What it does | Flags | Output |
|---|---|---|---|
| `extract.py` | Labels typed requests in `~/.claude/projects/*/*.jsonl` by their turn's tools; a typed message always ends the turn before it, kept or not | `--since` (default 2026-11-01), `--per-kind` (default 150), `--out` (default `~/.aimux/router-kind/dataset.jsonl`) | counts as JSON on stdout; a sample per kind in `--out` |
| `rules.py` | Labels every subagent transcript (`*/subagents/agent-*.jsonl`, brief from its first message, type from its `.meta.json`) by what the subagent did, and scores two rule sets against it: the agent type alone, and the type then keyword cues in the brief | `--since` (default 2026-11-01), `--out` (default `~/.aimux/router-kind/subagents.jsonl`) | scores and a confusion table as JSON on stdout; every row with both predictions in `--out` |
| `records.py` | Builds a compact record per subagent task for labelling by judgment: the brief (cut), the description, and what it did (tools, files, commands, the start of its answer); picks the same number per tool-based kind | `--per-kind` (default 120), `--src`, `--out` (default `~/.aimux/router-kind/records.jsonl`) | records in `--out` |
| `labels.py` | Checks the labellers' files (`labels-*.jsonl`) against LABELLING.md's vocabulary, merges them with the records, and counts kinds, spec, review focus, dispatchers, and how the tool-based label and the rules agree with judgment | none | counts as JSON on stdout; `judged.jsonl` (0600) |
| `sessions.py` | Turns interactive sessions into turns (each typed message and every reply until the next: tools, files edited, models, tokens, seconds) and picks sessions with enough turns, spread across projects, for splitting into phases by judgment | `--since`, `--total` (100), `--min-turns` (15), `--per-project` (12), `--out` (default `~/.aimux/router-kind/sessions.jsonl`) | the project mix as JSON; sessions in `--out` (0600) |
| `phases.py` | `batch`: packs whole sessions into files of about `--budget` characters, one compact line per turn, for the phase judges (PHASES.md); `profile`: checks every judged split covers its session's turns once each, in order, and builds the work profile (turns, seconds and tokens per phase kind, the changes between kinds, phases per session, per project) | `batch --budget` (default 300000), `profile` | batch files, or the profile as JSON; `phases-checked.jsonl` (0600) |
| `zdrcheck/` | Asks OpenRouter's Decisions API one dummy question per model with zero data retention required, using the router's Keychain key `aimux-openrouter` (never printed) | model names as arguments | one line per model: accepted (time, served model) or refused (status and OpenRouter's reason) |

```bash
python3 -I extract.py --since 2026-11-01
python3 -I rules.py
go run -tags spike ./zdrcheck google/gemini-decision-1 cloudflare/clef-flash   # from this folder's module root
```

## Results so far (data since 2026-11-01)

**Typed requests are the wrong data.** 3,816 labelled; in a 30-row sample about half were continuations ("sounds
good, go") whose kind depends on the conversation, or whose tool use misstates the intent. This supports routing
only at boundaries: a new session or a subagent, never each message of the main conversation.

**Rules alone are not enough for subagents.** 1,878 subagent tasks (implement 624, look_up 404, understand 336,
review 259, write 255); 1,579 of them are `general-purpose`, whose type says nothing.

| Rules | Decides | Right when it decides | Right overall |
|---|---|---|---|
| Agent type only | 7% | 82% | 6% |
| Agent type, then keyword cues | 100% | 44% | 43% |

Keyword cues over-predict implement (briefs say fix, edit and commit when the subagent only reads). The labels come
from tool use, so part of the gap is label noise; the owner's check of a sample comes next.

**Decision models reachable.** Clef-flash through OpenRouter accepts zero retention (497 ms on a dummy call).
Gemini Decision 1 is refused under zero retention (its one provider is Google AI Studio) and is not in Vertex's
catalog. Gemini 3.5 Flash answers through the work Vertex project in 0.93 to 1.13 s with thinking off; it is for
work data only. Any of them answers in about a second, so a decision model can only decide beside a call, never in
front of it.

**Judged labels (LABELLING.md).** 600 subagent tasks, 120 per tool-based kind, labelled by Claude subagents
reading the brief and what the subagent did (`records.py`, then `labels.py` checks every label against the
vocabulary: 0 problems). Judged kinds: research 189, review 174, write 138, implement 86, understand 13 (the pick
was stratified by the tool-based kind, so these are not the population's shares). The tool-based label agrees
with judgment on 42.5%, the type-and-cues rules on 36%: neither can stand in for a classifier. 92% of briefs are
specified (they are written by agents, with files, steps and an output), so that attribute separates little.
Review focus: goal alignment 76, correctness 36, fact-check 32, security 5. 67% of tasks were sent by a named skill
or recurring pattern (subagent-driven-development 119, book refresh 100, AI news 27, book research 27, behavior
validator 21, pr-review 19, deep research 18): a skill that tags its own briefs would route most subagent calls
with no classifier at all.

**Where the money is.** In the 7 days to 2026-12-17 the main conversation was 11,907 of 14,970 model calls and
88% of the cost at list prices (subagents 11%, background calls almost none). Routing subagents well matters,
but the owner's own conversations are the target: by phase, not by message. Decided with the owner: at a phase
change aimux suggests a switch first (a status line note and a ledger line with the answer); a particular change
switches by itself only once the owner has accepted it often enough.

**The work profile (next).** 127 of 4,958 sessions since 2026-11-01 have at least 15 typed turns; 100 of them
(research 50, aimux 11, morning-briefing 7, OpenShell 5, then 18 more projects; 6,486 turns) go to judges that split each into phases:
design, implement, review, research, write, understand, operate.

## Next

1. The owner checks 30 subagent labels.
2. Model run: Clef-flash, Haiku and Gemini 3.5 Flash on work tasks; Gemini Decision 1 as well on a personal-projects
   subset; each given the full brief and the short description, for accuracy, p50 and p95, and cost.
