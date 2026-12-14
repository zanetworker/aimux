# Managed sessions: an open design track

<!-- no-images: the concept map table is the figure; the design is open, so a picture of it would fix a shape not yet chosen -->

Status: open. Nothing here is committed to be built. This file keeps the ideas, what is settled, the open
questions and the experiments in one place, so the parallel work that touches sessions stays one design.

## What it is

Managed sessions borrow the shape of a hosted agent platform, Claude Managed Agents first: sessions an owner or an
orchestrator creates, sends work to, follows through an event stream, pauses and resumes, over agents (a
definition) and environments (where it runs). aimux would offer that shape over the sessions it already sees and
runs, and OpenClaw Enterprise (OCE) would be one place such a session can run, beside the host and OpenShell.

The first attempt was the branch `refactor/managed-sessions` (2026-08-19 to 2026-10-01; kept on the remote, not
merged). It built a CLI and UI restructure before the design had settled; that is the mistake this track avoids.
Its documents are on main:

- [Backend architecture](2026-09-10-backend-architecture.md): Sessions, Agents and Sandboxes interfaces, backends
  local, openclaw, openai and occ, the alignment with OpenAI's Agents API and Claude Managed Agents, state layers,
  pause and resume, leasing.
- [OCC spike](../spikes/2026-10-01-occ-spike.md), with its timing script [`measure.sh`](../spikes/measure.sh).
- [Handoff, 2026-10-01](../HANDOFF-2026-10-01.md).
- [SDK mode foundation](../plans/2026-09-06-sdk-mode-foundation.md) and [runtime](../plans/2026-09-06-sdk-mode-runtime.md)
  plans, beside the [SDK mode design](2026-09-05-sdk-mode-design.md).
- [UX restructure plan](../plans/2026-09-07-ux-restructure.md).

Research behind it, in the research wiki: `agentic-platforms/managed-agents/` (Anthropic, OpenAI and Bedrock
analyses, the control plane and data plane note) and the book `agentic-platforms/the-agent-session/` (the crash
window, preservation levels, the four layers of state, OpenShell and OCC).

## The concept map

One row per concept of a managed agents platform: what aimux has today, what OCE gives, and the idea carried
forward from the branch.

| Concept | aimux today | OCE | Carried forward |
|---|---|---|---|
| Session: create, send, follow, continue | remote API `/v1/sessions` with a resumable event cursor; `internal/acprun` continues idle sessions; `internal/catalog` lists them | no session API; sessions are implicit, keyed by the OpenAI `user` field, inside a per-agent gateway | when a session lives on another backend, that backend is the truth and aimux keeps a disposable projection that says when it last saw it |
| Agent: a definition | profiles (`aimux spawn --profile`, harness-neutral policy) | one gateway per agent revision | one authority per definition, published on purpose, never synced; names that say where they live (`local:reviewer`) |
| Environment: where it runs | host, OpenShell sandboxes (`internal/sandboxattach`), `internal/runtime` | a gateway pod with a `gateway-state` PVC (10Gi RWO) | Mirror or Remote workspace; a workspace manifest (what a session starts with), which OpenAI's API has and aimux lacks |
| Pause, resume, idle | `sessionstate` (working, needs you, idle, gone); idle time and doze in its own session | sessions survive a redeploy | pause and resume with the session bound to its sandbox; suspend on idle and resume on access; preservation levels L0 delete, L1 suspend, L2 checkpoint, L3 VM snapshot |
| State and crash recovery | the ledger is the one record; its index is rebuildable | private state on the per-agent PVC; no independent high availability | the four layers of state (workspace, session, harness, platform), and crash recovery as a quality each backend declares |
| Who may write | `acprun.Reservation` locks; the router refuses a session a terminal holds | not addressed | a writer lease held by a remote backend, separate from the entrance's credential leases |
| Credentials | the model proxy's sandbox entrance; a sandbox holds only a lease | a shared Envoy key or the gateway password, not issued per user | per-user identity in front of a gateway is a gap OCE leaves |
| Cost and latency | the ledger's meter, the timeline, budgets | measured on 2026-10-01 (below) | the baseline any OCE backend is compared with |
| Who drives it | the owner, in a terminal or on the phone | an operator, through OCE's console | an orchestrator: the work-items board (below) |

## What is settled

- The ledger is the one record; anything else is an index or a projection of it ([ledger identity](../../ledger-identity.md)).
- A sandbox reaches a model only through the model proxy's entrance and holds only a lease, never a key
  ([sandbox entrance](2026-12-01-sandbox-entrance.md)). This replaced SDK mode's brain-and-hands split, whose goal
  was the same.
- Profiles are the agent definition, harness-neutral; a harness is a registration, not a fork of the core.
- Sessions are continued through ACP adapters (`internal/acprun`), not through a harness of aimux's own.
- aimux creates and deletes the sandboxes it starts (`internal/sandboxattach`).
- No separate launcher: the everyday way in stays the harness's own command.

Lessons from the branch, kept so they are not relearned: translating a harness's tools into shell commands is
lossy (an edit became a global `sed`, macOS only), and a stored lifecycle state machine disagrees with what the
processes are doing, which is why `sessionstate` derives the state from facts.

## Open questions

Each is phrased so one experiment can answer it.

1. Can an OCE gateway hold an aimux session that survives a redeploy, with an identity per user in front of the
   shared gateway credential?
2. What does aimux need from a backend to list and follow its sessions when the backend has no session API: one
   connection per agent, fanned out, or something OCE adds?
3. Which preservation level can each backend give today (host, OpenShell, OCE), and what does pause cost on each?
4. Is the workspace manifest the same thing as a profile's folder rules, or a new part of the session?
5. What does an orchestrator need from a managed session that the owner does not: a way to create many, a
   budget per run, a hand-back rule, a merge rule?
6. Where does the board live: the TUI and dashboard over the same controller functions, or the phone too?

## Inputs from parallel work

Each owns its own design and links it here; this file only keeps the shape one.

| Work | What it feeds |
|---|---|
| Idle time and doze | pause, suspend and resume; when a session counts as idle; preservation levels |
| Evals (`aimux-eval`) | how a managed session's outcome is judged; stage 6's labelled set |
| The work-items board (`vercel-board-aimux`) | the first orchestrator: agents pick up issues, fix agents (Claude Code on Opus, or `codex:gpt-6.2-sol`) and review agents run a set number of rounds, agents may merge up to a priority, protected paths always come to the owner; the board lives in aimux. Its simulator is the research wiki's `playgrounds/tmp/aimux-work-items-workflow.html` |
| Stage 6 routing | which model each managed session runs on |
| Stage 8, backends beyond local | the backend interface this map would become |

## Experiments

An experiment answers one open question, is recorded here, and its code is kept only when the design asks for it.

| Date | Question | What it measured | What it decided |
|---|---|---|---|
| 2026-10-01 | Can OCC be a backend for aimux sessions? ([spike](../spikes/2026-10-01-occ-spike.md)) | On OpenShift 4.20.27: deploy 57.1 s cold, 40.0 s warm; a new session's first token 2.9 to 4.7 s; a warm turn 2.5 s; the first request on a fresh gateway 8.7 s, 6.6 s after a redeploy; about 4.2k tokens per trivial turn; image builds 7 and 19.3 min, helm 37 s | Yes, with two connections: OCC's REST API for agents and a per-agent gateway for sessions, which aimux must be given (OCC exposes none); port-forward breaks on every redeploy; OpenShift needs four adaptations OCC does not document |
