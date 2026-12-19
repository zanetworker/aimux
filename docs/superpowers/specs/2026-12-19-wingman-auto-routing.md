# Wingman Auto routing: answer first, ask only for tools

Status: approved by the owner on 2026-12-19, revised after a Codex review (gpt-6.3-astra); steps 1 to 3 built together.

## Problem

Wingman asks each question in one of four modes: Page, Web, Workspace, or Both (Web + Workspace). In Auto, aimux's mode router (`internal/autoroute`, model `clef-flash`) picks the mode. When it is not confident, Wingman stops and asks the owner to choose ("unsure? you choose"). The owner does not want to make that choice and rarely does.

The routing log (`~/.aimux/logs/decisions.jsonl`, Nov 15 to Dec 19) has 150 decisions, 36 of them test runs. Without the tests (114 decisions):

| Outcome | Count |
|---|---|
| Decided, kept | 73 |
| Decided, changed | 0 |
| Decided, no feedback | 4 |
| Undecided (low confidence 32, timeout 5) | 37 (32.5%) |
| Undecided, then a mode was run | 25: page 14, workspace 8, web 3 |

Router latency: 578 ms median, 942 ms at p90.

What the numbers do and do not say:

- A third of routed questions stall on a choice the owner does not want to make.
- "Kept 73, changed 0" is weak evidence. Feedback is written when the session starts, before the answer exists (`internal/remoteapi/profiles_api.go:363-370`, `wingman/extension/src/panel.ts:903-911`), so the automatic path logs `kept` without the owner doing anything. It shows no corrections through Change, not that the routes were right.
- When asked, the owner's pick sometimes matters: of 24 low-confidence decisions with feedback, 11 ran in a mode other than the router's top choice.
- The denominator is routed questions. Manual modes, overrides and Quick view skip the router, so the share of all questions that stalled is unknown.

## Goals

- A question whose safe answer is the page never waits for the owner.
- The owner's private tools (Workspace) and the web never run unless the router is confident or the owner chose them.
- A quality signal based on answers, not clicks.

## Non-goals

- Automatic escalation from one mode to another (cut; see Rejected).
- Sticky follow-up routing (deferred; see Deferred).
- Merging Workspace and Web into one agent. Private data and web access stay in separate stages; the research-with-work pipeline and its outbound query check exist for this.
- Changing the router model or its prompt.

## Proposal

![Today an unsure route stops for the owner to pick a mode; proposed, an unsure route answers from the page when it can and offers one-click alternatives, and still asks before running tools](assets/2026-12-19-wingman-auto-routing.png)

In order. Each step ships and is measured before the next.

### 1. Label answers first

Record per answer, keyed by the routing decision id: the router's choice, the suggested mode after `finish()` (today the log keeps only the choice, so how often the suggestion is accepted cannot be computed), the mode that ran, why it ran (decided, suggestion, owner pick, override), whether a picker was shown, whether the turn completed, an explicit retry of the same answer in another mode, and an optional thumbs up or down. No question, page or answer text goes into this log.

Measures: answers that needed no intervention, retries in another mode (the correction rate), time to first answer, and tool runs the owner did not ask for. A target of zero pickers alone would reward silent mistakes.

### 2. Unsure: answer from the page, ask only for tools

When the router is undecided and Page is readable and allowed, core marks the result to run Page now (`run: true`, keeping `decided: false` so uncertainty stays measurable), and Wingman answers from the page with one line under it: "Answered from this page · Ask your workspace · Search the web", showing only the modes the client may use.

When the suggestion is a tool mode (Web or Workspace), Wingman still asks, as today. `finish()` falls back to Web or Workspace when the page is unreadable or on a timeout (no probabilities: the first allowed mode), so running the suggestion there would start tools the owner did not choose (`internal/autoroute/autoroute.go:273-309`).

Unchanged: confident decisions run as today; steering, blocked overrides, cancellation and unavailable profiles keep their current handling. An explicit `@page` and Quick view never offer or start another mode.

### 3. A compact control instead of the mode bar

Replace the five buttons with a compact Auto dropdown beside the composer (for a sensitive question, the owner can still restrict where it goes before sending) and the one line under each answer, whose alternatives are directly clickable. The alternatives are the client's eligible destinations, including Both, and respect page attachment and readability (today's picker hardcodes three modes, omits Both, and assumes the suggested lane exists: `wingman/extension/src/panel.ts:470-495,521-553`). Typed prefixes (`@page`, `@web`, `@workspace`, `@both`) remain.

## Contract changes

`run` travels from core through the routing API (`api/remote-v1.openapi.yaml`, `POST /v1/route`), the Wingman relay (`internal/browserhost/relay.go`, `protocol.go`) and the extension (`native.ts`, `route.ts`). A client that does not know `run` keeps today's behavior: an undecided result shows the picker. `decided` stays a separate field.

## Deferred

**Sticky follow-ups.** Routing once per page conversation and keeping the mode for follow-ups makes two incompatible promises: checking each follow-up for a confident switch saves no router calls, and skipping the router can send a private follow-up to the web or keep an unrelated question in Workspace. `POST /v1/route` also carries no conversation id or previous mode, and `decided` includes the `page_attached` promotion rule, so a "confident switch" can be a promoted low-confidence pick. Revisit with the data from step 1. If built: bind to a conversation and browser instance, expire it, reset on navigation or a privacy change, recheck profile availability, and let explicit overrides win.

## Rejected

**Automatic escalation from Page to Workspace or Web.** A page can steer the model into emitting a valid escalation marker (indirect prompt injection). Checking that the marker came from the model's final message proves its origin, not the owner's intent, so a web page could start a run in the owner's workspace. The Page engine is also the writer stage of the Both pipeline (`internal/profile/builtin/research-with-work.yaml`, `internal/profilerun/run.go`), so a generic escalation handler there could give that stage a path back to the web. Instead, the Page answer may suggest a mode, which appears as a click in the line under the answer; the owner makes the call.

## Related fix found in review

When a page's next question runs in another mode, aimux adds up to five earlier questions from that page, from any mode (`internal/remoteapi/prior.go`, `pagePrior`). A Web turn can therefore receive questions asked in Workspace, even with page attachment off. Answers are not carried. Fixed alongside this proposal: a turn that can reach the web no longer gets earlier questions from other modes at all, since a Page turn's stored question can itself carry the Workspace questions it was given.

## Where each change lives

- aimux core: the answer labels, `run` and the Page-only rule in `internal/autoroute` and `internal/remoteapi`, the relay.
- Wingman extension: render the line and the dropdown, drop the bar and the picker for Page answers. Wingman decides nothing on its own.
