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

## Next

1. The owner checks 30 subagent labels.
2. Model run: Clef-flash, Haiku and Gemini 3.5 Flash on work tasks; Gemini Decision 1 as well on a personal-projects
   subset; each given the full brief and the short description, for accuracy, p50 and p95, and cost.
