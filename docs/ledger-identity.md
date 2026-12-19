# Ledger identity contract

**What exists today:** in `internal/ledger`, the line type (schema `aimux.ledger/1`), the counting rule, a writer (`OpenWriter`: one file per writer, numbered lines, failed writes counted) and a reader (`ReadDir`: every `*.jsonl` file in the folder, lines of another schema skipped and counted), with tests. The model proxy writes a `model_call` line per request that reached its engine, with the session, a turn number and a call id it assigns as the request arrives (`internal/modelproxy/ledgerline.go`, `turns.go`). **Planned, not built:** the other writers (the collector for hooks, the MCP proxy, the tool gateway), and the run id. This document is the contract those will follow.

The ledger is a folder of JSON lines files, one file per writer. This page says which ids each line carries, where each writer gets them, and the rule a reader uses so every action is counted once. The code for the rule is `ledger.Count` in `internal/ledger`.

## The ids

Every line carries up to four ids, and the join is decided when the line is written. Nothing is joined afterwards by timing or text.

| Id | Is | Comes from |
|---|---|---|
| run | one Wingman question, spanning its stages | new: the run engine mints it per question and passes it to each stage with the lease. `profilerun.RunState.Children` already maps each stage to its session. Never inferred from a sandbox name |
| session | one conversation in a harness | the harness's own session id, in full. The 8-character tag derived from it stays for display only |
| turn | one user request and everything done for it | a number per session, derived by the model proxy and the hook each on its own; the rule and its evidence are in `superpowers/specs/2026-11-25-turn-identity.md` |
| call | one tool invocation, or one model request | for a tool, the harness's own id for it (`tool_use_id` in Claude Code, the call id in Codex): hooks receive it, and the model proxy sees it in the conversation. For a model request, the model proxy mints one |

Each line also carries its writer's name and a sequence number that only goes up for that writer. Hook events carry an event id: the call id plus the hook event's name.

## Sessions, agents and calls

A session is the parent of everything. Inside it, agents form a tree: the main conversation is the agent `root`, a subagent names the agent that started it, and a subagent may start its own. A call, a model request or a tool invocation, belongs to exactly one agent. Three levels can be read, each the sum of the one below: the session, an agent's run, a call.

| Line | Says | Carries |
|---|---|---|
| `session` | who and where a session is | its harness and version, where it runs (`aimux.place`: `host` or `sandbox`, written only on evidence, with `aimux.sandbox`), the session that started it when something says so (`aimux.started_by`), and the profile it was started from with that profile's digest then (`aimux.profile`, `aimux.profile_digest`), and what of aimux started it (`aimux.launcher`: `spawn` for the command, `tui` for the TUI's launcher, `dashboard` for the dashboard's), written by the `launcher` writer when one of them starts it on this machine, with or without a profile, under a harness that takes a session id at start (Claude Code today) |
| `agent` | who an agent is | its parent (`aimux.agent_parent`) and its kind (`aimux.agent_type`) |
| `model_call`, `tool_call` | what happened | the session, the agent, and ids. Nothing about who or where |
| `action` | what the owner had aimux do about a problem on the System overview | the problem's id (`aimux.item`, such as `service:model-proxy:older-build`), the action's (`aimux.action`) and how it ended (`aimux.outcome`: `ok` or `failed`); written by `aimux findings --fix`, the TUI's System view and the dashboard's System tab, all through `controller.ApplyAction` (writer `actions`) |

A fact of a session or an agent is written once on its own line, and again, with its time, when it changes; a reader takes the one in force at the time of a call. So a fact that arrives later, an identity among them, reaches every call without a call line changing. A line never has a field only one harness can fill: what a harness cannot supply is left out.

A tool call carries the harness's id for it as `call`, its tool as `gen_ai.tool.name` and, for an MCP tool, its server as `aimux.tool.server`. A model call names the tool calls its answer asked for in `aimux.asks`, by id. That list ties a tool call to the model call behind it without anything being remembered between the two, and an id in it with no tool call of its own is one that was asked for and never returned. A model call may carry the upstream's own id for the request as `aimux.request`, and `aimux.reasoned` when the engine's answer shows whether it reasoned.

Every line says how it was learned (`aimux.learned`): `seen` when aimux carried the call itself, `reported` when the harness said so, `verified` when a supervisor outside the agent recorded it. `seen` means the call passed through aimux; whether a tool succeeded is still what the harness put in its result.

## Which lines carry which ids

