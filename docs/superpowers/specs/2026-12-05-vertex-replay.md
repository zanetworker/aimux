# Vertex engine, slice 1: the replay check

<!-- no-images: result tables; the design note has the request path -->

Run on the owner's Mac on 2026-12-05, Claude Code 2.1.337 in print mode, against the owner's corporate Vertex
project (location `global`, model `claude-opus-5-5`), as the [Vertex engine spec](2026-12-01-vertex-engine.md)
asks before building. A local forwarder stood between Claude Code and Vertex and recorded shapes only: paths
with the project masked, header names, `anthropic-beta` values, body keys, block types and counts, statuses,
error types, stream event types and token counts. No body, no content and no credential was written; the
Google token came from the Mac's application-default login and stayed in memory. 16 calls in all.

Two ways in:

- **Control**: Claude Code's own Vertex mode (`CLAUDE_CODE_USE_VERTEX=1`), its paths forwarded unchanged with
  a Google token added.
- **The design**: Claude Code in its usual Messages mode, rewritten as the spec says: the model moved from the
  body into the path (`…/publishers/anthropic/models/claude-opus-5-5:streamRawPredict`), `anthropic_version:
  vertex-2023-10-16` added, `anthropic-beta` passed on, the caller's key not sent, `count_tokens` answered
  locally.

## Results

| Check | Control (Vertex mode) | The design (Messages mode, rewritten) |
|---|---|---|
| A tool round trip, streamed | 200, 200 | 200, 200 |
| The answer names the model | `claude-opus-5-5` | `claude-opus-5-5` |
| Cache: second call of a session | written again (18,266), no hit | hit (18,429 read, 95 written) |
| `anthropic-beta` | its own set of 6, all accepted | 10 sent; `advisor-tool-2026-03-01` refused (400 `invalid_request_error`, naming it); Claude Code retried without it and succeeded |
| A Vertex-made session, carried on on Anthropic, then back on Vertex | | both 200; Vertex hit its cache again (21,470 read) |
| An Anthropic-made session with a signed thinking block, carried on on Vertex | | 200 on the first try after the beta refusal; cache hit next call (20,621 read) |
| A subagent (`Agent`, general-purpose, unpinned) | | its calls asked for `claude-opus-5-5` and went to Vertex |
| `count_tokens` | | not called in print mode |

Betas the control sends: `claude-code-20250219`, `effort-2025-11-24`, `interleaved-thinking-2025-05-14`,
`thinking-token-count-2026-05-13`, `tool-search-tool-2025-10-19`, `web-search-2025-03-05`. In Messages mode
Claude Code sends instead, and Vertex accepted: `advanced-tool-use-2025-11-20`, `context-management-2025-06-27`,
`inline-tools-2026-09-15`, `mid-conversation-tool-changes-2026-07-01`, `per-turn-control-2026-07-01`. Thinking
ran as `adaptive`, `display: omitted`.

## What this decides

1. **The rewrite works as designed**: streaming, tool calls, the served model in the answer, and the cache,
   which works better than in Claude Code's own Vertex mode.
2. **Betas are filtered, not passed through blind.** Vertex refused one beta Claude Code sends in Messages
   mode, and Claude Code recovers by dropping the feature, once per new process, at the cost of a failed round
   trip each session. The engine drops a beta Vertex refuses: it reads the refused names from a 400 that names
   `anthropic-beta` values, retries once without them, remembers them for the proxy's life, and says so on the
   call's ledger line. Body fields are never dropped this way. (`advisor-tool-2026-03-01` is the one seen.)
3. **Signed thinking crosses providers** for `claude-opus-5-5`: a block signed on the owner's Anthropic login was
   accepted by Vertex, and a Vertex-made session carried on on Anthropic. The engine passes thinking through
   unchanged, as decided.
4. **One payer per session holds for subagents**: an unpinned subagent inherits the main model, so it stays on
   Vertex. Side calls on Claude Code's small model (titles, summaries in an interactive session) did not occur
   in print mode; slice 2 checks that they follow the session's engine, as decided.

## Not covered here (slice 3's cutover check)

An interactive session (its side calls and compaction), a non-streamed answer, `count_tokens`, and a session
that moves through a `codex:` turn and back.
