# aimux programme: goal, state and order of work

The one place that says where aimux is going, what is being built now, what is next, and what is waiting. Read
this first. It is updated in the same change as the work it describes.

- The shape and the experience: `../specs/2026-11-25-aimux-product-shape-draft.md`
- The proxies, the ledger, the meter, engines and rules: `../specs/2026-11-23-aimux-governance-metering-and-evals-design.md`
- The five-minute version of the second: `../specs/aimux-design-one-page.html`

<!-- no-images: a status page; the design documents carry the figures -->

## The goal

This section changes only by the owner's decision, and each change is a line in the decision log below.

aimux is one tool that is very easy to use:

```text
install      one file, then `aimux`: your sessions, no setup
turn on      aimux setup: inference proxy, MCP proxy, phone access, sandboxes, evals
work         plain `claude`, on any model, recorded
see          cost, trace and refusals in one view, whoever started the session
improve      the right model per task; your corrections become tests
upgrade      one command, the previous build put back when the new one does not answer
```

Three things hold on the way there:

1. **The daily setup keeps working.** The owner depends on the model proxy and the MCP proxy every day. Existing
   commands keep working, and a service changes build only through an upgrade that can put the previous one back.
2. **One record.** Every model call, tool call and refusal is one ledger line, and anything aimux could not see is
   labelled as not covered.
3. **One tool, one version.** The parts share a release. What is versioned separately is what they agree on:
   the ledger line, the health answer, the sessions API, shared files.

## Now

The whole list, in order. Each line points at its stage row below for the detail.

