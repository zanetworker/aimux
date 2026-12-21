# Wingman @session context

Status: approved by the owner (2026-12-20), reviewed by Codex (gpt-6.3-astra, xhigh).

## Problem

The richest private context the owner has is in local agent sessions (Claude Code, Codex, sandbox sessions), indexed by aimux in `~/.aimux/search.db`. Wingman cannot use any of it: it is a confined client that sees only its own sessions, and no tool set exposes session search. The owner wants to ask a question in Wingman and pull in what an earlier session found or decided.

## Decision

Explicit `@session` mentions first, answered tool-free. Autonomous session search is deferred until use shows it is worth the extra exposure.

- The owner types `@`, picks a session from a short list, and asks. The chosen session's context is assembled on the Mac and given to a Page-style (tool-free) answer.
- Only sessions the owner has shared are listable. Default: approve a project once (`aimux sessions share --project aimux`), after which its local Claude Code sessions appear. Single sessions can also be shared; hidden, automated and subagent sessions never appear; archived and remote sessions are excluded at first.
- Routing for a question with an attachment is deterministic. Auto is bypassed and no session title or content reaches the router or OpenRouter.

![Flow of an @session question: share grants feed a catalog of shared sessions; the owner picks one; routing is deterministic; aimux assembles a capped, scanned context on the Mac; a tool-free answer; nothing archived or reused for Web](assets/2026-12-20-wingman-session-context.png)

## Rules

1. **Confinement holds.** `/v1/sessions` and `ownSessionRoutes` are unchanged. A separate, owner-granted attachment capability is checked in the handler against the socket-established client identity, never the extension-supplied instance id.
2. **The catalog returns no secrets of its own.** Entries carry a short-lived opaque reference (5 minutes), a safe display label, a project alias and a time. Never paths, prompt-derived title fallbacks, snippets or real session ids. Enumeration is rate-limited. Attachment is reauthorized when used.
3. **Context is assembled in aimux core** (`internal/sessioncontext`, shared by remoteapi and any later MCP adapter), never in Wingman or the native relay. Budget: one session, up to 3 exchanges from its last 6 turns; no recap, since generated summaries can carry code or cut secrets; exchanges containing code are left out whole. 2,500 tokens and 12 KiB in total. Tool inputs and outputs, shell commands, diffs, file contents, reasoning, images and system messages are excluded by construction.
4. **Secret scanning is a backstop.** Scan before truncation and after assembly; block on a high-confidence credential or a scanner failure with a reason that does not repeat the value.
5. **Untrusted framing.** The context sits in its own delimited untrusted block, carried as a typed attachment separate from question text (so `Broker.StartWith` does not log it and `QuestionOf` still recovers the question), with the question last.
6. **Nothing leaves by a side door.** Attachment requests use keyword-only search with refresh off (no embedding calls). Attachment runs are not archived, indexed, auto-named, added to unrelated history, or written to telemetry or diagnostic logs. Answers render with external links off.
7. **Never Web.** A turn with an attachment cannot run in Web or Both's web stage; earlier attachment turns never become prior for web-reaching turns.
8. **Visible in the panel.** A chip separate from the question text; incompatible modes disabled while attached; on an outdated host, expired reference or failure the draft is kept and the chip offers re-select or remove; the chip clears on navigation.

## Build order

1. **Privacy gate first.** An end-to-end test with synthetic secrets and hostile transcript content run through Page, Workspace, Web, Both, mode changes, retries, restart and history restore. It asserts the markers never appear in routing calls, tool arguments, web queries, embedding requests, catalog responses or newly indexed transcripts. It fails until steps 2-3 exist and stays as the release gate.
2. **Core service:** share grants (project and session), catalog, reference issue and resolve, extraction with budgets, scanning, no-index/no-archive runs.
3. **Wingman `@session`:** picker, chip, deterministic routing, Page-only answers.
4. **Later, if used:** Workspace synthesis split in two. A Workspace agent does permitted lookups without seeing the transcript; a tool-free writer combines that evidence with the session context. Lookups derived from the transcript need explicit approval.
5. **Much later:** autonomous session search through scoped gateway wrappers with their own authorization and budgets; Codex and archived sources once provenance (machine, owner, provider, id, revision) is reliable.

## Not doing now

Listing all sessions; inferring projects automatically; exposing `search_sessions`/`get_session` to any sandbox; sessions from other machines; a summarization call at attach time.

## Where Claude and Codex differed

Codex preferred per-session sharing as the default. The owner does not want per-question decisions, so project opt-in is the default and per-session sharing remains available; Codex lists project opt-in as acceptable.
