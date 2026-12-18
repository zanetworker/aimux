# Routing per task: which model takes each call (6b)

<!-- no-images: the decision moments are a short list and the table is shown as YAML; a figure would repeat them -->

Status: parked by the owner on 2026-12-18, not approved. Kept as the starting point if routing resumes.
Reviewed by Codex (gpt-6.2-astra) and by the Tasks session; their points are folded in and marked.

Why parked: the owner's own conversations are 88% of the spend and are not routed; Anthropic's guidance (Building
agents: when to fold subagents into your main agent loop, 2026-10-22) is to fold routers and classifiers into one
loop; what is left to route (Tasks steps, subagents that skills already fan out) is too small to justify a router
now. Resume when Tasks shows that a reviewer's model (not its prompt) changes outcomes, when a new model clearly wins
a kind on the labelled set, or when the owner's advisor trial or warm engines (8e) make a model change inside a
conversation worth it. Inside a conversation, the alternative to routing is Claude Code's advisor (a cheaper model
consults a stronger one in the same request), which aimux should meter correctly before anyone compares it.
Superseded by that finding: handing build stretches to a subagent only to change model (it creates the lossy
handoffs the guidance warns against).

## Intent

Each piece of work should run on the model that does that kind of work best, and the choice should follow the
evidence as new models arrive (an Astra 6.4, a Gemini Neon), without the owner noticing the routing itself. The 6a
spike (`docs/superpowers/spikes/router-kind/README.md`) settled where that choice can be made in this setup:

- The main conversation changes kind of work every 3 to 5 turns (11 phases per session over 100 sessions). Moving it
  to another model makes that model read the conversation without the cache, which a short phase rarely pays back.
  So the main conversation is not routed turn by turn.
- Work that starts fresh, with a brief, can go to any model at no switching cost: a subagent, or a task's session.
  67% of subagent tasks come from a named skill or recurring pattern, which knows what kind of work it sends.
- Implement is a quarter of the turns and most of the context: the work where the right model saves most.

## Goals

1. Work that starts fresh runs on the model the owner's kind table names for its kind.
2. The kind table, not code, is what changes when a new model wins a kind. No model names in Tasks or skills.
3. Nothing the owner feels: no model call in front of a request; the choice is a lookup.
4. The owner sees what was chosen and why.

Non-goals: switching the main conversation's model without the owner; a decision model in a request's path;
routing by price alone (cost and budget are constraints, not the aim).

## Kinds

One vocabulary for everything that routes: `implement`, `review`, `research`, `write`, `understand` (the labels of
`LABELLING.md`). `review` may carry a focus (a pr-review lens, `fact_check`, `writing`, `arbitration`). A kind is
the kind of work a step does, not the kind of thing being worked on: a Tasks task's kind (bug, ux, chore, security,
research, spike) decides its checks and who may merge, and its steps map onto these kinds (Tasks session):

| Tasks step | Routing kind |
|---|---|
| fix, the acceptance test, a spike's step | implement |
| review | review (focus: the task's kind, or a pr-review lens) |
| arbitrate | review (focus `arbitration`, a third vendor) |
| check (an agent that has not seen the code) | understand |
| a research task's step | research |

## The kind table

In the `parts:` settings, beside `roles`, naming `models` entries as roles do, so a new model is one changed line:

```yaml
inference-proxy:
  models:
    builder: claude-opus-5-5
    second-vendor: codex:gpt-6.3-astra
  kinds:
    implement: builder
    review: second-vendor
  rules:
    review-other-vendor: true   # a review never runs on the same vendor as the work it reviews
```

A kind left out uses the session's model. Today's choices in the Tasks spec (Opus fixes, Astra reviews) are the
table's first entries. Routing by kind is opt-in, separate from `roles`; `roles.subagent` stays a concrete model,
the fallback (Codex).

**Eligibility, checked before the work is sent (Codex).** An entry is passed over, and the next applies (the
session's model), when: the engine is off or does not answer; its budget is reached and the owner chose refusal; it
cannot run where the session runs (a sandbox allows only Sonnet and Opus today, `internal/profilerun/sandbox.go`);
it lacks a tool the work needs (Codex drops schema-less tools such as web search, and refuses colliding tool
names, `internal/modelproxy/request.go`); or the work's data may not go there (a later rule). The record says which
rule passed it over.

## When a model is chosen

1. **A task's session starts (first, with Tasks).** The runner knows the step, so it asks the table for the model
   and starts the session on it. No classifier, no `auto`, no cache lost. Tasks may start with two entries
   (implement, review) under the same interface and switch to the table when it lands.
2. **A skill hands off to a subagent (second).** The skill writes a tag as the first line of the brief:
   `[aimux kind=review focus=fact_check]`. The model is set when the subagent starts, if Claude Code's subagent-start
   hook can set it (Codex; unverified, checked first); otherwise the subagent is named `auto` and the proxy resolves
   it on the agent's first call. Either way the choice is pinned per (session, agent) and never changes halfway
   (Codex), Codex threads are kept apart per agent (`internal/modelproxy/sessions.go` keys omit the agent id today),
   and a pinned engine that stops answering gives the subagent an error that says so, never another model mid-task.
   The proxy keeps only the parsed kind, never the brief. First skill: subagent-driven-development (implementer
   and reviewer), the largest source.
3. **After a compaction (later, suggested).** Right after Claude Code compacts the main conversation the next model
   reads a summary, not the whole conversation, so a switch is cheap there (Codex). aimux suggests the kind table's
   model for the work at hand in the status line; it never switches by itself.

## What the owner sees

- The ledger's agent line gains the kind, where it came from (step, tag or role) and the model chosen, or the rule
  that passed an entry over. `aimux timeline` shows them; `aimux cost --by kind` sums them.
- `aimux engine list` and the System view show the kind table beside the roles.

## Built in this order

1. Check Claude Code's subagent-start hook: can it read the brief and set the model? Decides spawn time or `auto`
   for handoffs.
2. The kind table and its eligibility checks, read by one controller function both Tasks and the proxy call.
3. Tasks' runner asks it (with the Tasks session).
4. The tag in subagent-driven-development; record how often it reaches the proxy, then route those subagents, opt-in.
5. Compare outcomes of the same kind on different models before an entry changes (the eval engine's first job).
6. Later: more skills, focus beyond review, suggestions after compaction.

## Open

- Whether a decision model is ever worth adding for untagged briefs: compared on the ad-hoc briefs only, once the
  owner has said which projects are personal and whether Clef-flash may see work briefs.
- Whether `check` needs its own kind; it stays `understand` until the outcomes say otherwise.