| | Stages | |
|---|---|---|
| Done | 0, 1, 2, 3 | Land what is waiting; one record; one way in; a second engine by choice |
| Ready to close | 5 | Tool calls in the ledger, the timeline and the System view: waits only on the owner's close |
| Ready to close? | 4 | The right model per task: every piece is built (`on_limit: report` is in the proxy) and the services run current builds; the owner decided not to set the subagent role. To check with the owner |
| In progress | 4d phase 2 | Sandboxed sessions through the model proxy. Done: the design, step 0, the entrance (#251) and its login provider (#252). Next: slice 3, the profile engine puts a lease per turn and its policy points `model` at the entrance, behind a setting; then slice 4, the TUI's sandbox launch; then cut direct egress when the owner turns it on |
| In progress | 5b | See it in one place. Left: the Timeline-to-Trace jump on the dashboard; the harnesses and sandboxes on the dashboard's System tab; a Timeline for sandbox sessions (comes with 4d) |
| In progress | 4c | A first page outside the terminal. Left: the dashboard header and the TUI cost view move to the meter, which needs prices (6) |
| Waiting on the owner | 5c | From findings to actions: draft design #250, two questions (is the first set right; the digest as a notification or a page) |
| Housekeeping | | The `internal/mcpproxy` test that times out in CI (three PRs in a row) |
| Designed, parked | | Engine budgets and the Vertex engine: specs written, Codex-reviewed (sound with changes); the review is to be folded into the specs |
| Next | 6 | Numbers and "auto": prices, per-call routing, the eval engine |
| Next | 5d | One MCP proxy with trust as its feature |
| Later | 4b, 7, 8 | A limit continues on another engine (waits on a captured limit and the owner's decision); every session covered; the managed-sessions design (left alone by the owner's decision) |
| Beside this list | | Idle time and doze, designed in its own session; it will propose ledger line kinds and reuse a permission-wait line if one is added. "Sign in with ChatGPT" for Codex, once it is open beyond launch partners |

## Stages

A stage is done when its "done when" line is true on the owner's machine, not when its code is merged.

| Stage | Delivers | Done when | Roadmap items | State |
|---|---|---|---|---|
| 0. Land what is waiting | Promote survives a cold start; `aimux upgrade`; the MCP proxy on its own copy; the two flaky tests | `aimux upgrade` has moved the live model proxy, collector and MCP proxy, so `aimux status` shows no service running `~/go/bin/aimux` and a `go install` changes none; a broken build has been rolled back once on purpose; both flaky tests pass 20 runs in a row | Small work below | Done on the owner's machine, 2026-12-01. A build whose proxy refuses to start was upgraded onto the live model proxy: it did not answer within 20 s and build 431 was put back and answered, 24 s end to end, `aimux upgrade` exiting 1 with the reason. The real upgrade then moved the model proxy 431 to 457 and the collector 383 to 457 in 3 s, all four services ok. The promote check was dropped by the owner's decision (see the decision log) |
| 1. One record | Ledger files written by the model proxy; a reader; a first meter | `aimux cost` shows requests and tokens per session and model for a day of real use, and its totals match `aimux model proxy stats` | Slice 1 | Done on the owner's machine, 2026-12-01. Built: the schema, writer and reader ([#138](https://github.com/zanetworker/aimux/pull/138)), what identifies a turn ([#139](https://github.com/zanetworker/aimux/pull/139)), the model proxy writing a line per call ([#140](https://github.com/zanetworker/aimux/pull/140)), and `aimux cost`. Checked: for every full day from 2026-11-26 to 2026-11-30 the stable proxy's ledger and its request history agree call for call and token for token (1,755 calls and 483.8 M input tokens on 2026-11-29, for one); over the whole ledger `aimux cost` counts 4,569 of 4,570 model calls, the one left out reported as `unmatched` (a call with no session), 36 input and 13 output tokens apart |
| 2. One way in, and identity | The entry wrapper behind `claude-codex`; the registry of parts; the parts menu in `aimux setup`; `enable`, `disable`; job files generated from the registry | A background call carries its session in the ledger; the model proxy's job file is one aimux wrote | Slice 2, base items B1 and B3 | Done on the owner's machine, 2026-11-26. Both conditions hold: all 56 background and subagent calls the stable proxy recorded that day carry their session (and all 190 main ones), and the model proxy and the MCP proxy are under management, adopted through the menu in `aimux setup` with no restart, `aimux setup --check` saying "Nothing to change". One thing the owner found on that run is still to build: starting a session through the proxy takes an `eval` line nobody would guess; a launcher (`aimux claude`) is proposed and waits on his word for the name. Plan: `2026-11-25-stage-2-one-way-in.md`; settings shape: `../specs/2026-11-25-parts-settings.md` |
| 3. A second engine, by choice | Anthropic passthrough and a sandbox entrance; switching model by hand in a session | A Claude session routed through the proxy runs a streamed tool call on Anthropic, then continues on Codex | Slice 8a | Done on the owner's machine, 2026-11-26: a Claude session through the proxy ran tool calls on Anthropic, continued on Codex and came back, in his own interactive session, and the stable proxy answers with both engines. Not built: the sandbox entrance, which moves to the profiles work after stage 4. Plan: `2026-11-25-stage-3-second-engine.md` |
| 4. The right model per task | Roles mapped to engines; fallback on a limit error | A helper runs on another engine than its main conversation without being told to, and the ledger shows both | Slices 8b, 8c | In progress, built but for one piece. The owner approved the plan on 2026-11-26 (`2026-11-26-stage-4-right-model-per-task.md`). Done and merged: task 0, evidence; task 1, every model call has a role (`aimux cost --by role`; on the owner's ledger, 331 main and 85 subagent calls in a day); task 2, `models`, `roles` and `on_limit` in the settings, with `aimux engine model` and `aimux engine role`, and what each of his subagent definitions runs on in `aimux engine list`; task 3, the subagent role reaches a session through its shell; the first half of task 4, the plan's allowance read from each answer and shown (`aimux model proxy status`: 38% of the week used on 2026-11-26), and a limit named `short` or `plan` on the ledger line. Left for the driver: the `on_limit: report` line. Left for the owner: `aimux upgrade`, since his services run build 301 and none of this is in the running proxy until then; then set a role and see a subagent on Codex On 2026-11-27 the owner decided not to set the subagent role (see the decision log): the settings, the commands and the views stay, and choosing a model for a subagent's work moves to stage 6. |
| 4, in parallel. Evals resume | In the eval session: contracts, detection in shadow, migration, the review queue | A correction made in a Codex session appears in the review queue | Eval phases 0 to 3; base item B5, built in this stage | Paused by the owner. Resumes after stage 1 only on his word |
| 4b. A limit continues on another engine | The fallback the stage 4 report prepares: decided before the first byte, only on a fresh turn, lasting the whole turn | A session that meets Claude's plan limit carries on on Codex and says so | Slice 8c | Not planned yet: waits on a captured plan limit and the owner's decision on who may be sent to a second provider |
| 4c. A first page outside the terminal | One page in the web dashboard: the services and their health, the proxy's diagnosis, engines and roles, cost per session, engine and role; the TUI and dashboard cost views read the ledger's meter | The owner answers "is anything broken, what ran where" from a browser, and the three frontends agree on cost | New, approved by the owner on 2026-11-26 | In progress. Done: the dashboard's System tab ([#183](https://github.com/zanetworker/aimux/pull/183), [#184](https://github.com/zanetworker/aimux/pull/184)) and the TUI's System view on `M` ([#186](https://github.com/zanetworker/aimux/pull/186)): services, the proxy's diagnosis, engines and roles, model calls by role, model, session and day, read from the same functions as the commands. Left: the dashboard header and the TUI cost view still count from transcripts; they move to the meter with prices |
| 4d. Profiles | `aimux spawn --profile`; overlays on a profile; the proxy inside sandboxed sessions | A host session and a sandboxed one start from the same command and both are recorded | The owner's session-to-policy analysis; the sandbox entrance left over from stage 3 | Resumed on 2026-11-28 in three phases the owner approved. Phase 1, host profiles start sessions: `aimux spawn --profile` ([#216](https://github.com/zanetworker/aimux/pull/216)) and the profile on the session's ledger line ([#217](https://github.com/zanetworker/aimux/pull/217)) are done. Profiles are harness-neutral: a harness is one registration ([#222](https://github.com/zanetworker/aimux/pull/222)) and a profile's `harness` is an optional pin, so `aimux spawn codex --profile coding` runs Codex under the same contract. Phase 1 is done: every local `aimux spawn` is recorded as started by aimux ([#232](https://github.com/zanetworker/aimux/pull/232)), the TUI has a Profiles view ([#233](https://github.com/zanetworker/aimux/pull/233)), and a profile is chosen in the TUI's launcher and the dashboard's launch dialog through one plan, `controller.PlanHostSpawn` ([#234](https://github.com/zanetworker/aimux/pull/234)). Along the way: permission modes are one vocabulary mapped by each harness, and `default_mode` is honoured ([#231](https://github.com/zanetworker/aimux/pull/231)); `aimux spawn` typed at a terminal starts in that terminal ([#229](https://github.com/zanetworker/aimux/pull/229)); the profile is shown on the agent lists ([#230](https://github.com/zanetworker/aimux/pull/230)). Phase 2, sandboxed sessions through the model proxy on a listener of their own, with a lease per session: designed ([spec](../specs/2026-12-01-sandbox-entrance.md)); step 0 passed on 2026-12-02 ([results](../specs/2026-12-02-sandbox-entrance-spike.md)); the entrance itself is built, off unless `--sandbox-entrance` ([#251](https://github.com/zanetworker/aimux/pull/251)); next, the profile engine puts leases (slice 3); a sandbox row's Timeline says its calls skip the proxy until then ([#248](https://github.com/zanetworker/aimux/pull/248)). Phase 3, add-ons under a ceiling the owner approved: deferred until the first two are in use |
| 5. See everything | Hooks report tool calls; the MCP proxy and tool gateway write lines; changed tools flagged on the host | One session's timeline shows its model calls, built-in tools and MCP tools, each with its source | Slices 3, 4 | In progress. Plan approved by the owner on 2026-11-28 ([plan](2026-11-27-stage-5-tool-calls.md), [evidence](../specs/2026-11-27-tool-call-evidence.md)): the model proxy is the record, reading tool calls from the requests it carries; telemetry adds duration and the kind of subagent; an index beside the ledger's files is the one place every reader asks. Done (tasks 3 to 6 and 8 to 10): the ledger's `session`, `agent` and tool-call lines ([#193](https://github.com/zanetworker/aimux/pull/193)); the model proxy writes them, each tool call once, and names on a model call the tools its answer asked for, the upstream's request id and whether it reasoned ([#194](https://github.com/zanetworker/aimux/pull/194), [#195](https://github.com/zanetworker/aimux/pull/195)); the index beside the files ([#196](https://github.com/zanetworker/aimux/pull/196), a simulated year: 23 s to build, 1.3 ms to refresh, 5 ms to count a day); `aimux cost --by tool` ([#197](https://github.com/zanetworker/aimux/pull/197)) and `--by subagent` ([#199](https://github.com/zanetworker/aimux/pull/199)); `aimux timeline <session>`, call by call or per agent as a tree ([#198](https://github.com/zanetworker/aimux/pull/198)); the MCP tools `get_usage` and `get_session_timeline` ([#200](https://github.com/zanetworker/aimux/pull/200)). Checked on a real session through a dev proxy: 7 of 7 tool calls matched the transcript, with no content in the file. The owner's own proxy records tool calls once he runs `aimux upgrade model-proxy`. The collector records what only the harness knows, a tool call's duration and class of failure and a subagent's kind (task 7; checked with a real session's telemetry: 4 of 4 tool calls, the kind, no content); it does so on the owner's machine once he runs `aimux upgrade collector`. The collector is a part (`aimux enable collector`, `aimux disable collector`, planned and applied like the two proxies; task 2, without the rename). The collector's launchd job is renamed from `com.azaalouk.aimux-collect` to `com.aimux.collector` (the owner agreed on 2026-12-01): a job under the old name is upgraded where it is and moved by `aimux setup --apply`, which puts it back if the moved job does not answer. Moved live on 2026-12-01 in 0.4 s; the collector answers on build 462 under the new name. An MCP call shows its server in `aimux timeline` (`JirAIa: search_issues_jql`, and `server` in `--json`). Left: the owner's close (task 11) |
| 5b. See it in one place | An admin view in the dashboard over the ledger: cost and calls per engine, model and session; the distribution of tools; a session's timeline; the health of each service | The owner answers "what ran where, what did it cost, and is anything broken" from one page, with no command | New, asked for by the owner on 2026-11-26 | In progress. Done: a session's calls on a clock, one layout for both screens: the TUI's Timeline on `w` ([#206](https://github.com/zanetworker/aimux/pull/206)) and the dashboard's Timeline tab ([#207](https://github.com/zanetworker/aimux/pull/207)), following the latest turn; `aimux findings`, what is worth a look with what to do ([#208](https://github.com/zanetworker/aimux/pull/208)); the TUI's System view opens with the findings and holds what Health showed ([#210](https://github.com/zanetworker/aimux/pull/210)); the dashboard's System tab opens with them and lists tool calls and subagent runs ([#211](https://github.com/zanetworker/aimux/pull/211)). Before these, so the record under the screens is whole: one telemetry receiver per machine ([#203](https://github.com/zanetworker/aimux/pull/203)), the sandbox telemetry policy ([#204](https://github.com/zanetworker/aimux/pull/204)), and a sandbox's trace read from the sandbox itself ([#205](https://github.com/zanetworker/aimux/pull/205)). Enter on a call in the TUI's Timeline opens the Trace on that call's turn ([#214](https://github.com/zanetworker/aimux/pull/214)). Left: the same jump on the dashboard; the harnesses and sandboxes on the dashboard's System tab; a Timeline for sandbox sessions, which needs the proxy in front of a sandbox (4d) |
| 5c. Change it from where you see it | The System view (TUI) and the System tab (dashboard) can change what they show, interactively: switch an engine or a part, give a role a model, upgrade or restart a service, run the fix a finding names. Each goes through the functions the commands use (`parts.EnableEngine`, `SetRole`, `PlanParts`/`ApplyParts`, `UpgradeServices`), shows the plan first and asks before a restart. The views also show what lives in Claude Code's own settings and bears on a session: the hooks aimux installed there (`internal/claudehooks`), and how compaction is set (on or off, the auto-compact window, what runs before it), read only unless aimux owns the entry | The owner configures aimux from aimux, without leaving for a terminal and remembering a command | Asked for by the owner on 2026-11-27, for later | Not started. Today both views read only and name the command to run. `parts.EditCandidates` already lists what each change would accept, which is what a picker needs |
| 5d. One MCP proxy, with trust as its feature | Today two services stand in front of the same MCP servers: the MCP proxy (port 7381, sessions on the owner's machine, everything he has) and the tool gateway (port 7390, sandboxed sessions, only approved read-only tools, pinned, with a pass per turn). They share one library and differ in policy. They become one MCP proxy in name, in `aimux status`, in `aimux setup` and in the views, where how much a caller is trusted is a setting of the proxy: a host session gets everything, a sandboxed one gets what its profile and the owner's approvals allow. First the name and the presentation; one listener only if it earns it | The owner sees one thing where there is one idea, and understands what the gateway is for | Asked for by the owner on 2026-11-27 | Not started. Conditions the owner set: it keeps working for every caller, Wingman included, and nothing of Wingman's breaks. So the guarded entrance stays a separate way in until a test shows a sandbox cannot reach the unguarded side: a sandbox reaches port 7390 and nothing else on the machine today, and that is the control the profile design rests on. Coordinated with the Wingman session, and with the `aimux-redsign` session, which is working in the same files |
| 6. Numbers, and "auto" | Full meter; spans; rules; the model catalog fed by eval cases; "auto": a session or subagent asks for `auto` and the proxy picks from the catalog. It starts narrow: a run is labelled by the tools it uses (edits code, writes a document, gathers, investigates), the label goes in the ledger, and only runs seen editing code go to Codex; the rest stay where they are until the owner's evals say otherwise. A label by tools is known once a run has used one, so what can be decided at a run's first call is the first thing to find out. Whether the proxy may also read the task to decide is the owner's decision | Cost with measured, estimated or unpriced on every surface; "auto" names the evidence for a choice. The owner's goal: the best model for the job without naming one, since nine in ten of his subagents are `general-purpose` and carry no label | Slices 5, 6, 7, 8d to 8f; eval phases 4 to 6; evidence in [what subagents do](../specs/2026-11-27-helper-work-evidence.md) | Not started. After stage 5, which puts tool calls in the ledger. On 2026-11-27 the owner named per-call routing by the proxy as what he wants most from this stage |
| 7. Every session covered | The inference proxy in front of all Claude Code sessions | Plain `claude` is recorded, after the checklist in the product-shape draft has passed on the dev channel | New | Begun on the owner's machine, 2026-11-26: one line at the end of his `~/.zshrc` runs `aimux model proxy env` in every new shell, so every way he starts Claude Code goes through the proxy, and a shell opened while the proxy is down goes direct. Not covered: scheduled jobs, sandboxed sessions, the Codex CLI. The checklist in the product-shape draft has not been walked |
| 8. Later | Schedules and triggers; `aimux run`; backends beyond local; the Codex CLI as a harness in front of the proxy (the Responses API served beside the Messages API), last, on the same architecture | Decided when stage 6 is done | Base item B4; the `managed-sessions` design | Not started |

## How this page keeps the work on course

1. **Every change names its stage.** A pull request's description starts with the stage it serves. Work that
   serves no stage is either small work (below) or parked.
2. **A new idea goes to "Parked" first.** It moves into a stage only when it serves the current or the next one,
   or the owner moves it.
3. **When the order changes, three things change together:** the Stages table, one line in the decision log
   saying what moved and why, and a check that "The goal" still reads true. If the goal no longer reads true,
   the owner decides, not the session.
4. **"Now" always names one thing in progress and one thing next.**
5. **A stage closes with evidence.** Its "done when" line is checked on the real services, and what was checked
   is written under "Done".

## Small work

| Item | Why | Stage | State |
|---|---|---|---|
| Promote survives a cold start | The first request after a restart can time out, and a good build is then rejected | 0 | Done ([#133](https://github.com/zanetworker/aimux/pull/133)). Not yet seen in a real promote |
| `aimux upgrade`: services run from their own copy | Three launchd jobs start `~/go/bin/aimux`, which any install overwrites | 0 | Done for the model proxy and the collector, in the same change as this line. The live jobs move when the owner runs `aimux upgrade` |
| `aimux upgrade` probes the port its job passes | A job started with `--port` is probed on the configured port, so a healthy upgrade would be rolled back. Neither live job passes a port | 0 | Not started |
| A stale promote lock after a killed model proxy upgrade | The lock is a folder and outlives a killed process; the error names it so it can be removed. A lock that releases on exit needs the promote script to share it | 0 | Not started |
| A kill in the instant after `aimux upgrade` puts a leftover build back | The record of the interrupted swap is used up before the restart; a kill exactly there leaves the unchecked process running with nothing on disk to say so | Any | Not started |
| `aimux upgrade` and a previous build without a health answer | A rollback to a build older than `/healthz` restarts it but cannot confirm it, and says the rollback failed | Any | Not started |
| A request waiting for a slow Codex start cannot give up | The wait is on a mutex, so a caller's own deadline is not honoured while another caller starts Codex | Any | Not started |
| The MCP proxy runs from its own copy | `aimux mcp proxy install` pointed its job at the binary that ran it and would have moved it back. `aimux upgrade` now handles it, and an install keeps a moved job where it is | 0 | Done ([#136](https://github.com/zanetworker/aimux/pull/136)). The live job was moved on 2026-11-25 and runs build 213 from its own copy. It has no previous build beside it: the CLI it ran had already been replaced by the same build |
| Flaky test `TestProxyStatus_NeverPrintsEnvValues` | A real fault, not a test fault: an MCP server that exits so fast that the start itself fails lost its stderr, so its error did not say why. Reproduced under Linux (3 of 3 runs) and fixed in `internal/mcpproxy/stdio.go` | 0 | Done, in the same change as this line |
| Flaky test `TestClaude_SharesOneLiveCache` | Failed once in the full suite; it depended on a one-second cache surviving a loaded machine. An attempt that outlasts the window is now repeated | 0 | Done, in the same change as this line |
| Requested and served model in the request history | Only the first is recorded | 1 | Folded into slice 1 |
| Hooks that run another aimux than the one upgraded | If Claude Code's MCP hooks run an older aimux from another path, its installer points the MCP proxy's job back at itself. On this machine the hooks run the CLI on the PATH, so it does not arise; the guide says so | Any | Not started |
| Every merge makes every service look out of date | One version for the tool means `aimux status` flags a service after a merge that did not change it, and a plain `aimux upgrade` restarts it for nothing | 2 | Not started. Belongs with upgrading a service only when idle |
| A request in flight at shutdown loses its ledger line | The proxy closes its ledger before its handlers have finished, as it does its request history | 1 | Not started |
| A resent request after a proxy restart counts as a new turn | The fingerprint that recognises it is kept in memory only | Any | Not started |
| The TUI cost view and the dashboard read the meter | They count from transcripts with their own arithmetic; `aimux cost` reads the ledger | 5 | Not started |
| The tool gateway reports its build | Its build column in `aimux status` is empty | Any | Not started |
| The tool gateway runs from its own copy | It runs a hand-kept copy under `~/.aimux/wingman/bin/` | 2 | With the Wingman session |
| Services follow an installed release by themselves | After `brew upgrade` nothing moves the services | 2 | Not started. For release builds only; the owner's services move when he says so |
| `aimux status` advisory notes | A collector on a non-default port is not found; a row's state is decided in the command package | Any | Not started |
| Codex web search as a per-listener setting | Wingman's web reader needs it | 3 | Not started |
| Show the inference proxy under that name | The command and package are `model proxy` | 2 | Decision 6 in the product-shape draft |

## The slices, for reference

The numbered slices are the governance spec's build order. Each gets its own plan under this folder, written
when the one before it is done. The Stages table above says when each is done.

| Slice | What it delivers | Depends on | State |
|---|---|---|---|
| 0a | Passthrough test: does the Claude login work through a local address | nothing | Host half passed. Sandbox half with the Wingman session |
| 0b | `aimux status` | nothing | Done, live ([#130](https://github.com/zanetworker/aimux/pull/130)) |
| 0c | Ledger line and the rule that counts each action once | nothing | Done ([#129](https://github.com/zanetworker/aimux/pull/129)) |
| 1 | The ledger: lines with ids and both models; a reader; a first meter | 0c | Next |
| 2 | Entry wrapper | 1 | Not started |
| 3 | Reporting hook through the collector; then Codex | 1 | Not started |
| 4 | MCP proxy and tool gateway write lines; pins in warn mode; sandbox log reader | 1 | Not started |
| 5 | Full meter | 1 | Not started |
| 6 | Traces produced from the ledger | 1 | Not started |
| 7 | Rules | 1 | Not started |
| 8a | Anthropic passthrough engine and a sandbox entrance; switching by hand | 0a | Not started |
| 8b | Engine policies: roles mapped to engines | 8a | Not started |
| 8c | Fallback when a limit error comes back | 8a | Not started |
| 8d | Model catalog, `aimux models`, "auto" by rules | 8b | Not started |
| 8e | Keeping both engines warm | 8a | Not started. Rests on an untested Codex ability |
| 8f | The route function as auto's second tier | 8d | Not started |

Base items from the product-shape draft: B1 the registry of parts, B2 the service contract (done by doing slices
3 and 4), B3 generated job files, B4 sessions with triggers, B5 one shared session reader.

## Decision log

| When | Decision | Why |
|---|---|---|
| 2026-11-24 | Evals paused | Until the turn id exists |
| 2026-11-25 | `aimux upgrade` replaces extending the promote script to every service | Promoting each piece by hand is a release gate, not how a tool is used |
| 2026-11-25 | Parts keep their real names: inference proxy, MCP proxy | What is on the screen matches the documentation and the logs |
| 2026-11-25 | Generated job files first; a daemon only when schedules or a second platform need one | No new code between the owner and his two daily proxies |
| 2026-11-25 | Routing per task and evals move ahead of the reporting hook; schedules and `aimux run` go last | The owner ranks them higher, and neither needs the hook |
| 2026-11-25 | The inference proxy in front of every session is a separate, late stage with a checklist | It would make the proxy a dependency of every session |
| 2026-11-25 | At most two pre-push review rounds per change, then it ships with the open findings listed, unless a P0 is open | `aimux upgrade` took six rounds; each found narrower cases and cost about eight minutes |
| 2026-11-25 | Stage 3 (a second engine) is built before stage 2 (entry wrapper, parts menu) | The owner approved it: the two do not depend on each other, and the second engine changes what he can do each day |
| 2026-11-25 | A session going to Anthropic presents the proxy key as a path prefix in its base URL, not as a custom header | The prefix arrived on every request of six real sessions; the header was missing from `HEAD /api/hello` |
| 2026-11-25 | The merged model list (`GET /v1/models` answered with both engines' models) waits for the interactive check in stage 3's task 5 | No real session asked for the list in any captured run. With a login the request goes to Anthropic unchanged; if `/model` turns out to read the list from the proxy, it is built then |
| 2026-11-25 | The `parts:` section: engines are map keys named for where a request goes; `type` is the backend's protocol and `auth` whose credential is sent; the front (`serves`) is separate from the back (`engines`); `enable` and `disable` switch, `add` and `remove` are for a named upstream | The owner's review of the first shape, which copied the command line's flags. Named things are already map keys in aimux's other files |
| 2026-11-25 | aimux changes only what it owns in a job file (the program and the arguments from the settings), and refuses a file it cannot split | Rewriting the file would drop what was set by hand, the service's PATH among it |
| 2026-11-25 | `aimux model proxy env` sets nothing about telemetry, though the stage 2 plan had it print the collector's variables | Those variables also turn on logging of prompts to the collector; that should be a choice in the owner's shell, where his is already made, not a side effect of pointing a shell at the proxy |
| 2026-11-25 | A command asked to apply exits 1 when the file changed and the machine did not, and says which | A script must not read "done" for a switch that was only written down |
| 2026-11-26 | aimux emits the signal of where a shell's sessions go and whether its proxy answers (`aimux model proxy route`); a status line only reads it | The owner's HUD is his own tooling and other people have theirs. A rule kept in one HUD would be wrong in every other |
| 2026-11-26 | An admin view over the ledger is its own stage, 5b | The owner asked for it: what aimux records should be visible in aimux, not only through commands |
| 2026-11-26 | No separate launcher: sessions go through the proxy by a line in the shell's start file | The owner starts Claude Code five ways (`claude`, `clauded`, `claudeb`, `cf`, `claude-ws`). A variable every one of them inherits covers all five; a launcher would have been a sixth way, and a second command beside `aimux spawn` |
| 2026-11-26 | The Codex CLI in front of the proxy comes last, and reuses what is built | The owner's decision. Until then, anything that decides an engine or a role, or writes the ledger, takes neutral inputs and not a Messages request, so that front supplies its own reading of a request and nothing else |
| 2026-11-26 | After stage 4: profiles in `aimux spawn`, overlays on a profile, the proxy inside sandboxed sessions | The owner's order. His analysis of 3,042 sessions: 75% need only a base policy, 11% need two or more add-ons, which one `extends` chain cannot say |
| 2026-11-26 | A Codex turn refused for lack of room is told to the session as the Messages API's "prompt is too long" | The owner's session was stuck: the proxy answered a server error, which Claude Code sent again ten times. With the API's own answer it made one request and recognised it, in a test with the real client |
| 2026-11-26 | The commands for a role follow the vocabulary rule: `update` and `delete`, not `set` and `clear` | The plan named them before the rule was checked. No new exemption was made |
| 2026-11-25 | Pull requests stay small | The same change was 2,200 lines, which is what made each round slow |
| 2026-11-27 | No subagent role is set; routing per call moves to the proxy (stage 6) | The owner's own week: 85% of subagents are `general-purpose`, and 92% of those research or investigate, which is not the work `gpt-6.2-sol` has evidence for ([evidence](../specs/2026-11-27-helper-work-evidence.md)). A default would be blunt, and a model named per subagent type reaches a few runs a week |
| 2026-11-27 | Auto-compact is on in the owner's Claude Code, with a save to the project context before every compaction | The proxy now reports a Codex conversation's real size, so a long session reaches a true limit; with auto-compact it continues instead of stopping. This is Claude Code's setting, not aimux's |
| 2026-11-27 | One MCP proxy; how much a caller is trusted is a feature of it (5d) | The MCP proxy and the tool gateway are two doors onto the same servers and felt disjoint to the owner. It must keep working for every caller, Wingman included |
| 2026-11-28 | A named model is answered by that model or refused; only the name `auto` lets the proxy choose (stage 6) | The owner picked Fable, then Opus, in `/model` in a shell that carried only the proxy key. Codex answered 258 main-conversation calls under those names over two days, the transcript and the HUD said Claude, and the session never compacted because Claude Code assumed a 1M window. The ledger had the truth; nothing he looks at showed it |
| 2026-11-28 | Evidence for `auto`: `gpt-6.2-sol` is poor at building slides | The owner's own judgment of that session's output; a first entry for the catalog of what each model should not be given |
| 2026-11-28 | A sandbox's trace is read from the sandbox through the gateway, not sent by it | The owner's sandboxes were never given telemetry settings and a cluster cannot call back to his machine; their transcripts are inside them, and the gateway reaches both local and cluster sandboxes |
| 2026-11-28 | One telemetry receiver per machine: the collector; the TUI and dashboard read from it | A TUI's own receiver on the same port took events the collector, and the ledger, then never saw |
| 2026-11-28 | The session view on a clock is a waterfall, one turn at a time by default | A list hides what ran together and where the time went; an hour between turns would flatten every bar |
| 2026-11-28 | The command is `aimux findings`, not insights | `internal/insight` already means the dashboard's model-written insights |
| 2026-11-28 | The per-agent view of a session is `aimux timeline --by agent`, not `aimux profile` | `aimux profile` already manages launch profiles; `--by` is how `aimux cost` chooses a grouping |
| 2026-11-28 | A subagent with no stated parent is shown under `root`, marked as assumed | Claude Code names a parent only when it is another subagent; the ledger line is left as it was seen |
| 2026-11-28 | The model-call meter stays on the files for now; the new reports read the index | Its report lists gap ranges, which the index holds as a count |
| 2026-11-27 | Profiles (4d) parked; stage 5 comes next | 4d is not on the way to the proxy choosing the model, which needs tool calls in the ledger. 4d also turned out to overlap two other sessions, to rest on a test whose sandbox half was never run, and to need a decision on letting a sandbox reach the machine |
| 2026-11-28 | Profiles (4d) resumed in three phases: host profiles first, then sandboxed sessions through the proxy, add-ons last | The owner asked for one way to start a session everywhere. A second opinion (Codex) changed two parts of the first draft: a sandbox reaches the proxy through a listener of its own that takes only the messages endpoint under a lease tied to the session, never the owner's listener; and add-ons do not replace the rule that a child only narrows, they compose under a ceiling the owner approved. On the host a profile is the harness's own flags and nothing else, so limits only a sandbox holds are said at launch, never implied |
| 2026-11-29 | A profile is harness-neutral unless it pins one; `coding` and `base` lose their pin | The owner wants everything in aimux designed for more than one harness. A profile says what a session may do and the harness is which agent runs it. In a sandbox the walls are OpenShell's and hold for any agent, so a harness there supplies only packaging (image, binary, credential, command); on the host the walls are the agent's own flags, so each harness says what it can honour and is refused for what it cannot. `page` and the sandbox profiles keep a Claude Code pin until their engines take a second harness. The digests of `coding` and `base` changed |
| 2026-11-29 | Permission modes are one vocabulary, mapped by each harness; a sweep of the Codex path comes after the initial roadmap | `--mode` and `default_mode` carried Claude Code's words to every agent: Codex ignored the ones it did not know and so started with no sandbox flag, and its `full-auto` passed a flag Codex no longer has. Each harness now says what a mode is for it, checked against its real CLI, and a launch refuses a mode the harness lacks. `default_mode` in the config was read and dropped since it was added; it is honoured now, except for a session started from a profile that starts clean. The owner's rule for the rest of the Codex debt: fix what is found on the way, and sweep the Codex path once the initial roadmap is done (clean start, session id at start, a built-in profile, the launcher's model list, `aimux resume` for Codex) |
| 2026-11-27 | The owner's `clauded` shortcut stays as it is; starting from a profile is a second, optional way | The alias is harmless, and routing it through aimux would put aimux in the way of starting his everyday session |
| 2026-11-27 | Superseded the next day: tool calls were to reach the ledger from Claude Code's telemetry, not from a reporting hook | Telemetry matched the transcript and the hooks, at no cost per call. Further evidence then showed it loses calls in any collector outage, however short |
| 2026-11-27 | The collector becomes a part of aimux: in the parts list, the config and `aimux setup`, under the label `com.aimux.collector` | The ledger now depends on it, and nothing in aimux's settings said it should run |
| 2026-11-27 | The trace and the ledger are both kept | The trace holds everything, content included, in memory, as the harness reports it. The ledger holds no content, is on disk, and is the only record of what aimux itself did (which engine answered, a switch, a limit). The trace feeds the ledger |
| 2026-11-28 | The model proxy is the record of tool calls; telemetry only adds to it (a change from the design, which had a hook report them) | Four evidence runs: transcript, hooks, telemetry and the traffic through the proxy showed the same tool calls. The proxy already writes the model-call lines, loses nothing a session did not lose itself, ties a tool call to the model call that asked for it, and is the only source with a run's history in hand when it would choose a model |
| 2026-11-28 | Identity lives on session and agent lines; call lines carry ids only. A session is the parent of an agent tree, the main conversation being the agent `root` | Everything is tied to a session and an agent; more harnesses, sandboxed sessions and later agent identity then add facts to a session or an agent without changing a call line |
| 2026-11-28 | Every line says how it was learned: seen (aimux carried it), reported (the harness said so), verified (a supervisor outside the agent recorded it) | From OpenShell's rule that what an agent says of itself is a claim; it matters most for sandboxes, and costs nothing to record from the start |
| 2026-11-28 | An index beside the ledger's files, built from them and rebuildable, is the one place readers ask | Reading the files from the start on every read does not hold past a few months, and the owner wants profiles and charts to be cheap and in one place |
| 2026-12-02 | A sandbox's Claude Code keeps its own login, passed through the entrance untouched; aimux never adds or swaps a login. This replaces "the sandbox holds no credential" in the line below | Anthropic's terms allow a subscription login only in Claude Code itself; the Codex review found the first build added the owner's login on the host |
| 2026-12-02 | Sandboxes reach a model only through the model proxy's sandbox entrance; their direct egress and in-sandbox credential are dropped | The owner agreed after step 0's design; the ledger is complete by construction and a sandbox holds only a lease |
| 2026-12-01 | Stage 0 no longer waits on a promote: `aimux upgrade` replaced the promote script for the services, and the deliberate rollback it shows covers the same risk | The owner agreed when the live rollback check ran |
| 2026-12-01 | A budget is a setting of any engine, in money or tokens, per day, week or month; at its limit it warns by default and refuses when the owner says so ([spec](../specs/2026-12-01-engine-budgets.md)). A Vertex engine is the first to use one ([spec](../specs/2026-12-01-vertex-engine.md)). Both wait on a Codex review before a plan | A per-call backend can spend a month in a day (one heavy day measured at about $224 at Opus 5.5 prices). aimux is open source, so nothing about one person's budget or employer goes in the code; the owner chose warn as the default |

## Paused or parked

| Item | Where it lives | Resumes when |
|---|---|---|
| Budgets per engine, and a Vertex engine | [Budgets spec](../specs/2026-12-01-engine-budgets.md), [Vertex spec](../specs/2026-12-01-vertex-engine.md), drafted 2026-12-01; a Codex review brief was written but not run (Codex's quota was out) | The owner picks it up; first the Codex review, then the Vertex replay check. Budgets belong to stage 6 |
| Evals | The eval session's design, research wiki, `wiki/agentic-evals/my-eval-loop/aimux-eval-engine-design.md` | Stage 1 is done and the owner says so; the two documents are then reconciled |
| Policy from sessions | A profiler and a draft sandbox policy; a safety copy in the research repo under `raw/session-to-policy-scratch/` | The owner says what it should become |
| Switching a session to another harness (`handoff`) | Governance spec, section 6 | Same-harness switching (stages 3 and 4) shows the need |
| A supervising daemon | Product-shape draft, "The daemon, if it is built" | Schedules or a second platform make the need concrete |
| `aimux upgrade` fetching a release for a binary install | Product-shape draft, step 8 | Someone installs without Homebrew |
| The proxy shrinks old turns itself when it rebuilds a Codex conversation | Not designed. Today a rebuild fits because Claude Code is told the real size and window and compacts in time; the size is an estimate (characters divided by four) | A rebuild overflows on a session started after build 326, or the owner asks for it. The five overflow calls seen on 2026-11-27 were all the one session from before the fix |
| Profiles (4d): `aimux spawn --profile`, add-ons on a profile, sandboxed sessions through the model proxy | What was learned on 2026-11-27, for whoever resumes it. `aimux spawn` takes no profile, though the docs describe one. A profile that runs on the host has no engine. Sandboxed profiles start only through `aimux remote serve`. A sandbox's model calls leave through an OpenShell provider straight to Anthropic, so they are not in the ledger; the model proxy listens on 127.0.0.1 only, and a sandbox reaches port 7390 and nothing else on the machine. A profile extends one parent and may only narrow, while the owner's sessions need a small base and add-ons that stack (75% the base alone, 14% one add-on, 11% two or more, from the session-to-policy analysis), so add-ons are new work. The sandbox half of the passthrough test (`2026-11-24-passthrough-spike-results.md`) was never run. The Wingman session has nothing in flux there and asks that any path from a sandbox to the machine be per profile, opt-in and guarded per turn | The owner asks for it. The host part (a profile that runs on his machine, an explicit setting for permission prompts, the profile's name in the ledger) depends on nothing else and can go first |

## Not yet verified, and where it gets tested

1. The Claude login through a local address from inside a sandbox (0a, Wingman session).
2. Whether an MCP request carries the harness's call id to the MCP proxy and the tool gateway (slice 4; not looked at in stage 1).
13. What the requests under a Claude model name are that Claude Code sent in one captured run (16 of 27) and in none of three later ones, and whether their metadata names their session. The ledger records the model asked for and the session on every line, so a day of real use will show them (stage 1, task 5). A likely source, seen on 2026-11-25 and not confirmed as the cause: a child session started when a session ends inherits the proxy address and asks for its own default Claude model (`../specs/2026-11-25-second-engine-evidence.md`).
16. Why a prompt that writes to the cache took about 0.3 s longer through the proxy than direct in six real turns each way, when no step in the proxy accounts for it and fully cached prompts showed no gap. Twenty turns each way would settle whether it is noise (stage 3, task 5).
17. What starts a `claude-sonnet-5-5` session of about 66,000 input tokens each time a session ends on the owner's machine, seen in every captured run. The ledger shows it once sessions go through the proxy; it is the owner's to look at.
15. What an interactive session does that a non-interactive one did not show: whether `/model codex:<name>` is accepted, whether a model change keeps the path prefix and the session id, and whether renewing the login or anything else calls a path besides `HEAD /api/hello` and `POST /v1/messages` (stage 3, task 5, the owner).
14. That a hook counting prompts in the transcript reaches the model proxy's turn number (slice 3). The rule is in `../specs/2026-11-25-turn-identity.md`.
3. That Codex hooks receive a call id the model proxy also sees (slice 3).
4. The cost of the reporting hook per tool call (slice 3).
5. A transcript written under Codex, continued on Anthropic (8a). Seen once on 2026-11-25, on a spare port: a session's third turn ran on Anthropic after a Codex turn and recalled a word from the first. Not yet seen: a long session, or one with tool calls made under Codex.
6. Whether a held Codex conversation can be given turns another engine produced (8e).
7. That Anthropic's prompt cache still matches after turns spent on another engine (8e).
8. Quality of each model inside this harness, per role (stage 4 onward; eval cases are the source).
9. That the fix in [#131](https://github.com/zanetworker/aimux/pull/131) removes the failures on new conversations: check `aimux model proxy stats` after a day of use.
10. Why the first answer after a restart of the stable proxy took 28 to 50 seconds on 2026-11-24. Measured alone, Codex starts in 2 to 4 seconds and a first answer begins 3 seconds later. The step timings come with the ledger's model-call lines (stage 1).
11. A rollback by `aimux upgrade` on a live job. The upgrade itself worked on all three on 2026-11-25 (model proxy and collector 194 to 211 with build 194 kept as `aimux.prev`; MCP proxy 194 to 213), nothing left aside. A rollback has only been seen on a job of the test's own (`TestUpgradeLive_AgainstLaunchd`, build tag `launchdlive`).
12. Whether the collector answers within 20 seconds of a restart under launchd.

## Waiting on the owner

1. Stage 3's close (task 5 of its plan), in this order:
   - Start a dev proxy with both engines (`aimux model proxy serve --port 7386 --anthropic`), and in another shell run `lines="$(aimux model proxy env --port 7386)" && eval "$lines"`, then `claude`.
   - In that session: a prompt with a tool call on a Claude model; `/model` to a `codex:` model and a prompt that refers to the first; `/model` back and a prompt that refers to both. Expected: three answers that recall what came before, `aimux cost --session <id>` showing both engines, two `switch` lines in the ledger.
   - Stop the dev proxy and send a prompt, to see what a dead proxy looks like; `eval "$(aimux model proxy env --off)"` returns the shell to going direct.
   - Either accept the latency figures in the evidence note or ask for the plan's twenty-turn measure.
   - Then add `--anthropic` to the stable proxy's job and run `aimux upgrade model-proxy`.
2. Whether evals resume right after stage 1 for the parts that need only the turn id.
3. Whether the hook may ever refuse a tool call. Slice 3 is report-only whatever the answer.
4. Answered on 2026-11-26, no longer waiting: there is a source for Claude's remaining allowance. Every answer from Anthropic on the owner's login carries it in its headers (`../specs/2026-11-26-roles-and-limits-evidence.md`), so a choice at the start of a session on the allowance left needs no extra call. Stage 4 reads and shows it.
5. What "session-to-policy" should become.
6. Whether the Wingman writer's citation sentence should move so its prompt caches as well as the planner's.
7. The open decisions at the end of the product-shape draft.

## Who builds what

- The designs stay in their files. Other sessions send corrections to the session that owns them.
- This programme: the ledger, the shared base, `aimux status`, `aimux upgrade`, the parts, engines and routing.
- Wingman's model-backend work is folded in here. Files both would change are listed in the governance spec under "Who builds what".
- Evals, when resumed: the eval session.

## How a slice is run

- A written plan first, with tests named.
- Well-specified tasks to Codex (Sol) or an Opus subagent. Sol through `codex exec` cannot open ports or write outside its folder, so tests that start a server are run outside it.
- The pre-push review stays in the loop. It caught every serious problem on the first slice, including a key sent to an unknown listener.
- The real command is run against the real services before a pull request, and a source-blind behaviour check for anything a user sees.
- Three numbers per task for the model catalog: correct on the first pass, time taken, and what the review changed.

## Done

| When | What |
|---|---|
| 2026-11-24 | [#129](https://github.com/zanetworker/aimux/pull/129) ledger line and counting rule |
| 2026-11-24 | [#130](https://github.com/zanetworker/aimux/pull/130) `aimux status`, keyless `/healthz` on the model proxy, `/health` on the collector |
| 2026-11-24 | [#131](https://github.com/zanetworker/aimux/pull/131) each lifecycle step gets its own clock; a timeout is recorded as `timeout` |
| 2026-11-24 | Design, first-slice plan and passthrough results committed; promoted to build 194 |
| 2026-11-25 | [#132](https://github.com/zanetworker/aimux/pull/132) this page as the programme's tracker, and the product-shape draft |
| 2026-11-25 | [#133](https://github.com/zanetworker/aimux/pull/133) the proxy starts Codex when it starts; the promote's last check retries once |
| 2026-11-25 | [#134](https://github.com/zanetworker/aimux/pull/134), [#136](https://github.com/zanetworker/aimux/pull/136) `aimux upgrade`; the model proxy, the MCP proxy and the collector run from their own copies on the owner's machine |
| 2026-11-25 | [#135](https://github.com/zanetworker/aimux/pull/135) both flaky tests; one was a real fault in how a fast-exiting MCP server's stderr was read |