| Kind | Written by | Ids it carries |
|---|---|---|
| `model_call` | model proxy | session, turn, and a call id the proxy mints. A subagent's call carries its parent's session and its agent id and is marked as a side call. A background call has no session in its request body; its session comes from the `X-Claude-Code-Session-Id` header |
| `session` | model proxy; launcher (`aimux spawn`, the TUI's launcher or the dashboard's, as the session starts: that aimux started it, and the profile and its digest when there is one) | the session; written once, and again when a fact of it changes |
| `agent` | model proxy (the parent); collector (the kind, from an `api_request` or `subagent_completed` event) | session and agent |
| `tool_call` (secondary, `reported`) | collector, from a `tool_result` event | session, the harness's call id, the subagent, the harness's turn id as `aimux.prompt_id`; it lends the record its duration and class of failure |
| `tool_call` (primary) | model proxy, from the request that brings the result back | session, turn, the agent that made it (`root` for the main conversation), the harness's call id, and the event id (the call id and `:returned`). Which model call asked for it is read from that call's `aimux.asks` |
| `tool_call` (primary) | collector, from a hook | session, turn, the harness's call id, and the event id |
| `tool_call` (primary) | tool gateway, in a sandbox | run, session and call id. A call from an admin-token caller has no session |
| `tool_call` (secondary) | MCP proxy | the call id when the MCP request carries it; the proxy does not know the session today |
| `verdict` | whoever reached it: model proxy, MCP proxy, tool gateway, or collector for a hook's refusal | the ids of the call it ruled on. A tool gateway verdict for an admin-token caller has no session |
| `switch` | model proxy | session and turn. When the switch started a new session, the old one is `session` and the new one is `to_session` |

## The counting rule

A harness's call id is only unique inside its session, so the reader identifies a call by session and call id together. A secondary line that names its session is matched within it. The one exception is a secondary line that carries no session, as the MCP proxy's do, which can only be matched to a primary line by call id alone.

A reader applies these rules when it reads, so the order lines arrive in does not matter.

1. Two lines from the same writer and session with the same event id are one line, and the earliest is kept. This is how a hook event delivered twice is counted once.
2. A secondary tool call is dropped when a primary tool call has the same call id. The primary line is the record; the secondary one is only a cross-check. A secondary line that names its session is matched within that session only, and lends the record what the record lacks: a duration, a class of failure, the harness's own turn id. What the record already says is never replaced.
3. A secondary tool call with no call id is listed as unmatched. It is never counted and never silently dropped.
4. A secondary tool call whose call id no primary line has is counted, once, unless rule 9 sets it apart. It is then the only record of that call. It counts even without a session, which the MCP proxy never has today: the call happened, and who made it is unknown.
5. Any line with no session is listed as unmatched, except a line written by the tool gateway, because an admin-token caller has no session and its calls and verdicts are still real. (An `action` line is the exception, rule 10.)
6. The order of the input lines does not change the result.
7. Two primary tool calls with the same session and call id are one invocation, and the earliest is kept. This covers a sandbox that has hooks, where the collector and the tool gateway would both report the same call.
8. A `session` or `agent` line is a fact, not a call. One with no session is listed as unmatched. A writer's fact about a session or an agent that is written again unchanged, as a writer that restarted does, is held to one, the earliest; one that differs from the last is kept, with its time, also when it returns to an earlier value. The same fact learned another way (seen, reported) is another line.
9. A secondary tool call that a harness reported (`aimux.learned` is `reported`), that names its session, and whose call no primary line in that session has, is an orphan: something was reported for a call nothing recorded. It is set apart, and never counted as a call. A secondary line written on the call's own path, as the MCP proxy's are, is a witness and stays under rule 4.
10. An `action` line is something the owner had aimux do, not a call: it has no session and is neither counted nor listed as unmatched.

When rules overlap they apply in this order: duplicates are removed first (rule 1), then a secondary tool call that a primary line covers is dropped (rule 2), even when it has no session, and only then are lines with no call id or no session set apart (rules 3 and 5).

The reader also reports gaps: for each writer, the runs of sequence numbers missing between the lowest and highest it saw, as ranges. A missing number is a lost line. Ranges keep the report small when one sequence number is corrupt.

## Known limits of the rule

These follow from what the writers can know today, and each is a reason the MCP proxy's lines are only a cross-check until it learns the session.

- **A secondary line is matched by call id alone.** The MCP proxy knows no session, so if two sessions used the same call id, a hook's line in one would stand in for the proxy's line in the other, and two calls seen only by the proxy would count as one. Claude Code's tool-use ids are unique across sessions in practice; Codex's have not been checked. The fix is the one the design already names: bind each MCP connection to a session, so the proxy's lines carry it.
- **Two primary lines for one call keep only the earliest.** If the collector and the tool gateway both report a sandbox call, the ids the later line alone carried (the run on the gateway's line, the turn on the collector's) are not merged into the kept one. Writers that can both see a call must each attach every id they know.
- **A gateway line with a session but no call id is counted as it stands.** If the collector reported the same call with a call id, the two cannot be told to be one call. Whether a gateway request carries the harness's call id is the first item below.

## Not yet confirmed

Two assumptions this contract rests on have not been tested yet:

- Whether an MCP request carries the harness's call id to the MCP proxy and the tool gateway. If it does not, the MCP proxy's secondary lines have no call id and all land in unmatched, which limits the cross-check but cannot cause double counting.
- That Codex hooks receive a call id the model proxy also sees. If they do not, a Codex tool call reported by its hook cannot be joined to the model call that asked for it.

## The file format

One JSON object per line, in `~/.aimux/ledger/<writer>.jsonl` (folder 0700, files 0600). Every line names its `schema`. Field names follow OpenTelemetry's generative-AI conventions where one exists (`gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens`), version 1.27.0 (the first with `gen_ai.usage.input_tokens`), recorded on each line as `semconv`; aimux's own fields start with `aimux.`. A line says how an action went and never what it said: no prompt, answer, tool argument or path.

Two rules keep a mix of versions safe. A reader that meets a line of a schema it does not know skips it and reports how many it skipped, and any total over them is incomplete. A writer that finds such a line at the end of its own file refuses to write there.

A writer continues its numbering from the last line on disk. A write that fails is counted, and its number is not used again, so a reader sees the loss as a gap. One limit: lines lost at the very end of a file, just before a restart, leave no gap, because the numbering picks up from what is on disk. They show only in the writer's health answer (its latest number and its count of failed writes) while it runs.

`gen_ai.usage.input_tokens` is the whole prompt, as OpenTelemetry defines it; the part read from a cache is included in it and also given on its own as `aimux.usage.cache_read_input_tokens`. Only one process may have a ledger file open for writing; a second is refused.

A model call carries `aimux.role`, the kind of work it was: `main`, `subagent`, `background`, or `aimux` for a call aimux makes for itself (naming a session, detecting corrections), which names its feature in the `X-Aimux-Caller` header and on the line as `aimux.caller`. It is decided from the facts of the call (its session, a subagent's id, whether the request itself named the session), never from the model named, and a request does not say which kind of subagent sent it. `aimux.side` stays, true for the two that are not `main`. A line written before roles has no `aimux.role`; a reader gets its role by the same rule from `aimux.agent` and `aimux.side`, which it does have.

A failed model call that met a limit carries `aimux.limit`: `short` for a rate limit of the moment, which the harness sends again by itself, and `plan` when the plan's allowance is used up until its window starts again. The two are told apart by the plan's own word in the answer's headers, not by the status, which is 429 for both. Only a call passed on to an engine that speaks the Messages API can carry it; a Codex turn does not.

A call that met a plan limit on a proxy told to report (`--on-limit report`) also carries `aimux.on_limit`: `would:<engine>` when a fallback would have gone there, `would_not:<reason>` otherwise. It is a report: nothing was sent anywhere else.

A model call that failed carries `http.response.status_code`, the status the session was given: 429 for a rate limit, 401 for a refused login, 502 when the proxy itself had to answer for an engine that gave none. It is absent on a call that succeeded and on one that ended before any answer; `aimux.outcome` still holds the writer's own word for what went wrong. The field is an addition to schema 1: a reader that does not know it ignores it.

## The index

The files are the truth and stay append-only text. Beside them, `index-v<N>.db` (SQLite, `internal/ledger/index`; N is the index's schema version, so two builds of aimux running at once each keep their own file and an older `index.db` or `index-v<N>.db` can be deleted) holds the same facts in tables, so a reader asks one place and a chart is one grouped query. It is built from the files, follows them as they grow, and can be deleted at any time: `index.Rebuild` or the next `Refresh` builds it again. It holds nothing the files do not, and less: `switch` and `verdict` lines and a few fields (the HTTP status, the limit a call met) are in the files only. `aimux cost --by tool` reads it (`controller.ToolMeter`); the model-call meter still reads the files.

| Table or view | What a row is |
|---|---|
| `sessions` | a session: harness, version, place, sandbox, who started it, its first and last line |
| `agents` | a subagent of a session: its parent and its kind |
| `model_calls` | a model call: session, agent, turn, engine, models, tokens, timings, outcome, whether it reasoned |
| `tool_calls` | a tool call that counts by the rule above: tool, server, outcome, duration, the agent that made it, and `asked_by`, the model call whose answer asked for it |
| `facts` | every session and agent line as it was said, for asking what was true when a call was made |
| `asks` | a tool call some answer asked for; one with no row in `tool_calls` never came back |
| `tool_reports` | what a harness reported about a call nothing recorded |

`Refresh` reads each file from where it stopped to its last whole line, so a line still being written is left for the next call. A file that is shorter than what was read, starts differently, or is gone was replaced, and the whole index is then built again. A fact said twice keeps the later line's word, whatever order the lines arrive in. Processes may refresh at once.

Measured on a simulated year (two million lines, one writer): a first build takes 23 s, a refresh after one new line 1.3 ms, and a count of the last day's tool calls with a sum of its tokens 5 ms.

## What the collector reads

The collector (`aimux collect`) writes to `collector.jsonl` what only the harness knows. From a `tool_result` event it reads the session, the call id, the tool's name (not for an MCP tool, which the harness calls `mcp_tool`), the duration, whether it succeeded and the class of a failure, the turn id and the subagent. From an `api_request` or `subagent_completed` event of a subagent it reads the session, the subagent, its kind and its parent. It reads no other attribute: an event's prompt, tool input, tool parameters, error text, email and account ids are never looked at. Each fact is written once while the collector runs. Its `/health` reports `ledger_seq`, `ledger_failed`, `ledger_refused` (events of these kinds without the ids to place them) and `ledger_off`. `aimux collect --ledger=false` writes nothing.

With the collector off, the timeline is complete: every call is there from the model proxy, and durations and kinds read as not known.
