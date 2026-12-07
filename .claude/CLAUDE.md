# aimux -- Project Guide for Claude

## Git Policy

NEVER commit or push code without explicit user approval. Always ask before running `git commit` or `git push`. Show what will be committed (files, summary) and wait for confirmation.

## Coding Discipline

Always invoke the `development-tools:crafted-code` skill before writing the first line of any new feature, bug fix, refactor, or code review. Follow all nine principles in order.

Separation of concerns is non-negotiable: core packages (everything under `internal/` except `tui/`) MUST NOT import `bubbletea`, `lipgloss`, or anything from `tui/`. Business logic belongs in core packages; `tui/` is a thin adapter layer for rendering and key handling only. When in doubt, ask: "does this function reference `tea.Model`, `tea.Cmd`, or `lipgloss`?" If no, it belongs in a core package.

## Frontend Parity

aimux has three frontends: TUI, web dashboard, CLI. **Every user-visible feature MUST be reachable from all three, or the gap must be explicitly recorded in the parity tech-debt table.**

**Before implementing any feature that lives in a frontend:**
1. Read `.claude/skills/frontend-parity.md` — name the shared controller function first
2. Implement in `internal/controller/` with zero frontend imports
3. Wire TUI (keypress → controller call)
4. Wire web (HTTP handler → same controller call)
5. Update `smoke_test.go` with the new endpoint

**Before committing any change to `internal/frontend/`:**
- Use the `frontend-parity` skill to run the parity audit
- If only one frontend changed, either fix the other or add `# parity: N/A` to the commit message explaining why

Skipping the controller layer and writing business logic directly in `handlers.go` or `app.go` is a parity violation: it means the feature can never be ported without rewriting.

## Code Reuse vs New Dependencies

**Before adding any package to go.mod:**
- Check if an existing dependency covers the use case (`go.mod` lists them)
- Check if a core package already implements it (`internal/controller/`, `internal/otel/`, etc.)

**Before writing a new function in a frontend file:**
- Use the `code-reuse` skill to check if the function belongs in `internal/controller/`
- A handler method > 30 lines is a signal to extract a controller function

The pre-commit hook `layer-discipline` enforces the hard constraint (no TUI imports in core). The `frontend-parity-hint` hook reminds you when only one frontend changes.

## Pre-Commit Checklist

Before committing or pushing ANY code:
1. Run `go build ./...` -- must compile with zero errors
2. Run `go vet ./...` -- must pass with zero issues
3. Run `make test` -- ALL packages must pass
4. Check for missing tests: every new method, function, or behavior MUST have tests
5. When fixing something for one provider, verify the same fix applies to all three (Claude, Codex, Gemini)

Never push code that hasn't been built and tested. Never claim work is done without running the test suite.

6. Update documentation: every new feature, config option, keybinding, API endpoint, or UX change MUST include updates to the relevant docs-site page(s) in `docs-site/src/content/docs/`. If a new guide page is needed, add it to the sidebar in `astro.config.mjs`. Rebuild with `cd docs-site && npm run build` to verify.

## Three-Tier Testing Policy

Every change must pass all applicable tiers before merge:

**Tier 1: Unit tests** (`go test ./...`, always)
- Every function/method has tests (happy path, error path, boundary)
- Controller functions tested independently of TUI/web
- Build tags separate integration tests (`//go:build integration`)

**Tier 2: E2E CLI tests** (`go test -tags e2e ./internal/e2e/`, on feature changes)
- Binary compiled and run as subprocess
- Tests every CLI command with `--json` output validation
- Catches: flag parsing, cobra registration, output format bugs

**Tier 3: API smoke tests** (`go test ./internal/frontend/web/ -run Smoke`, on API changes)
- Boots real Server, hits every endpoint, validates status + JSON
- Every new API endpoint MUST have a corresponding handler test AND a smoke test entry
- Catches: route registration, handler wiring, response format

**TUI screens** (`go test ./internal/frontend/tui/ -run TestScreen`, on TUI changes)
- `harness_test.go` builds the app through `newApp` (what `NewApp` builds, from a temp home, without its side effects), sends refreshes and keys, compares the screen (clipped as Bubble Tea's renderer clips it) with `testdata/screens/*.golden`; `-update` rewrites them
- A new view or a changed layout gets a golden screen named `<view>-<state>-<W>x<H>` (`TestScreens_EveryViewHasAGoldenScreen` enforces one per view); a refresh that changes nothing must draw the same screen (`TestScreen_SameRefreshSameScreen`)
- Where a test goes (controller, view, harness, screen, e2e): the table in CONTRIBUTING.md "Where a test goes"; app behaviour across refreshes and keys uses `newHarness`, an `App{...}` literal only for one method over a few fields
- The package's `TestMain` gives every test a temp `HOME`: never read or write the owner's `~/.aimux` or `~/.claude` from a TUI test
- The real binary's TUI: `test/e2e/discovery/tuicheck` drives it in a tmux pane in the e2e container (stand-in agents, seeded sessions); a step is keys plus text that must appear or be gone. Use it for what the harness cannot reach: the split view's embedded terminal, startup, quitting

**Endpoint coverage rule:** Before merging any PR that adds or modifies a web API endpoint:
1. Add a handler test in `handlers_test.go` (tests the handler logic)
2. Add the endpoint to the smoke test in `smoke_test.go` (tests the wiring)
3. Run the full smoke test to verify all endpoints still respond

**Benchmark baseline:** Performance-sensitive code (fade colors, discovery, trace parsing) has
benchmarks in `*_bench_test.go`. Run `go test -bench=. -benchmem` before and after changes to
detect regressions.

## Refactoring Rule: Tests Travel With the Code

When moving logic from one package to another (e.g., extracting from `tui/app.go` to `controller/`):
1. The destination package MUST have tests covering the moved logic before the refactor is complete
2. If the source had tests, they move or are rewritten for the new package
3. If the source had NO tests, write them now — refactoring without tests is how regressions happen
4. Run `go test ./...` after every move to confirm nothing broke
5. The controller package (`internal/controller/`) is UI-agnostic — its tests must NOT import `bubbletea` or `lipgloss`

## What This Is

aimux is a Go TUI tool that provides a TUI dashboard for managing multiple AI coding agent sessions. It discovers running agents (Claude, Codex, Gemini), displays their status, lets you zoom into live sessions, view conversation traces, annotate agent behavior, and export traces via OTEL. Single binary, provider-extensible.

## Project Structure

```
cmd/aimux/main.go           # CLI entry point
internal/
  agent/agent.go                # Agent struct, Status enum, SourceType
  config/config.go              # Config struct, YAML loading (~/.aimux/config.yaml)
  cost/tracker.go               # Per-model pricing, cost estimation
  discovery/
    orchestrator.go             # Multi-provider discovery, unique suffix assignment
    process.go                  # Process scanning, subagent filtering (ancestor chain)
    session.go                  # Session file discovery, JSONL parsing
    tmux.go                     # Tmux session listing, matching
    registry.go                 # Claude Code's session registry (~/.claude/sessions/<pid>.json): ReadClaudeRegistry and ReadClaudeRegistryStrict over one read (readClaudeRegistry: every decodable entry plus the first failure), IsLiveHolder (pid alive, start time within 2 s)
    live.go                     # LiveCache: harness.LiveSessions for Claude Code, Holders(List) and Holders(Strict) from one read (the table on harness.Mode): registry holders by IsLiveHolder's rule, and for Strict an unreadable registry is an error and a live `claude` process naming the session on its command line (no live entry of its own) holds it too; 1 s TTL (LiveTTL), single-flight, one batched `ps -o pid=,lstart=` per read; the `ps -axo pid=,args=` scan (CommandLines, injectable) runs only for Strict; a Strict read is never served from the cache (it takes only a read begun after the call, so callers arriving together share one, and the router always sees a terminal opened a moment ago), while its result serves List for the TTL; a read is stamped when it starts; remote serve creates one and every open-session reader (LocalIndex, queue, terminal input, waiting, LastFocus, LayoutReader) and the router share it, so open/closed and the registry busy status may be up to 1 s old; the send path's safety does not depend on that for terminal input (terminput's locate re-checks the tty, foreground pid and command fresh before typing, Enter and every key); `aimux chat` makes its own with TTL 0; `Registry()` is the raw entries of the same cached read: provider.Claude keeps one LiveCache per ttl (`LiveSessions`) and its discovery reads the registry through the LiveTTL one, so a TUI or dashboard refresh (discover, then the state service's holders) reads the registry and runs ps once
  evaluation/                   # Annotation persistence, JSONL export
  jump/                         # Session resumption (tmux split, iTerm2)
  otel/
    receiver.go                 # OTLP/HTTP receiver (port 4318)
    store.go                    # Span data model + in-memory store
    converter.go                # OTEL span -> trace.Turn bridge
    exporter.go                 # trace.Turn -> OTLP/HTTP export
  provider/
    provider.go                 # Provider interface (10 methods)
    registry.go                 # Registry: the one place providers are built (NewRegistry(home, cfg)); Local() is Claude then Codex whatever the config (CLI, web dashboard, orchestrator), Enabled() adds K8s when active and keeps cfg.IsProviderEnabled ones (TUI), ByName(name); Claude's paths come from home; TestNoProviderConstructionOutsideRegistry fails on a provider struct literal or New constructor outside internal/provider (tests excepted)
    claude.go                   # Claude: full discovery, PTY embed, JSONL parsing
    codex.go                    # Codex: full discovery, tmux mirror, JSONL parsing
    gemini.go                   # Gemini: full discovery, tmux mirror, JSON parsing
    helpers.go                  # Shared: process tree grouping, start time, CWD extraction
    claude_store.go             # Claude's harness.SessionStore: SessionFile (under ProjectsDir, default ~/.claude/projects), SessionCwd (history.SessionCwd: the first recorded cwd, the session list's line, read only up to it), Fingerprint (size and mtime); the router and the chat manager read transcripts through it; also catalog.Store's Sessions (history.Discover over ProjectsDir) and ParseTail (ParseTraceTail)
    (RecentDirs vs catalog Projects (remoteapi LocalIndex.Projects): kept, they differ. RecentDirs decodes ~/.claude/projects dir keys with no filters; Projects uses recorded cwd, drops automated and subagent sessions unless created here, stats the dir and reads every registered provider's Sessions. Not duplicates.)
  spawn/spawn.go                # Launch agents into tmux/iTerm
  team/reader.go                # Team config reading
  gitinfo/                      # The one place git is asked about a folder: Top (top-level and common dir in one rev-parse, remembered 60 s per folder), Origin, Branch; folders and gitremote both read through it
  Session titles, one rule: `history.ShownTitle` (the owner's `.meta.json` title (`TitleBy` "owner"), then Claude Code's `/rename` (`CustomTitle`, custom-title entries), then the namer's `.meta.json` title, then Claude Code's ai-title, then the first message); `history.ShownTitleForFile`/`ShownTitleForFileMeta` are the same for a live agent's file path (appended lines only, streamed, 512-file cache warmed by `WarmTitles` in the TUI agent refresh); `history.DisplayTitle` is the list form for the remote API (first message labelled and cut at 80 bytes). TUI (rows, sort, filter, delete, cleanup, launcher, preview), CLI table and fallback picker (`internal/sessions`), dashboard (`shownTitle` on `/api/history`, the agents stream cut at 120 bytes) and remote search hits call these; the React app never picks a title; the search index stores `history.ShownTitle` (history's first prompt via `FirstPromptReader`) and re-reads a session when its `.meta.json` mtime changes (`sessions.meta_mtime`). Never add another Title-or-FirstPrompt rule.
  gitremote/
    gitremote.go                # WebURL (git remote to web address, no credentials; ssh becomes https, http(s) keeps scheme and port), Lookup (origin + branch + repo root of a folder, 2 s git timeout, 60 s cache swept of expired entries on write); feeds SessionDetail.repo
  catalog/                      # The session catalog, read by the remote API and the MCP session tools: Catalog over Providers ([]catalog.Provider: a Store, which is harness.SessionStore plus Name, Sessions and ParseTail, and the provider's harness.LiveSessions; ProvidersOf picks them from the registry's providers by capability); Scan (cached for Lookup; Cache shares it; Refresh rereads one session through the store's optional Rereader, history.Reread for Claude, and updates that cache entry, used by MCP get_session), List(history.VisibleOpts) plus the Created exception (CreatedStore, ~/.aimux/remote-created.json: sessions aimux started are listed though automated, and a running one without a file yet), Get, Projects, ListableIDs (the search scope), Searchable, live state (Open, State/StateOf: busy through BusyReader, open_in_terminal, idle; Working; TerminalPID(s), RegistryStatus); Entry.Title is history.DisplayTitle; records a store gives for another provider are dropped, a session belongs to the first store with its file, open sessions merge every provider's Holders(List); NewProvider (default: the first provider's name) is the Provider of sessions created here; imports no net/http, remoteapi, remoteapp, terminput, frontend, provider, discovery or acprun (boundary_test.go), so `aimux mcp serve` gets it without the cluster clients; no harness names inside
  remoteapi/local.go            # LocalIndex: the contract-shaped layer over catalog (LocalIndex.Catalog() builds one from its fields, sharing its scan cache): Session/SessionDetail JSON, turns and step details, Record, repo lookup and terminal status in details, search hits; remoteapi.Store, Provider, CreatedStore and the State constants are the catalog's
  remoteapp/                    # Composes `aimux remote serve` (cmd/aimux/cmd/remote.go only resolves flags and config, then calls `remoteapp.New(cfg, Options).Run(ctx)`): server.go builds every service in one place (provider list, LiveCache, chat manager and router, broker, the two keyword search services, terminal input, chat queue and dispatcher, namer, folders resolver, layout reader, Last on your Mac, waiting tracker, push, device login), the background jobs as a list (`job{name, await, run}`: device login, queue events, chat queue, namer, last focus, folders, waiting alerts, reap idle runs, search refresh) and the shutdown order (HTTP drains; awaited jobs return; then the listener, queue file, audit log, terminal input log, terminal drivers and chat manager close, last opened first); `Options.Reserve` defaults to `acprun.Reservation(Home)`, the session lock `aimux chat` takes too; the startup lines (`startup.lines`, pinned by server_test.go); push.go has the push decisions (`buildPush`, `approvalHooks`, `waitingAlerts`, `runWaitingAlerts`); services.go the builders, `Providers(home)` and `AuditPath(home)`; terminal_driver_*.go the iTerm2 driver on macOS; imports net/http (the composition root) and no cmd, frontend or clients package (boundary_test.go; the phone web client comes in as `Options.Client`)
  remoteapi/devicelogin/
    store.go                    # Paired devices (~/.aimux/remote-paired-devices.json), pending code (remote-pairing.json, SHA-256 only, attempts counted), last seen (remote-paired-seen.json); every write under flock on remote-paired-devices.lock; all 0600
    codes.go                    # Pairing codes: 8 Crockford base32 characters shown XXXX-XXXX, CanonicalCode, ParseCode
    verify.go                   # Signature checks, standard library only: Secure Enclave P-256 (aimux-pair-v1 / aimux-login-v1 strings) and WebAuthn create/get
    sessions.go                 # Login sessions in memory (SHA-256 of the token), idle 1 h, absolute 12 h, Done() for streams
    handler.go                  # /v1/auth/pair, challenge, login, logout; Middleware (401 login_required) inside RequireTailnetUser; health session state
    audit.go                    # ~/.aimux/logs/remote-audit.log JSON lines (never codes, challenges, tokens, keys or text); identical failures collapse to one a minute
  harness/
    harness.go                  # Leaf package of types shared by the core and harness-specific code: Key and its constants, Option, Prompt, Screen, Match, RoomKeys, PasteText, the Composer interface (Read, BoxShows, IsAgentProcess, RefuseText, RoomKeys, ClearKeys); imports no internal package; boundary_test.go enforces the Harness Boundary imports
    live.go                     # Holder{PID, SessionID, Status}, Mode (List: the session list's rule, never fails; Strict: the router's, an unreadable registry is an error and command-line holders count; a comment table of every case), the LiveSessions interface (Holders(mode): every live holder, one per process and session) and OpenSessions (by session, leaving out the caller's own processes, the highest pid when two hold one session: the open_in_terminal rule)
    store.go                    # SessionStore interface (SessionFile, SessionCwd, Fingerprint): a harness's transcripts as continuing a session needs them
    claude/screen.go            # Parses Claude Code's screen: InputBoxEmpty, BoxHasText, WordsInBox, WorkingSeconds, ParsePrompt (none when its top rule is off the screen; fixtures in testdata/screens/, also read by terminput's tests)
    claude/cmdline.go           # CommandLineSessions: the words of a `claude` command line that may name its session (each argument, and the text after an argument's last =); LiveCache's Strict fallback
    claude/composer.go          # Composer: Claude Code's harness.Composer over screen.go (one prompt and one box parse per Read); processes claude and node; refuses a leading ! (bash mode) and, unless allowed, / (slash command); the grey-suggestion probe (space, then backspace) and the clear keys
  remoteapi/chatqueue/
    queue.go                    # Item and queue types, states (waiting, sending, answering; queue running or paused), limits (20 per session), the text rules re-checked before a send
    store.go                    # Queue per session in ~/.aimux/remote-queue.json (0600, atomic writes): add (idempotent by key), edit, move, delete, pause, resume; a restart pauses an in-flight item as "may have been sent"
    dispatch.go                 # Dispatcher: one message at a time per session, next only after the answer finished (ACP turn done; iTerm2 history turn seen plus 2 s with Claude not working, or a later turn of the owner's); fixed pause reasons
    prompt.go                   # Reads Claude Code's "while you were working" wrapper, paste tags and slash-command/bash-mode tags when matching an item to a history turn
  terminput/
    terminput.go                # Service: safety checks (enabled, registry pid, foreground is the harness's process, in-use guard on the focused pane, busy refusal, input box showing, prompt id; makeRoom presses the harness's probe and clear keys to replace a suggestion or clear a draft, or refuses it with keep_drafts, re-checking before every key), Driver/System/Sessions interfaces, error codes; every screen read, the process check, the text rule and the room keys go through its Composer (NewService: Claude Code's; NewServiceFor: another, nil panics); CheckText and CheckMessage apply Claude Code's rules
    types.go                    # Aliases of the harness types (Key, Option, Prompt, Composer), PasteText
    probe.go                    # SystemProbe: tty, foreground process group (ps), HID idle time (ioreg)
    log.go                      # Attempt log ~/.aimux/logs/terminal-input.log (0600, never the text)
    layout.go                   # LayoutReader: joins the iTerm2 windows, tabs and panes to open sessions by tty (MacPlace for the session list; 3 s cache)
    iterm2/iterm2.go            # iTerm2 driver over a persistent JXA helper (helper.js, embedded); live tests behind the iterm2 build tag
    iterm2/opener.go            # Opener: one-shot opentab.js (embedded) opens a pane for Open on Mac in aimux's own iTerm2 window (MaxPanes 10, two columns, then a new window); aimux's panes carry the session variable user.aimux=1 (and user.aimux_col, user.aimux_seq: the next pane splits the highest-seq pane of the shorter column, never relying on iTerm2's listing order) and the name "aimux · <title>", found by a scan each time, no stored id; opens serialized by a mutex; opentab.js's layout decision `plan` is unit-tested with node (opentab.test.cjs, run by TestOpentabPlan_Node); never used by the driver's helper, which never creates windows
  waiting/                      # Permission alerts for terminal sessions: markers in ~/.aimux/waiting (0700/0600, atomic; Write, Remove, Read, List), HandleHook (Claude Code hook stdin: Notification permission_prompt sets, keeping transcript_path and agent_id; PostToolUse, PostToolUseFailure (not a subagent's for a main-thread marker), UserPromptSubmit, Stop, SessionEnd clear), Install/Uninstall/Status (merge into ~/.claude/settings.json with a backup, the owner's hooks kept; only the `hooks` key is written, through `jsonedit.EditKey`, so other keys stay byte-identical; `<path> remote hooks notify || true`, either form recognised, also inside a group of the owner's; CommandBinary), Tracker (open sessions only; removes only the marker it read (`removeIfSince`: re-read, delete while Since matches); `ReadOnly` never deletes; drops a marker once its transcript is written 2 s after the prompt; a missing session's marker goes once its pid is gone or after 5 s of misses; the first Poll skips markers older than 2 min); used by `aimux remote hooks` (cmd/aimux/cmd/remote_hooks.go), remote serve (`waiting` on sessions through the state service; its push loop is `internal/remoteapp`'s `waitingAlerts`) and the TUI and dashboard (through `controller.LocalActivity`, the same rule for which markers count, but `ReadOnly`: their liveness may leave out a harness disabled there, so only remote serve's Tracker deletes markers); `Waiting` is `sessionstate.Wait`
  sessionstate/                 # What a session is doing now, one answer for the phone, TUI and dashboard: Activity (working, needs_you, idle, gone; Label: "needs you", "working", "idle"), Place (terminal, background, none); Decide(Facts) is the one precedence rule (needs_you: marker, pending approval, or a held session whose registry status is "waiting" (Claude Code writes it at a permission prompt) > working: aimux turn, registry busy, or screen working > the per-harness transcript fallback, only for a held session nothing else describes > idle: held or an aimux run > gone); Service (Of, All, Read for one Snapshot) over inputs it does not own: Holders (catalog.Open / harness.OpenSessions), Busy and Approvals (the remote Broker; AwaitingApproval), Markers (waiting.Tracker.Current), Fallback (the provider's transcript guess); names no harness, imports only internal/harness (boundary_test.go, check-layer-discipline.sh). Remote serve builds it in `remoteapp.buildStates` (API.States fills `activity`, `waiting` and the list's `working`; the list reads the snapshot first and lists through `LocalIndex.SessionsAt` / `catalog.ListWith` with its holders, so `state`, `working` and `activity` come from one read; the detail adds the terminal screen; a session held for an Open on Mac handoff reads working/background, since Broker.Busy includes holds); `controller.LocalActivity` builds it per refresh for the TUI and dashboard (registries via `provider.LiveOf`, discovered processes, markers, the agent's discovered Status as the fallback) and sets `Agent.Activity`, with Status following it; `HooksInstalled` (waiting.Status of `HooksSettings`, ~/.claude/settings.json, read at start and every 5 min) drives the muted `controller.HooksHint` in the TUI header and help and the dashboard stats bar (`hooksHint` on the agents stream); Open on Mac's handoff keeps its own state check (terminal before busy, dropped pids excluded)
  ledger/                       # The ledger (docs/ledger-identity.md): Line (schema aimux.ledger/1, gen_ai.* names per OpenTelemetry semconv 1.27.0, `http.response.status_code` for the status a failed model call was given, aimux.* for the rest; never content), Count (the rule that counts each action once), OpenWriter (one file per writer in ~/.aimux/ledger, flock so a second process is refused, numbering continued from disk, a failed write counted and never returned, a newer schema refused), ReadDir (every .jsonl, other schemas and torn lines skipped and counted); imports nothing from the repository. `internal/ledger/index` is the one place readers ask: `index-v<N>.db` (SQLite) beside the files, built from them and rebuildable at any time (`Open`, `Refresh`: each file from its last offset to its last whole line, a replaced file rebuilds everything; `Rebuild`; tables `sessions` and `agents` (the latest word), `facts` (every session and agent line, for what was true at a time), `model_calls`, `asks`, views `tool_calls` (the calls that count, by Count's rules, with `asked_by`) and `tool_reports`; `TestIndex_HoldsWhatCountHolds` pins it to `ledger.Count`; `controller.ToolMeter` reads it; the model-call meter still reads the files). A `session` line says who and where a session is and an `agent` line the same of a subagent (its parent, its kind); call lines carry ids only, and every line says how it was learned (`aimux.learned`: seen, reported, verified). The model proxy is the record: beside its model_call lines it writes a session line per session, an agent line per subagent, and one tool_call line per tool call whose result a request brought back (internal/modelproxy/toolfacts.go: `requestFacts` reads the results after the last answer in the same pass as the turn, `identity` remembers what was written so a compaction's repeat or a restart does not write it again; ids and names only, never a tool's input or result). One receiver per machine (internal/otel/replay.go): the collector keeps the requests it receives (`Receiver.KeepForReplay`, 64 MB, `GET /v1/replay?after=N` for loopback callers that present the token it writes at start to `~/.aimux/collector-replay.token` (0600), health `replay`; `/debug` shows only counts without that token, since a sandbox allowed to send telemetry arrives from this machine's own address), and the TUI and dashboard fill their own SpanStore from it with `otel.Mirror` (`Available`, `Poll`, `Run`: each kept request is run through the reader's own Receiver without listening; a restarted collector is read from its start); the TUI listens itself only when no such collector answers. The collector adds what only the harness knows (internal/otel/ledgerfacts.go: `ToolFactsLine` from a `tool_result` event, a secondary `reported` line with duration, class of failure and the harness's turn id; `AgentKindLine` from a subagent's `api_request` or `subagent_completed`; `Receiver.SetLedger`, each fact once, health `ledger_seq`, `ledger_failed`, `ledger_refused`, `ledger_off`; `aimux collect --ledger`, on by default; only the named attributes are read). A model_call line also names the tool calls its answer asked for (`aimux.asks`, read by `usageReader.note` from the answer as it passes, and from the Codex path's own tool events), and for Anthropic the upstream's request id and whether it reasoned. The model proxy writes one model_call line per request that reached an engine: Codex, or with `aimux model proxy serve --anthropic` Anthropic (`controller.LastAnswer`: the last answered call of a session's main conversation, what `aimux model proxy route --session` reports as `last`; `Route.Refused` for a key-only shell that names a model Codex would have to stand in for; `controller.ServedMismatches` and `SameModel`, internal/controller/served.go: main-conversation calls answered by another model than named, from the ledger's index; the `served` finding of `DiagnoseProxy`, a passing check that still says them for those before the running proxy started, and a failure for any since; the context window a shell is told is `CodexShellWindow`: the smaller of the picker's Codex model and the one `ANTHROPIC_MODEL` pins, not the smallest of all; a session's main conversation is never answered by another model than it named: a non-`codex:` name that reaches the Codex path with tools offered and the main role is refused, `modelNotServed`, failure `model_not_served`; side calls and subagents are still answered, and every Codex answer names `codex:<model>`, not the name asked for; internal/modelproxy/engines.go: `readCredentials` (the proxy key as x-api-key, a Bearer token or the path prefix `/k/<key>`; the caller's own login in Authorization) and `chooseEngine` by model name and credentials, never the prompt; anthropic.go forwards to one fixed upstream unchanged with the proxy key removed; usagereader.go reads the token figures as the answer passes, gzip included; a failed answer's first 16 KB (a gzip copy decoded, `decodedPrefix`) is read token by token by upstreamerror.go `upstreamErrorFacts` for the error's type (published types only, `errorKinds`) and the request field it names (the API's own names and numbers only, `schemaWords`, `schemaPath`), `upstream_type` and `upstream_at` in the request history and doctor's `calls` line, never the message), a Vertex engine from `--vertex name=project/location` (vertex.go: Claude on Google Vertex AI, a named upstream whose request is built for Vertex: the model into the path of the project and location, `anthropic_version` into the body, the Mac's Google application-default token as the only credential (`VertexLogin`; `cmd` `googleLogin`: looked up on first use; a request waits at most 20 s or until it ends, and a slow login is `modelproxy.ErrVertexLoginSlow`, a 504 to try again; a lookup stuck past 20 s or of a forgotten login is replaced, never more than two running; Google's HTTP calls with the same timeout; `Forget(refused)` drops the login only when Vertex refused the token it holds, so a new login is picked up without a restart and a late refusal of an older token forgets nothing; a 403 for a model on a token Vertex answered other models with and never that one (`vertexTarget.modelRefused` over `served`, per token and model for the last `vertexTokensKept` tokens) is the model's: the login is kept and the session told to enable the model in Model Garden (`vertexTarget.refusal`, which words a 401 as the login's and any other 403 as either, and drops the login for those); doctor's Vertex lines (`VertexHealth` on the keyed `/health`, `vertexHealth`: each Vertex engine's project, location and login `ok`, `failed` or `slow`, 3 s for all logins together, never a model call or the token; `controller.VertexFact`, `vertexFindings` (`vertex-<name>`: a failed login still says when it last answered), `EnginesLastAnswered(dir, writer, since)`: only the asked proxy's ledger writer since it started, since an engine name may mean another project after a restart; the `shell` finding warns on any `CLAUDE_CODE_USE_VERTEX` value, as `RouteOf` reads it); one payer per session (payers.go: `sessionsVertex` and `payerCallOf`, called from `serveNamedUpstream` for `/v1/messages` only, over the model, metadata and tools read in its one unmarshal; a main call is the main conversation offering tools, so a title is side work; `payers` keeps a session's Vertex engine and validated model id, noted once a main call passes the checks and forgotten when one goes elsewhere, in memory only and never from the ledger, since a restart cannot tell an engine name still means the same project; a lookup refreshes recency): a side call or subagent naming a plain `claude-` id in a session on a Vertex engine goes to that engine, a Haiku taking the session's own model and a dated pin written `<model>@<date>`, refused without the proxy key; the main conversation, `codex:` or other engines' names and any call through the sandbox entrance are never moved or noted; a `vertex:` model takes the window reported for its own route, else the same Claude model's of the same release (`ModelSources.ClaudeEngines`, `sameClaudeRelease`, `WindowFromSameClaudeModel`), and the model list counts an engine on only when the running proxy serves it as the kind and target the file says (`readModels` over `proxyLiveness` and `sameKindEngines`), so the picker never offers a route the proxy would send elsewhere); a refused `anthropic-beta` value is read from Vertex's 400, the request sent again once without it and left out from then on; `count_tokens` answered here; the proxy key required; `type: vertex` with `project` and `location` in the settings becomes the flag; health's `engine_types` beside `engines`, read through `cmd.sameKindEngines` by `aimux engine list` and `aimux model proxy env`, so a name the file has given to another kind of engine is not taken for the running one), a named upstream from `--messages-upstream name=address` (upstreams.go: a model named `<name>:<model>` with the proxy key goes there with the key from the secret-store entry `<name>-key`, the prefix removed from the body and none of the caller's credentials; `--messages-upstream-key name=<reference>` says where else the key is kept, as a `secretref.Ref` in JSON, never the key; a model named with a prefix that is neither `codex` nor an upstream that is on is refused with a 400, whatever is configured, and so is a plain name with a slash (`rits/x`) bound for Anthropic, `slashModel`; with the proxy key alone it stays Codex's), plus a `switch` line when a session's main conversation changes engine; `aimux model proxy env [--off]` (cmd/aimux/cmd/model_proxy_env.go over `modelproxy.SessionEnv`) prints the shell lines that point a shell's Claude Code sessions at the proxy for both engines (with a Codex entry for their `/model` picker, `SessionEnvPicker` through `ANTHROPIC_CUSTOM_MODEL_OPTION`, unless the shell has a picker entry of its own; and, when the config file sets the subagent role, `CLAUDE_CODE_SUBAGENT_MODEL` through `SessionEnvRoles`, left out for `AIMUX_ROLES=off`, a value of the owner's own, or an engine the running proxy lacks), and `--codex [model]` (`SessionEnvCodex`) for Codex alone with the key as the API key and the model pinned; either form first has the listener prove it holds the key (`CheckProxyIdentity`, and `CheckSessionProxy` when the Anthropic engine is needed); `--off` unsets the base URL, and the API key or the model only when they are the proxy's; `aimux model proxy route [--model <model>]` (cmd/aimux/cmd/model_proxy_route.go over `modelproxy.RouteOf`, internal/modelproxy/route.go) is the signal a status line reads: where this shell's sessions go (direct, through the proxy, another gateway), the engine for the model named, and the proxy's keyless health answer, in one line or `--json`; it never holds the key the base URL may carry, and exits 1 when the proxy the shell points at does not answer or has that engine off; conversationsize.go keeps a Codex session's context meter honest: a Codex answer carries the size of the conversation the request holds when that is clearly larger than the copy Codex reports (`conversationTokens`, `shownUsage`; the ledger keeps Codex's own figures), and `aimux model proxy env` sets `CLAUDE_CODE_MAX_CONTEXT_TOKENS` to the Codex model's real window from `~/.codex/models_cache.json` (`CodexContextWindow`, `SessionEnvWindow`); allowance.go reads the plan's allowance from each forwarded answer's `anthropic-ratelimit-unified-*` headers (`allowanceOf`: the plan's word, the window that binds, the share used, when it starts again), keeps the latest per engine in memory for the keyed `/health` (`Health.Allowance`, a `Claude allowance` row in `aimux model proxy status`) and names the limit a failed call met (`limitKind`: `short` or `plan`, `aimux.limit` on the ledger line); with `--on-limit report` (`on_limit: report` in the settings, carried into the job by `ProxyArgs` and jobfile.go) a plan limit also gets `aimux.on_limit`, what a fallback would have done (`onLimitReport`: a report only, the answer is never changed); `/healthz` lists `engines` (internal/modelproxy/ledgerline.go, after the response; turns.go numbers a session's turns by the rule in docs/superpowers/specs/2026-11-25-turn-identity.md and is seeded from the file at start); health reports ledger_seq, ledger_failed, ledger_off; the sandbox entrance (internal/modelproxy/entrance.go, lease.go, lease_control.go; `--sandbox-entrance` on serve, wired in cmd/aimux/cmd/model_proxy_entrance.go): a second listener (7387) taking only a session's lease in one `X-Aimux-Lease` header (never the address, which OpenShell logs; removed before forwarding; 60 s leases, a 30 s restart window answering 503), put on ~/.aimux/model-proxy.sock (`toolgateway.ListenOwnSocket`), identity (session, place sandbox, sandbox, profile) from the lease through `leaseOf` in `callFactsOfMessages`; it never adds or swaps a login (Claude Code sends its own; the proxy key only for codex: models)
  parts/                        # The one list of what aimux is made of: Services (id, name, launchd label, default port, start arguments, whether aimux manages its job, the command that updates it) and Parts (what an owner turns on: id, name, a line for the setup menu, the services behind it); the collector is a part (`collector`, setting `enabled` only) over the service of the same id, whose launchd label is `com.aimux.collector` (it was `com.azaalouk.aimux-collect`: `Service.FormerLabels`; a job still under that name is upgraded where it is, shown in `aimux status` with the fix, and moved by `aimux setup --apply` through `controller.MoveJob`, which puts the old job back when the moved one does not answer); `aimux status` and `aimux upgrade` read it (TestStatusAndUpgradeReadTheRegistry fails on a launchd label written out in either); doctor and the installers still keep their own; settings.go reads the `parts:` section of `~/.aimux/config.yaml` (`Load`, `Parse`, `Validate`: which parts are on, the inference proxy's port, the APIs it serves and its engines by name, each with a `type` (the backend's protocol): a `messages` engine with `auth`, `url` and a key reference, a `vertex` engine with `project` and `location` (auth `google`); `models`, names for models, `roles`, which entry a kind of work uses (the one role is `subagent`, and a role names an entry, never a model), and `on_limit: report`; roles.go-style edits `SetModel`, `ClearModel`, `SetRole`, `ClearRole` are in engines.go; shape and rules in docs/superpowers/specs/2026-11-25-parts-settings.md; a Problem names the line and never repeats a value); edit.go changes one value in that file as text (`Set`, `Edit`, `Block`, `Flow`), keeping comments, order, spacing and line endings, checking the result parses to what was asked and refusing what it cannot do safely; `PartSettings.ProxyArgs` turns the inference proxy's settings into the arguments of its start command, in a fixed order; jobfile.go reads and changes the arguments in a service's launchd job file as text (`JobArgs`, `SetJobArgs`: every other byte kept; a file with a separate `Program` key or anything but strings in the list is refused), and `WantedArgs` says what a job should run given what it runs now and what the settings state (a setting left out keeps what is installed; arguments aimux does not own are kept), with `SameArgs` so a job is not rewritten for a difference in order; imports only internal/secretref
  sandboxsync/                  # Syncer.Transcript: a local copy of a sandbox's session transcript (~/.aimux/sandbox-transcripts/<sandbox>/<session>.jsonl), read through the gateway with `openshell sandbox exec` (Runner; the session named, or the newest), appending only what is new, at most every `Every` per sandbox and session; sandbox names, session ids and the path the sandbox prints are checked before anything becomes a local path; `controller.RemoteTraces` (Sync, Parse, Store) reads a sandbox session's trace from it first and from telemetry second, for the TUI (`App.remoteTraces`, preview and trace) and the dashboard (`Server.remoteTraces`); a sandbox row keeps its own name (`discovery.assignUniqueSuffixes`) and loads with no local file (`views.hasTrace`, `sameRow`)
  jsonedit/                     # EditKey: rewrites one top-level key of a JSON config another program also writes (~/.claude.json, ~/.claude/settings.json): only that value's bytes change, atomic (temp beside it, mode and owner kept, rename), flock on the directory plus a proper-lockfile style <file>.lock around the write window, pre-rename re-check and read-back, torn reads retried, up to 5 attempts then ErrConcurrentWrite; fn must be pure; Backup (newest N, 0600); standard library only (boundary_test.go, check-layer-discipline.sh); unix only
  folders/                      # Resolver (git through gitinfo): a session path to Folder{Repo, Worktree, Sub, Label} (git or not), cached in ~/.aimux/folders.json
  terminal/
    backend.go                  # SessionBackend interface
    embed.go                    # Direct PTY backend (Claude)
    tmux.go                     # Tmux mirror backend (Codex, Gemini)
    view.go                     # VT emulator rendering
  trace/trace.go                # Shared Turn/ToolSpan types (ToolSpan.Input is the full tool input)
  tui/
    app.go                      # Root Bubble Tea model
    command.go                  # Command palette
    views/
      agents.go                 # Agent list table
      preview.go                # Right-side preview pane
      session.go                # Interactive session view
      logs.go                   # Trace viewer with annotations
      launcher.go               # Agent launcher overlay
      costs.go                  # Cost dashboard
      teams.go                  # Teams overview
      header.go                 # Top bar
      help.go                   # Help overlay
```

## Key Patterns

- **Provider interface**: All agent types implement `provider.Provider` with 10 methods: Name, Discover, ResumeCommand, CanEmbed, FindSessionFile, RecentDirs, SpawnCommand, SpawnArgs, ParseTrace, OTELEnv. Adding a provider = one Go file + register in `provider.NewRegistry` (`internal/provider/registry.go`).
- **SessionBackend interface**: `terminal.SessionBackend` (Read/Write/Resize/Close/Alive) with two implementations: direct PTY (Claude) and tmux mirror (Codex/Gemini). `DirectRenderer` optional interface skips VT emulator for tmux.
- **Trace parsing**: Each provider owns its parser via `ParseTrace`. Shared types in `internal/trace/`. LogsView receives a `TraceParser` function from app.go.
- **OTEL dual mode**: File-based parsing for display (full responses). OTEL receiver (port 4318) collects live telemetry for export. `parserForProvider` checks file first, falls back to OTEL for new sessions. Trace header shows [FILE] (otel:N). Claude Code sends events via OTEL logs protocol (no response text -- Anthropic privacy design). Export to MLflow via `e` → `o` in split view or `:export-otel`.
- **Export**: `e` key in trace pane opens export menu: `j` for JSONL (to `~/.aimux/exports/`), `o` for OTEL (to configured endpoint). MLflow requires `x-mlflow-experiment-id` header, set via `export.experiment_id` in config.
- **Config**: `~/.aimux/config.yaml` -- providers, shell, export (endpoint + experiment_id), OTEL receiver. Each provider's `OTELEnv(endpoint)` returns the right env vars for its OTEL mechanism.
- **Stable agent ordering**: `sort.SliceStable` with status priority (active first), then alphabetical. Cursor preserved by PID tracking.
- **Multi-session support**: Multiple sessions in the same directory appear as separate entries. Process tree dedup groups child processes (node wrappers) while keeping separate sessions distinct. `assignUniqueSuffixes` adds `#1`, `#2` when names collide.
- **Session file matching**: for running Claude processes, the session ID comes from Claude Code's own registry (`~/.claude/sessions/<pid>.json`, see `discovery.ReadClaudeRegistry`), guarded against PID reuse by start time. Only when the registry has no entry are sessions matched to their JSONL files by correlating process start time (`ps -o lstart=`) with file first-write timestamp. Gemini sessions use per-session `session-*.json` chat files instead of shared `logs.json`.
- **Subagent filtering**: `hasClaudeAncestor` walks up to 5 PPID levels to filter subagents spawned via Agent tool (handles `claude -> node -> claude` chains).
- **Expandable process tree**: Agents table supports expand/collapse (Tab/x) for sessions with grouped processes. `treeRow` struct flattens the tree for rendering with box-drawing glyphs.

## UI Consistency Rules

- **Header hint bar and view logic must stay in sync.** When adding, removing, or renaming a keybinding in any view (`Update()` method), always update the corresponding `SetHint()` call in `tui/app.go` `updateHints()`. The hint bar is the user's only discoverability mechanism for keybindings.

## Reusability and Extensibility

aimux has three frontends (TUI, Web, CLI) and must prevent feature divergence. Every
user-visible operation lives in a shared core layer; frontends are thin adapters that
wire keys, HTTP endpoints, or CLI flags to the same function.

### Layer Model

```
Frontends (thin adapters, rendering + input only)
  TUI:  internal/frontend/tui/    — Bubble Tea keybindings, lipgloss rendering
  Web:  internal/frontend/web/    — HTTP handlers, SSE, WebSocket
  CLI:  cmd/aimux/cmd/            — Cobra flags, JSON output

Core (UI-agnostic, MUST NOT import bubbletea/lipgloss/net/http; net/http exceptions: internal/llm, otel/k8s_reader.go and internal/remoteapp, the remote serve composition root)
  controller/  — operations: sort, filter, attend, archive, kill, notify, export, session_meta, badges, live agent filter/dedup, costs by project
  agent/       — data types, status enum, fade colors
  badge/       — project file badge evaluation
  config/      — global + project-local config, runtime/sandbox profiles
  cost/        — per-model pricing, token counting
  discovery/   — multi-provider orchestrator, process scanning
  history/     — session scanning, metadata, titles, search; namer.go (economical naming, daily limit, pause on failures), namer_backend.go (`NamingBackends` and `namingClient`: the one naming engine over internal/llm, label "naming", used by the Namer and by titler.go's `GenerateTitles` for the TUI and dashboard, which keep their own prompt, call size and session rules), metawrite.go (`UpdateMeta`: locked, atomic `.meta.json` writer; the only writer), cwd.go (`SessionCwd`: a session's first recorded cwd, decoding each line as scanSession does, stopping at that line), visible.go (`Visible`: which history sessions a list shows; `Kinds` classifies, each surface's options side by side: `TUIOpts`, `DashboardOpts` with `DashboardReveals` (subagents, automated, analyzers, search: the `hidden` list on `/api/history`); one `KindAnalyzer` (hook prompts or SESSION ANALYZER text) on every surface, `RemoteOpts`, `CLIOpts`, `MCPOpts` (MCP list_sessions: analyzers and automated only with include_automated); live agents are `controller.DropEphemeral`/`DedupBySession`, a different rule); history must never import provider (provider imports history)
  evaluation/  — annotation persistence, JSONL export
  llm/         — the one model client: `Client` (Primary, once-only Fallback (claude -p) with `FallbackModel` (default haiku) on model not found, a usage line per successful call in ~/.aimux/data/usage.jsonl under the caller's `Label`: `naming` for history, `insight` for insight), `API` (Messages API; system field only when set; errors keep status and error type only), `CLI` (`claude -p --safe-mode` from an empty `aimux-llm-*` temp folder, own process group, proc_*.go), `Backends(key, url)`, `APIKey` (sessions.api_key, else ANTHROPIC_API_KEY; returns the key, never log it), `ResolveModel` (haiku/sonnet/opus); imports only cost (and net/http, a listed exception); the only model-name table (insight uses it too)
  mcpproxy/    — MCP proxy daemon: per-server HTTP endpoints at `/mcp/<server>` (NewServers: one MCPServer per server, tools under original names; daemon routes by path-escaped server name), POST `/reload` (ServerSet, ReloadResult, ReloadOptions; adds, removes and changes servers in place with pool.CloseServer for changed ones), install (one atomic edit of mcpServers per server, `--skip`/`--unskip`, manifest with per-server original and written entries, probe before edit, daemon reload not restart (except a re-run from another binary: `Agent.SwitchBinary` rewrites the plist program and restarts the job; a job already on the proxy's own copy under `~/.aimux/services/mcp-proxy/` is left there, since only `aimux upgrade mcp-proxy` changes it), jsonedit verbatim restore on uninstall), edit (EditServer: temp file with full definition including env, validate, probe, save, reload one server), status (install state with drift and not-proxied servers, upgrade restart pending; kept-direct reasons install records in manifest `direct`: needs OAuth, and refused headers (401) bound to `ConfigDigest` (hash of URL and header names, no values), so status and the SessionStart hook never call those not proxied; the `aimux mcp proxy status` page is tables in cmd/aimux/cmd/mcp_proxy_status_page.go: COMPONENT, SERVER, ERRORS, LEVEL/MESSAGE/FIX); long calls bounded only by Claude Code's MCP_TOOL_TIMEOUT default (`DefaultCallTimeout`; listings `ListTimeout` 2 min); install sets `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT` in ~/.claude/settings.json (idle.go, manifest `idleTimeout`, uninstall removes it); progress relayed per call with proxy-unique tokens (progress.go; backends call `Client.Start` so notifications reach them); per-session backends live as long as the owning Claude Code process (owners.go: client port to pid by one `lsof`, a port used only while the connection that carried the session's request is still open (connTracker on http.Server ConnState/ConnContext), the owner identified by pid plus start time (procident_darwin.go, kernel sysctl; elsewhere pid only), `--idle` only when no owner is found, never while `Pool.SessionBusy`); a backend start that finds new tools publishes them (`CatalogUpdater.Changes`, reload); install adds the server hooks (hooks.go: `HookSpec`, PostToolUse on Bash runs `aimux mcp proxy hooks added`, which moves servers still direct after `claude mcp add|add-json|add-from-claude-desktop` (`IsServerAdd`) and reports, a project-scoped add is explained; SessionStart runs `hooks check`: reads files, names servers still direct, and when a moved entry still points at the proxy opens one TCP connection to it (1 s) and says when it does not answer; manifest `hooks`, `InstallState.Hooks`; uninstall removes them)
  otel/        — OTLP receiver, span store, exporter
  provider/    — Provider interface, Claude/Codex/Gemini/K8s implementations
  runtime/     — Runtime interface (local/container/k8s), PolicyEnforcer, OpenShell stub
  trace/       — shared Turn/ToolSpan types, file tailer
  terminal/    — SessionBackend (PTY embed, tmux mirror)
  spawn/       — agent launch into tmux/direct
  team/        — team config reader
  jsonedit/    — atomic, verified edit of one key of a JSON config other programs write; standard library only
  claudehooks/ — the hook entries aimux owns in ~/.claude/settings.json, one Spec per hook set (event, matcher, command suffix, timeout): Install/InstallWith (backup, own group, update in place), Uninstall (only handlers ending in the spec's suffixes), Status; used by the remote hooks (internal/waiting) and the MCP proxy hooks
  remoteapi/chatqueue/: per-session chat queue and its dispatcher (phone messages sent one at a time)
  catalog/: the session catalog (list, get, visibility, provider, live state, projects) behind the remote API and the MCP list_sessions/get_session
  terminput/: typing phone messages and prompt keys into terminal Claude sessions; iterm2/ driver
  harness/: types and interfaces for harness-specific knowledge (Composer, LiveSessions, SessionStore); claude/ is Claude Code's
  acprun/: continuing idle sessions through an ACP adapter; Router refuses a session a terminal holds (SessionLookup: harness.SessionStore plus LiveSessions under Strict); `Reservation(home)` is the cross-process session lock (~/.aimux/locks) shared by aimux chat and remote serve
  remoteapp/: composes `aimux remote serve` (services, background jobs, shutdown order, push decisions); cmd only parses flags
  sessionstate/: what a session is doing now (working, needs_you, idle, gone), one precedence rule over inputs supplied by the callers; the phone, TUI and dashboard show it
```

### The Rule: Controller First, Frontend Second

Every new feature that involves user-visible behavior MUST follow this pattern:

1. **Core function in `controller/`** — pure logic, no UI types. Tested independently.
2. **TUI wires the key** — `app.go` calls the controller function on keypress.
3. **Web API wires the endpoint** — `handlers.go` calls the same controller function on HTTP request.
4. **CLI wires the flag** — `cmd/*.go` calls the same controller function on flag.

If a feature exists in only one frontend, it is tech debt. Track it.

**Pre-merge checklist for any new keybinding in `app.go`:**
- The logic is in `controller/` (or another core package), not inline
- There is a corresponding web API endpoint (even if the React UI doesn't consume it yet)
- The controller function has tests independent of any UI framework

### Operations in `controller/` (shared across frontends)

| Operation | Function | TUI | Web API | CLI |
|-----------|----------|-----|---------|-----|
| Sort agents | `SortAgents()` | `s` key | -- TODO | -- TODO |
| Filter agents | `FilterAgents()` | `/` key | -- TODO | -- TODO |
| Smart attend | `NextAttend()` | `a` key | -- TODO | -- |
| Auto-archive | `PartitionByArchive()` | `o` key | -- TODO | -- |
| Notify decision | `ShouldNotify()` | `maybeNotify` | -- TODO (SSE) | -- |
| Kill action | `DetermineKillAction()` | `x` key | `POST /archive` | -- TODO |
| Focus agent pane | `FindLiveAgent()` + `FocusAgent()` | `F` key | `POST /agents/{id}/focus` | `aimux jump` |
| Toggle star | `ToggleStar()` | `*` key | `POST /sessions/meta` | -- TODO |
| Set annotation | `SetAnnotation()` | sessions view | `POST /sessions/meta` | -- TODO |
| Set tags | `SetTags()` | sessions view | `POST /sessions/meta` | -- TODO |
| Set note | `SetNote()` | sessions view | `POST /sessions/meta` | -- TODO |
| Export JSONL | `ExportJSONL()` | `:export` | `POST /export/jsonl` | -- TODO |
| Export OTEL | `ExportOTEL()` | `:export-otel` | `POST /export/otel` | -- TODO |
| Delete session | `DeleteSession()` | `d` key | -- TODO | -- TODO |
| Filter hidden | `FilterHidden()` | auto | auto | -- |
| History sessions shown | `history.Visible()` | sessions view (`TUIOpts`: H, search) | `GET /api/history` (`DashboardOpts`, `hidden` read by React, `sessionFilter.ts` applies it; Subagents, Automated and Analyzers switches) | `aimux sessions` (`CLIOpts`; `--live` and the query filter stay outside); remote API uses `RemoteOpts` and MCP `list_sessions` `MCPOpts`, both through `catalog.List` |
| Project badges | `ApplyBadges()` | agent refresh | SSE `/api/events` | -- |
| Drop ephemeral agents | `DropEphemeral()` | -- (shows all) | SSE `/api/events` | -- |
| One agent per session | `DedupBySession()` | -- (shows all) | SSE `/api/events` | -- |
| Cost by project | `CostsByProject()` over agents whose `EstCostUSD` `SessionSpend.Apply()` sets from the priced ledger (internal/controller/session_spend.go: each session's model calls priced by `CallPrice`, read from the index every 15 s; `CostFromLedger`, `CostFloor`; a session not in the ledger keeps its transcript estimate) and `TotalCost()` for the headers | cost view (empty provider shown "unknown"; `≥` for a floor), header | `GET /api/costs` (`cost_floor`), the stats bar and cards (`money.ts`) | -- TODO |
| Plan a local launch | `PlanHostSpawn()` (from a profile or from none, with a session id and what of aimux starts it: spawn, tui, dashboard; then `RecordLaunch`) | launcher (`LaunchMsg.Profile`) | `POST /api/agents/launch` (`profile`; a refusal is 400) | `aimux spawn` (its own steps over the same functions) |
| Start from a host profile | `HostProfileLaunch()` (a `runs: host` profile to provider, model, dir, harness flags and what the host does not enforce; a profile's `harness` is an optional pin, and `hostOf` picks the harness: the pin, else the provider asked for, else a migrated profile's `model.provider`, else the first registered host; refuses a profile that runs elsewhere, a contradicting provider or model, tool sets; which harnesses start on the host is `harnessconfig.Hosts()`: one `Host` per harness (`Name`, `Provider`) with a capability per optional interface, `CleanStarter` and `SessionStarter`; adding a harness is a type and a line there, and `TestProfileLaunch_NamesNoHarness` fails on a harness name in the launch code) with `LaunchRequest.ExtraArgs` | launcher's Profile row | launch dialog's Profile row | `aimux spawn --profile <name>` (`--dry-run --json`: `profile`, `profile_digest`, `harness`, `session_id`, `extra_args`, `not_enforced`); for a harness that is a `SessionStarter`, `HostLaunch.WithSession` starts it under an id aimux picks and `RecordLaunch` writes the session's ledger line; another launches with a note that the profile is not recorded (writer `launcher`: `aimux.profile`, `aimux.profile_digest`), which `aimux timeline` shows |
| Which runtime a launch may use | `ExecuteLocalLaunch` carries out `""`, `RuntimeLocal` and `RuntimeContainer` only, and refuses anything else with `ErrRuntimeNotLocal` (it used to treat every other runtime as the host, so a remote sandbox ran on the owner's machine under the owner's mode); a caller that can reach the remote engine dispatches before calling it (TUI `app.go`, web `SetLaunchFunc`) | remote through `composeEngine` | remote through `composeEngine` | `aimux spawn` refuses a non-local runtime before planning, printing or recording, naming the environment and where such a session can be started |
| Where a session starts | `SessionManagers()` (what a frontend offers: tmux) and `CheckSessionManager()` (a pane cannot be waited on or combined with a container or remote runtime); `spawn.Launch` refuses `direct` with `spawn.ErrNoTerminal` | launcher's Session axis (tmux) | launch dialog (tmux) | `aimux spawn --session here|tmux|iterm`; `DefaultSessionManager()`: at a terminal with nothing a script reads the session starts in that terminal (`spawn.HereArgv`, the agent replaces aimux), otherwise in tmux; here and an iTerm2 pane are command line only |
| Profile of a session, and that aimux started it | `SessionProfiles.Apply()` (the profile each agent's session was started from and what of aimux started it, read from the ledger index every 15 s: `Agent.Profile`, `Agent.ProfileNote`, `Agent.Launcher`; `PlainHostLaunch` and `RecordLaunch` record every local `aimux spawn` whose harness takes a session id at start, `aimux.launcher` on the session line; SSE `/api/events` carries `Launcher`, `GET /api/agents` `launcher`), `DescribeProfile()` and `ProfileNote()` (what a profile means, in plain words) | agent row (`‹name›`) and preview | SSE `/api/events` (`Profile`, `ProfileNote`; a tag on the card), `GET /api/agents` (`profile`, `profileNote`) | `aimux timeline`, `aimux profile show` (`means`); the history lists (TUI Sessions view, `/api/history`, `aimux sessions`) do not show it yet |
| Permission mode of a launch | `provider.Modes` (one vocabulary: default, plan, acceptEdits, dontAsk, bypass) and `provider.ModeMapper.ModeArgs` (each harness's flags for a mode; unknown is `ErrModeUnsupported`), `CheckedLaunchSpec()` (a launch refuses a mode its harness lacks), `SessionProfiles.DefaultMode()` (the owner's `default_mode`, except for a session started from a profile that does not load the owner's setup) | launcher Mode axis; resume from the launcher and the Sessions view (`SessionResumeMsg.ModeChosen`: a mode set by hand is used as it is) | launch dialog (`mode`; it still shows Codex's older words and does not read `default_mode`) | `aimux spawn --mode` (`provider.CheckMode` before a dry run or a record); a remote sandbox launch applies no mode yet |
| List the profiles | `ListProfiles()` (builtins and the owner's: runs, pin, digest, launchable as the launch itself says, what each means; one that does not resolve with why), `LaunchableProfiles()` | Profiles view (`R`, `:profiles`: `views.ProfilesView`); the launcher's Profile row | `GET /api/profiles`; the launch dialog's Profile row | `aimux profile list` (its own loop still) |
| A session of your own in a sandbox | `sandboxattach.Plan()` (a fresh sandbox for a `runs: sandbox` profile compiled with the entrance; refuses the entrance off) and `Start()` (create the sandbox directly, so OpenShell refuses a name in use and only a sandbox this attach made is ever touched; put the pass, hand it over on stdin into a 0600 file, renew every 10 s, put it back after a proxy restart; `Held.Close` ends the pass and deletes the sandbox and its policy file); Claude Code's flags from `harnessconfig.TerminalStarter`; `launchScript` starts Claude Code with `ANTHROPIC_CUSTOM_HEADERS: X-Aimux-Lease` | launcher's Profile row with an openshell environment (`LauncherConfig.SandboxProfiles`, `SandboxEnvironments`; `ProfileInfo.Attachable`): `App.openProfileSession` runs `aimux spawn --profile <name> --in-sandbox` (`--dry-run` first, off the UI thread, so a refusal stays in the status line; `--mode` when chosen in the launcher; a model refused) in the pane (`App.SetSandboxCommand`, `terminal.NewSessionCommand`, which stops it with SIGTERM, never SIGKILL), so that process owns the sandbox and the pass; no row is added, `openRemoteSession` and the dashboard's `handleTerminalSandbox` (409) refuse a sandbox `sandboxattach.Made`, the permission toggle is refused in a remote pane, a launch for another provider than the profile's harness or an environment with a `gateway` of its own is refused, and with the entrance on (`App.SetSandboxEntrance`, `cmd.SandboxEntranceOn`) an openshell launch without a profile is refused; the session process ends on its parent's death too (`watchParent`) | -- TODO | `aimux spawn --profile <sandbox profile>` (`spawnSandbox` in `sandbox_session.go`: the harness prepares a fresh sandbox's first-run state (`TerminalStarter.TerminalPrepare`: Claude Code's onboarding and folder trust in `~/.claude.json`) and accepts the bypass warning when bypass is asked for (`TerminalPermission` adds `--settings {"skipDangerousModePermissionPrompt":true}`); `--mode` as the harness's permission flags, `--dry-run`, other spawn flags refused; stays the parent of `openshell sandbox exec --tty`); `aimux claude` takes no `--profile`, every argument is Claude Code's |
| Update meta fields | `UpdateSessionMeta()` | -- (per-field setters) | `POST /sessions/meta` | -- |
| The models Claude Code's /model picker offers | `PickerLineup(report, all)` over `Models()` (a row per model the running proxy can answer, the default first; without `all`, only the default and the models used lately, the rest named in `LeftOut` and still reachable by name; Claude's own models and a window under `perModelWindowFloor` left out, each with why; `Windows` holds every answerable model's window, offered or not), `PickerSettings()` (the Claude Code settings document: `modelPicker.options`, `env.CLAUDE_CODE_MAX_CONTEXT_TOKENS` at the largest window, and `modelSettings.<model>.autoCompactWindow` for smaller models and the explicit 900k picker budgets for `codex:gpt-6.2-astra` and `codex:gpt-6.2-sol`; `CLAUDE_CODE_MAX_CONTEXT_TOKENS` reaches only IDs Claude Code does not recognise, never a Claude model; `replaceBuiltInOptions` stays off) and `ClaudeArgs()` (aimux's `--settings` first, the caller's arguments untouched after) | -- TODO | -- TODO | `aimux model picker` (`--all`, `--write`, `--json`), and one wrapper per harness aimux can prepare a session for (`aimux claude [args]`, built by `newHarnessCmds` over `harnessconfig.Hosts()`, which leaves out a host that is no `ArgsReader`, since a wrapper that only passed the arguments on would be that harness's own command renamed): it hands this terminal to its harness with every argument untouched but an earlier launch's picker file (profiles are `aimux spawn --profile`'s, not the wrapper's); `AIMUX_PICKER_ALL=1` for every model; alias it as `claude`. What aimux adds besides the lineup is `controller.WrapHarnessRun` (internal/controller/wrap.go): the owner's `default_mode` through `provider.ModeArgsFor` when the caller named no permission flag, and a session id so `RecordLaunch` can record the launch. The harness reads its own command line (`harnessconfig.ArgsReader`: `StartsNewSession`, `SetsPermission`, implemented for Claude Code in harnessconfig/claude.go), so no harness's flags are named in the launch code, and a harness that reads none gets nothing added rather than another harness's rules; `StartsNewSession` is false for a run that carries on a session (`-c`, `--resume`, `--from-pr`, `--teleport`), names a `--session-id` of its own, or starts none at all (`--version`, `--help`, one of Claude Code's own subcommands). The lineup file is a harness capability too (`harnessconfig.PickerWriter`, Claude Code's `--settings`), applied by `cmd.pickerArgs` in the wrapper; its `WithoutPickerArgs` takes an earlier launch's picker files (any path in `~/.aimux/pickers/`, `cmd.inPickersDir`) off a command line a restart reuses, so they never win over the new one as the later `--settings`. Local CLI spawns using the owner’s setup run that wrapper in the destination shell (here, iTerm2 or tmux), so its route and listener determine the picker. Containers get no host picker |
| The models aimux knows of | `Models()` over `ModelSources` (joins Codex's list via `modelproxy.CodexModelList`, the settings' models and roles, the proxy's engines, `cost.Priced` and `ModelsUsed()` from the ledger index into one row per model: engine, window and where it is known from, priced, the owner's names, calls; a default Codex model missing from Codex's list and an unreadable list are problems said first) | -- TODO | `GET /api/models` (the React app does not show it yet) | `aimux models` (`--json`) |
| A session's context window, as its status line reports it | `RecordWindow()`, `ReadWindows()`, `NearWindow()` (`~/.aimux/windows.json`: the last window seen per model, the only source for a Claude model's, and how full each session was; written under flock only when something changed; sessions unseen for a day dropped) | -- TODO | `GET /api/models` (`sessions`) | `aimux model proxy route --window --used` writes, `aimux models` reads |
| What sessions spent (the meter) | `Meter()` (and per live agent `SessionSpend`, which the TUI cost view, the headers and `/api/costs` read, with the transcript estimate as the fallback for a session the proxy never saw) over `internal/ledger` (`ReadDir`, `Count`): model calls, tokens and cost per session (`CallCost` in internal/controller/meter_price.go prices each call at list prices in USD: ordinary input, cache reads and writes each at their own rate (one-hour writes at twice input, from the ledger's `aimux.usage.cache_write_1h_input_tokens`; writes of unknown lifetime at the five-minute rate as a floor, `CallPrice`), the long-prompt rate per call; `cost_usd`, `unpriced`, `usage_unknown`, `partial` (`aimux.usage.partial`: the final usage never came), `price_floor` per row, `unpriced_models`; calls with no session in their own row and the total), served model, role (`aimux.role` on the line: main, subagent or background, from `modelproxy.RoleOf` over `CallFacts`, the neutral facts a front reads from its request in `callFactsOfMessages`; an older line is read by the same rule from its `aimux.side` and `aimux.agent`) or local day; calls with no session, lines of another schema, torn lines and gaps reported, never dropped | System view (`M`, `:system`): the last day by role; the cost view (`c`) still reads transcripts | `GET /api/meter` (`since`, `by`, `session`, read by `controller.ParseMeterOptions`, the same reading as the CLI's flags; shown under Model calls on the dashboard's System tab, while `GET /api/costs` and the header's figures still read transcripts) | `aimux cost` (`--since`, `--by`, `--session`, `--json`; by model an `ENGINE` column; `no_usage` for calls whose answer carried no token figures; COST in USD, `≥` when part is unpriced or unknown) |
| The ledger's reports as a front passes them on | `Usage()` (any grouping: Meter, ToolMeter or SubagentWork) and `SessionView()` (call or agent) in internal/controller/usage.go | -- | `GET /api/meter`, `GET /api/timeline` | MCP `get_usage` and `get_session_timeline` (`internal/sessionmcp/ledger.go`: readers handed in by `mcpLedger` in cmd, so sessionmcp does not import controller) |
| What is worth a look, and what to do | `UsageFindings()` (internal/controller/usage_findings.go: over the ledger's index plus inputs the caller hands in: what the services need, the sandboxes, the configured MCP servers; findings `services`, `sandboxes`, `failing-tools`, `not-returned`, `unused-servers` (only once the ledger covers a week), `slow-tools`, `subagent-spend`, warnings first, each with rows and a fix) | the System view's first section (`M`, also `H`: `SystemSnapshot.Findings`, read beside the rest by `SystemReader`; the view also holds the Health view's harnesses and sandboxes, `SystemView.SetHealth`) | `GET /api/findings?since=`; the System tab's first section (`web/src/components/SystemView.tsx` `Findings`), with the tool and subagent tables (`Tools`) at its end | `aimux findings` (`--since`, `--json`; `FindingsReader` in cmd gathers the inputs, taking only the names of Claude Code's MCP servers); `--fix <id>` (`--yes`) acts on a needs-you item: `controller.ItemActions`, `FindAction`, `Action.Preview`/`Apply` (a stale preview refused, `ErrStalePreview`), `RecordAction` (ledger kind `action`), over `cmd.ActionRunners` (`runUpgrade`, the body of `aimux upgrade`; `runSetupParts` for the service's part; `sandboxDeleter` over `openShellSandboxes`, the listing the findings read, for a sandbox in Error), `runFix` in cmd/aimux/cmd/fix.go; all three apply through `controller.ApplyAction` (internal/controller/actions_flow.go: the second confirmation, the preview check, the ledger line) and list through `OverviewActions`: the TUI's System overview (`a` previews, `y` applies, `n`/`Esc` cancels; internal/frontend/tui/system_actions.go, `views.SystemConfirm`), the dashboard's System tab (**Act**; `GET /api/actions`, `POST /api/actions/{id...}` in internal/frontend/web/actions.go; `actionFor`, `applyBody` in system.ts) |
| A session's calls on a clock (waterfall) | `SessionWaterfall()` (internal/controller/session_spans.go: agents flat with depth and totals, every call as a span with start, end, depth and turn, and why a failed one failed: `FailureReason()` in failure_reason.go over the outcome, HTTP status and limit the index keeps (`status`, `limit_kind`; index v8 adds `cache_write_1h_tokens` and `partial`), with the engine, the model asked for, request id and first byte; `Waterfall.Window(turn)`, and `SpanBars()`, the one layout onto an axis of columns) | `w` on a session: `views.WaterfallView` (follows the latest turn, `[`/`]` turns, `0` whole session, `Enter` opens the trace on the call's turn through `controller.TurnAt` and `LogsView.SelectTurnAt`; refreshed on the 2 s tick) | `GET /api/timeline?session=&by=span&turn=` (`SessionWaterfallPage`: the waterfall plus one window with every span placed as fractions, `Waterfall.Place`); the session panel's Timeline tab draws it (`web/src/components/TimelineView.tsx`, pure parts and their tests in `timeline.ts`, `timeline.test.ts`; a chosen call's Show in Trace opens the Trace tab at its turn through `turnAt`, `controller.TurnAt`'s rule) | `aimux timeline <session> --by span --json`; MCP `get_session_timeline` `by: span` |
| A session's timeline and per-agent profile | `Timeline()` and `SessionProfile()` over `internal/ledger/index` (internal/controller/timeline.go: one session by id or the start of one; each model call with the tool calls its answer asked for; a tree of agents with own and total sums, a parentless subagent under root marked `ParentAssumed`; versioned, full ids) | -- TODO | `GET /api/timeline?session=` (`&by=agent`; no page reads it yet) | `aimux timeline <session>` (`--by call|agent|span`, `--json`) |
| Subagent runs by kind and what they did | `SubagentWork()` over `internal/ledger/index` (internal/controller/subagentwork.go: each subagent of each session labelled from its tools: asked to change files, gathers, runs commands, reads, no tools recorded; summed per kind and label) | -- TODO | `GET /api/meter?by=subagent` (the System tab's subagent table) | `aimux cost --by subagent` |
| Tool calls per tool | `ToolMeter()` over `internal/ledger/index` (calls, failures and known time per tool and MCP server; calls asked for and never returned, reports with no record, and what could not be counted) | -- TODO | `GET /api/meter?by=tool` (the System tab's Tool calls table) | `aimux cost --by tool` |
| An engine's budget (on the System screens: `SystemSnapshot.Budgets`, read by `cmd.SystemReader`; `SystemOverview` puts `BudgetHead` in the verdict, a share on the Engines line and an item `budget:<engine>` past its warning; `BudgetLine` is the one wording, also the JSON's `line`; and `~/.aimux/budgets.json` for the status line: `controller.PublishBudgets`/`WriteBudgetsFile` in internal/controller/budgets_file.go, started every minute by the installed model proxy (`publishesBudgets`: the port its job file names, else the stable port), `ledger_lost` from the proxy's ledger writer) | `parts.Budget` (internal/parts/budget.go: money in USD, or another currency with `usd_rate`, or tokens; per day, week or month; `warn_at`, 80% when left out; `at_limit` refused until refusing is built), `parts.SetBudget`, `ClearBudget`; `controller.Budgets()` (internal/controller/budgets.go: each budgeted engine's spend in its calendar period from the ledger index, every call on the engine priced by `CallPrice`, state ok/warn/reached, `floor`) | System view overview (verdict, Engines line, needs you) and Engines page (`M`) | `GET /api/budgets` (`cmd.BudgetsReader`); `budgets` in `GET /api/engines` | `aimux engine budget <engine> <amount>` (`--per`, `--tokens`, `--currency`, `--usd-rate`, `--warn-at`, `--clear`); lines above `aimux cost` and under `aimux engine list` (`budgetLine`, `readBudgets` in cmd/aimux/cmd/engine_budget.go) |
| Switch, add or forget an engine or a part | `parts.EnableEngine()`, `DisableEngine()`, `AddEngine()`, `RemoveEngine()`, `EnablePart()`, `DisablePart()`, `ListEngines()`, which only reads (internal/parts/engines.go: each of the others refuses a file that has a problem, edits the text, and writes only when the result has none; stating an engine lists the inference proxy as on); `parts.EditCandidates()` (internal/parts/candidates.go) lists the names each edit would take now, by the edits' own rules, which is what Tab offers (cmd/aimux/cmd/complete_names.go) | -- | `GET /api/engines` (the list only: `cmd.EnginesReader`, the document `aimux engine list --json` prints; switching is not there) | `aimux engine enable|disable|add|remove`, `aimux enable|disable <part>` (`--no-apply`, `--yes`, `--json`; after the edit they run the same plan and apply as `aimux setup --apply`, for the part the command is about only (`onlyPart`; `setup --apply` does every part); a part switch the machine cannot carry out exits 1 and says so), `aimux engine list` (read only: the file beside what the running proxy says) |
| The parts menu | `PartsMenu()` (internal/controller/partsmenu.go: every part in the registry's order with what the settings say of it, `on`, `off`, `not set` or `not available yet`; a number only for a part that is not on and whose services aimux manages) | -- | -- | `aimux setup` on a terminal (`turnOnParts` in cmd/aimux/cmd/setup.go: each number chosen runs `parts.EnablePart` and the same apply as `aimux enable`); `aimux setup --json` lists `parts` (schema version 2) |
| Roles, and what each subagent runs on | `RolesView()` and `SubagentModels()` (internal/controller/roles.go: the roles as the settings state them with the engine each would be answered by, and the owner's subagent definitions in `~/.claude/agents` and the project's `.claude/agents` with the model each names and what it would run on; front matter read, nothing edited) over `parts.SetModel`, `ClearModel`, `SetRole`, `ClearRole`, `ModelEngine` | System view (`M`, `:system`) | `GET /api/engines`, shown on the System tab | `aimux engine model update|delete`, `aimux engine role update|delete` (the file only), `aimux engine list` (`roles` and `subagents` in `--json`) |
| What is wrong with the model proxy | `DiagnoseProxy()` and `ProxyVerdict()` (internal/controller/proxydoctor.go: one finding per thing that breaks, ok, warn or fail, with a fix where a command is one, judged from `ProxyFacts` the caller gathers; when nothing answers, what needs an answer is left out) | System view (`M`, `:system`) | `GET /api/proxy/doctor` (`cmd.ProxyDoctorReader`: the same findings without the one about the shell) | `aimux model proxy doctor` (`--port`, `--json`; `gatherProxyFacts` in cmd/aimux/cmd/model_proxy_doctor.go: keyless health with a challenge, the keyed health only for a listener that proved it holds the key and only down the connection the proof came back on, `parts.ListEngines`, `modelproxy.ReadRequestFailures` over the last hour, `modelproxy.RouteOf` for the shell) |
| Make the services match the settings | `PlanParts()` and `ApplyParts()` over `internal/parts` (what would change in each managed service's job for the `parts:` section of the config file: nothing, taken under management with no restart, its arguments changed with a restart, started when its job is right and the service does not answer, stopped and kept off when the part is turned off (the MCP proxy excepted: its own uninstall gives Claude Code its servers back), or skipped with the reason; apply plans again under the service's lock and stops on a stale plan, keeps the job file from before in the service's folder, waits on the service's `StatusProbe`, and writes the old job file back and starts from it when the service does not answer) | -- | -- | `aimux setup --check`, `aimux setup --apply` (`--yes`, `--json`; `launchdPartJob`; `TestSetupApplyLive_AgainstLaunchd`, build tag `launchdlive`, runs it against the real launchd on a job of its own) |
| Upgrade the background services | `UpgradeServices()` (copy this build into each service's folder under `~/.aimux/services/<id>/`, restart through a `ServiceJob`, wait on the service's `StatusProbe` for the new build, put the previous program back on failure) | -- | -- | `aimux upgrade [service...]` (`--dry-run`, `--json`; model-proxy, mcp-proxy and collector; `launchdJob` over `mcpproxy.Agent`) |
| Session activity (needs you, working, idle) | `LocalActivity.Apply()` over `sessionstate` (remote API: `sessionstate.Service` in `remoteapp.buildStates`) | agent refresh (agents, preview, header, sessions view) | SSE `/api/events`, `GET /api/agents` (`Activity`) | -- |
| New needs-you items as a notification | `NewItems()`, `NeedsYouNote()`, `WatchNeedsYou()` (internal/controller/needsyou_watch.go: item IDs against `~/.aimux/needs-you-seen.json` under a lock, the first reading recorded silently) | the TUI process, every 5 min (`cmd.NeedsYouWatcher`, started in cmd/aimux/main.go) | `aimux web` and the combined run, the note opening `/#system` (`tabFromHash`) through `notify.SendWithURL` (only terminal-notifier opens the link; the osascript fallback is a plain note, which then says where to look); a reading with a read error records nothing; `notifications.enabled` is honoured; macOS only | -- |
| This machine on one screen | `cmd.SystemReader()` gives a `controller.SystemSnapshot` (internal/controller/system.go: services, proxy diagnosis, engines, roles, subagent definitions, the last day's model calls by role; each part that fails carries its own error), read from the functions the commands print from; `EngineRow.Words()`, `ProxyHeadline()` and `MeterNotes()` are the shared wording | `M` key, `:system` (`views.SystemView`, read off the UI thread through `App.SetSystemReader`, `r` reads again): opens on `controller.SystemOverview` (internal/controller/system_overview.go: verdict, what needs the owner with the page its details are on or the session it names, a line per page with its window), keys `1`-`6` open a page, `Enter` opens the selected item, `Esc` goes back to the overview first | System tab: the same overview over `GET /api/system/overview` (`web.MachineReaders.System`, `cmd.SystemReader`), one page at a time below it from `GET /api/services`, `/api/proxy/doctor`, `/api/engines`, `/api/meter`, `/api/findings`, `/api/health/providers` (`web/src/components/SystemView.tsx`, wording and `pageForKey` in `system.ts`) | `aimux status`, `aimux model proxy doctor`, `aimux engine list`, `aimux cost` |

"-- TODO" means the controller function exists but the frontend hasn't wired it yet.

### What Frontends Own (and nothing else)

**TUI owns:** lipgloss styling, Bubble Tea `tea.Cmd`/`tea.Model` wiring, key routing, terminal rendering, PTY embedding, VT emulator display.

**Web owns:** HTTP routing, SSE streaming, WebSocket terminal, React components, CSS, browser layout, CORS.

**CLI owns:** Cobra command tree, flag parsing, `--json` output formatting, `--dry-run` simulation, delivery targets.

**None of these should contain business logic.** If a function in `app.go` doesn't reference `tea.Model`, `tea.Cmd`, or `lipgloss`, it belongs in a core package.

### Runtime Layer (new)

Sessions can run locally or in containers (Podman, K8s). Sandboxing is a separate
policy layer that wraps the runtime. The runtime package uses the optional-capability
pattern.

```
Runtime interface (internal/runtime/)
  Local          — process on host (current default, no-op lifecycle)
  Container      — Podman/Docker container
  OpenShellRuntime — NVIDIA OpenShell sandbox (stub, implements Runtime + PolicyEnforcer)

PolicyEnforcer interface (optional capability)
  ApplyPolicy()   — apply network/filesystem/process policy
  UpdatePolicy()  — hot-reload policy
  CurrentPolicy() — inspect active policy
```

**Not yet wired:** The runtime package defines interfaces and implementations but
`spawn.Launch()` still uses the old direct path. Wiring runtime selection into the
launcher is a future task.

### Config Layering

```
~/.aimux/config.yaml        — global defaults
.aimux/config.yaml          — project-local overrides (committed to git, shared with team)
CLI flags                   — per-invocation overrides
```

`config.LoadProject(dir, global)` merges project-local over global. Non-zero values win.
Not yet wired into `app.go` startup (the `LoadProject` function exists but isn't called).

### Parity Gaps to Close (tech debt)

**TUI has, Web API missing:**
- Teams view (`/api/teams`)
- Agent filter/sort query params on `/api/events`
- Trace search within turns
- Session delete/bulk cleanup endpoints
- Spawn with OTEL toggle

**TUI has, CLI missing:**
- Trace viewing, annotations, cost tracking, kill agent, export

**CLI has, TUI and Web missing:**
- Chat with an idle session (`aimux chat`, `internal/acprun`); web and phone come with the remote listener
- MCP proxy (`aimux mcp proxy`); a daemon, no UI planned
- Reviewing changed tools one by one (`aimux tools review`: each diff, then y, n or a for the rest; one question per tool of a source, naming every set that lists it). The web and TUI have no tool review at all.
- Upgrading the background services (`aimux upgrade`, `controller.UpgradeServices`); a maintenance command, no UI planned. The tool gateway is not moved yet: it runs Wingman's copy. `aimux mcp proxy install` keeps the MCP proxy's job on its own copy once an upgrade has moved it (`proxyAgentBinary`), and the proxy's "upgrade restart pending" messages name `aimux upgrade mcp-proxy`. `TestUpgradeLive_AgainstLaunchd` (build tag `launchdlive`) runs the whole upgrade against the real launchd on a job of its own.
- Remote API (`aimux remote serve`, `internal/remoteapi`); a daemon whose clients are other devices; device login (`remote_access.device_login`, default true; `internal/remoteapi/devicelogin`) admits only devices paired with `aimux remote pair --name <name>` (listed by `aimux remote devices`, cut off by `aimux remote revoke <name>`, which writes the revoke audit line), logged in with a Secure Enclave key (iPhone) or a passkey (web) through `/v1/auth/*`; push registrations stay in `~/.aimux/remote-devices.json`; with `terminal_input.enabled` it also types into Claude Code sessions open in iTerm2 (`POST /v1/sessions/{id}/terminal/messages` and `/terminal/keys`, `terminal` on the session detail, `internal/terminput`; `repo` on the session detail (`internal/gitremote`) and `links` on health (`remote_access.links.jira_base`, `jira_projects`) feed the clients' reference links, pinned by `api/testdata/clients/references/`; `aimux remote terminal-input check` asks macOS for iTerm2 Automation); Open on Mac (`POST /v1/sessions/{id}/open-on-mac`, `remoteapi.Handoff`: Broker.Hold, acprun Manager.Drop, iterm2.Opener, wired in `internal/remoteapp/services.go`; copy in `api/testdata/clients/terminal/open-on-mac.json`); `aimux remote hooks install|uninstall|status` (hidden `notify`, `internal/waiting`) puts terminal sessions at a permission prompt under Needs you (`waiting` on sessions, pinned by `api/testdata/clients/now/waiting-*.json`) and pushes them like approvals, with its clients under `clients/`: the phone web client at `/app/` (`clients/web`, Go package `webclient`) and the iPhone app (`clients/ios`, SwiftUI, XcodeGen; see its AGENTS.md), the iPhone chat queue is in `clients/ios/AimuxKit/Sources/ChatQueue.swift`, `ChatModelQueue.swift` and `clients/ios/App/Components/QueueList.swift`; both clients of the published contract `api/remote-v1.openapi.yaml`, ranking Now and All with the shared fixtures in `api/testdata/clients/`. Web client files in `clients/web/webapp/`: `index.html`, `app.css`, `app.js` (chat transport and state, new session, settings), `voice.js`, `tabs.mjs` (tab bar and the Now and All screens), `now.mjs` (Now ranking: Needs you, Pinned, the Mac's windows, tabs and panes, Elsewhere; the chat's Next bar target), `nowModel.mjs` (Now state and polling), `nowView.mjs` (Now rendering), `all.mjs` (All sections), `rows.mjs` (shared rows, dots and icons), `apiDate.mjs` (timestamp parser), `timeline.mjs` (the chat timeline from history and events, and a saved message without Claude Code's wrappers, as text, slash commands and command output, pinned by `api/testdata/clients/display/`), `chatView.mjs` (chat rendering), `login.mjs` (passkey pairing, unlock state machine and the `/v1` request wrapper), `chatLoad.mjs` (reading an opened chat consistently, and which read carries `Aimux-Interaction`), `queue.mjs` (the chat queue: composer action, queue section and rows, pinned by `api/testdata/clients/queue/`), `queueView.mjs` (the queue under the composer: edit in place, Move up and down, Delete, Resume), `markdown.mjs` (Markdown to the shared block tree), `highlight.mjs` (syntax colours for code blocks, pinned by `api/testdata/clients/highlight/`; iPhone `Highlight.swift` and `CodeColors.swift`), `references.mjs` (issue, commit, Jira and path links in that tree, and media cards for a reply paragraph that is only a video, image or audio link, pinned by `api/testdata/clients/media/`), `render.mjs` (the tree as DOM, user bubbles' inline-only form, the inline text of thoughts, plan entries, step targets and errors, and an opened step's command, error or edit lines), `sessionInfo.mjs` (the session info sheet and its number formats), `terminal.mjs` (typing into a terminal session: reason lines, pending line, header, polling pause, prompt card); `all`, `apiDate`, `now`, `nowModel`, `tabs` (its poller), `timeline`, `sessionInfo`, `terminal`, `login`, `chatLoad`, `queue`, `queueView`, `markdown` and `references` (which also covers `render`'s pure helpers and, with a small fake document, its code, table, copy and media DOM) have a `.test.mjs`, as does `chatView` for the user bubble's commands and output; the other view files do not; the local web dashboard has no chat view yet; finding sessions: `description` and `pinned` on sessions, `lastOnMac` on the list (focus probe every 15 s, the `last focus` job in `internal/remoteapp`, memory only, clients hide it after 12 h), `PATCH /v1/sessions/{id}/meta` and `POST /v1/sessions/{id}/describe` (capability `describe`, `naming` on health) in `internal/remoteapi/naming_api.go`, titles by `history.ShownTitle` (the owner's `.meta.json` title, Claude Code's `/rename`, `history.Namer`'s, Claude Code's ai-title, the first message); descriptions from the owner, else the newer of Claude Code's away summary and `history.Namer`'s (`history.ShownTitle`, `ShownDescription`) (`sessions.auto_title`, `naming_daily_limit` 20, `title_model`); web files `now.mjs` (`descriptionLine`), `folders.mjs` (All's Folders tree), `search.mjs` (the one search of Now and All), `nowModel.mjs` (pin, `editMeta`, `describe`), `nowView.mjs`, `sessionInfo.mjs` (edit, Update summary, naming line); iPhone files `SessionMeta.swift`, `NowRanking.swift`, `NowModel.swift`, `SearchModel.swift`, `SessionSearch.swift`, `FolderTree.swift`, `NowRows.swift`, `PinnableRow.swift`, `App/Components/SearchField.swift`, `DemoFinding.swift`, pinned by `api/testdata/clients/now/`; Mac layout and folders: `Session.folder`, `mac` and `working` from `internal/terminput/layout.go` and `internal/folders`

**Web has, TUI missing:**
- Plugin listing/execution, AI insights (prompt in `insight.DashboardPrompt`), task complete/reopen

**Counted two ways (all three frontends):**
- The TUI cost view (`c`), the headers and `/api/costs` take each session's cost from the priced ledger (`SessionSpend`); a session the proxy never saw still shows its transcript's estimate, and the figures are per agent on screen, not per period like `aimux cost`.

## Provider Architecture

All agent types implement `provider.Provider` (11 methods). This interface must remain the ONLY coupling point between the core system and individual agent backends. Current providers are local CLI agents (Claude, Codex, Gemini), but future providers include remote backends (Kubernetes pods, SSH hosts, cloud APIs).

**Provider design rules:**
1. **Interface is the contract.** Never type-assert to a concrete provider (e.g., `p.(*Claude)`) outside the provider package itself. All provider-specific logic stays inside the provider's own file.
2. **No shared state between providers.** Each provider is self-contained. Shared utilities go in `provider/helpers.go`, not cross-provider imports.
3. **Discovery is provider-owned.** Each provider knows how to find its agents (local process scan, Kubernetes API, SSH, etc.). The orchestrator just calls `Discover()` and merges results.
4. **Local assumptions are isolated.** Methods like `ResumeCommand() *exec.Cmd` and `SpawnCommand() *exec.Cmd` assume local execution. When adding remote providers, these may return nil (not applicable) — the provider signals capabilities via `CanEmbed()`, and future methods like `CanSpawnLocally() bool` can be added. Do NOT force remote semantics into the existing interface; extend it instead.
5. **Trace format is provider-owned.** Each provider implements `ParseTrace` for its own log format. Never add provider-specific parsing logic outside the provider's file.
6. **New providers = one file + register.** Adding a provider should require only creating `internal/provider/yourprovider.go` and registering it in `provider.NewRegistry` (`internal/provider/registry.go`), the only place providers are built. Callers get providers from the registry (`Local`, `Enabled`, `ByName`) and reach a provider-specific capability through an interface (`harness.SessionStore`, `remoteapi.Store`, `provider.LiveSource`, `provider.TranscriptRoot`), never a concrete type. If it requires changes to other providers or core packages, the abstraction is leaking.

## Harness Boundary

Knowledge of one harness (its screen layout, prompt wording, working line, paste marker, process names, text rules, composer keys) must live behind the interfaces in `internal/harness`, implemented once per harness (`internal/harness/claude` for Claude Code). Core packages such as `terminput` call the interface (`terminput.Service` holds a `harness.Composer`) and must not branch on a harness themselves. A new harness (Codex) adds its own implementation and screen fixtures; it adds no cases to the core.

- `internal/harness` must not import any internal package.
- `internal/harness/<name>` must import no internal package other than `internal/harness`.
- `internal/terminput` must not import `internal/provider`; `internal/provider` must not import `internal/terminput`.
- `internal/harness/boundary_test.go` enforces these imports.

Capabilities, and who implements them for Claude Code:
- `harness.Composer`: the terminal composer (screen reads, process names, text rules, room and clear keys); `internal/harness/claude`.
- `harness.LiveSessions`: which processes hold a session, `Holders(harness.List)` for the session list (LocalIndex, terminal input, queue, waiting, layout) and `Holders(harness.Strict)` for the router (`acprun.SessionLookup`); `discovery.LiveCache` over the registry, with `claude.CommandLineSessions` for Strict's command-line fallback. One source and one table of cases (`internal/harness/live.go`), so the list and the router differ only where it says.
- `harness.SessionStore`: transcript file, recorded cwd, fingerprint; `provider.Claude`.
- `provider.LiveSource` (`LiveSessions(ttl)`: the harness's `harness.LiveSessions`) and `provider.TranscriptRoot` (`TranscriptsDir()`: the transcript directory the search index reads); `provider.Claude`, whose `RegistryDir` and `ProjectsDir` the registry sets from home (`~/.claude/sessions`, `~/.claude/projects`), so cmd holds no Claude paths for them.
- `catalog.Store` (alias `remoteapi.Store`): `harness.SessionStore` plus `Name` (the API's `provider` value), `Sessions` and `ParseTail`; `provider.Claude`. It lives in catalog, not harness, because its types (`history.Session`, `trace.Turn`) may not enter `internal/harness`.

Adding a harness to the remote API: register its provider in `provider.NewRegistry` and implement `catalog.Store` and `provider.LiveSource` on it; `remoteapp.Providers` (`internal/remoteapp/services.go`, `catalog.ProvidersOf` over the registry; used by remote serve, `aimux remote terminal-input check` and `aimux mcp serve`) lists every registry provider (`Local()`, in order) with both, so neither it, remoteapp's composition, catalog nor remoteapi changes. Today only Claude has both, which is also the default (the first entry; `NewProvider` falls back to it when unset): sessions a client creates (`NewProvider`), the router's `SessionLookup` and the chat manager's fingerprint are its, since the ACP adapter is Claude Code's. A non-default provider's sessions are listed, followed and searched, but cannot be continued until the router (`SessionLookup`) and the manager's `Fingerprint` dispatch per provider; that comes with the harness's own ACP adapter. When two providers report the same session id, the first store wins.

The Claude Code implementation of the Composer lives in `internal/harness/claude`, not `internal/provider`: `terminput.NewService` defaults to it, and taking it from provider would make terminput depend on provider and everything it imports. When the Service looks up a Composer per session, provider can expose it as an optional capability and the default can go.

Known exceptions, next steps:
- Error codes and texts name Claude (`not_claude`, "Claude is working"); they are API contract and change with a contract version.
- `settle` and `settleReads` in terminput (the pause between typing and Enter, the reads after typing) are tuned to Claude Code's redraw; they belong on the Composer.
- The package functions `terminput.CheckText` and `CheckMessage` apply Claude Code's rules for their callers (the iTerm2 driver, the chat queue); those callers should ask the session's Composer.
- terminput's package doc, `Target` and `ForegroundCommand` docs still say claude.
- Still Claude-only in the remote API: the hooks installer (`internal/waiting`, `~/.claude/settings.json`), the ACP adapter command (`--adapter`, `defaultClaudeAdapter`), the OpenAPI `provider` enum (`enum: [claude]` in `api/remote-v1.openapi.yaml`, a contract change that comes with the Codex work) and the clients' parsing of Claude Code's message wrappers (`timeline.mjs`, `chatqueue/prompt.go`).

## Single-File Verification

```bash
gofmt internal/agent/agent.go           # Check formatting for one file
go vet ./internal/agent/                 # Vet a single package
go test ./internal/agent/ -timeout 30s -run TestName  # Run one test
```

## Building and Testing

```bash
go build -o aimux ./cmd/aimux    # Build
make test                               # All tests: go test ./... -timeout 300s (30s is load-sensitive)
node --test "clients/web/webapp/*.test.mjs"   # Phone web client (the plain directory form fails on Node 22)
node --test web/src/components/*.test.ts      # Dashboard pure modules (sessionFilter.ts; Node strips the types)
cd clients/ios && xcodegen generate && xcodebuild test -scheme Aimux -project Aimux.xcodeproj -destination 'platform=iOS Simulator,name=<iPhone>'   # iPhone app
make build                              # Build via Makefile
make install                            # Build and copy to /usr/local/bin
```

## Pattern References

- New provider: follow the pattern in `internal/provider/claude.go` and see `docs/adding-a-provider.md` for the full guide
- New TUI view: use `internal/tui/views/agents.go` as a template
- New API endpoint: based on `internal/frontend/web/` existing handlers
- New keybinding: see `internal/tui/app.go` Update() switch for examples

## Adding a New Provider

See `docs/adding-a-provider.md` for the full guide. Summary:
1. Create `internal/provider/yourprovider.go` implementing all 10 Provider interface methods
2. Register in `provider/registry.go` `NewRegistry()` and `config/config.go` `Default()`
3. Add model pricing to `cost/tracker.go`
4. Add tests (compile-time interface check + all methods)

## Dependencies

| Package | Purpose |
|---------|---------|
| `charmbracelet/bubbletea` | TUI framework |
| `charmbracelet/lipgloss` | Terminal styling |
| `charmbracelet/x/vt` | VT emulator for PTY rendering |
| `creack/pty` | Pseudo-terminal creation |
| `go.opentelemetry.io/otel` | OTEL span construction + export |
| `go.opentelemetry.io/proto/otlp` | OTLP protobuf types for receiver |
| `gopkg.in/yaml.v3` | Config file parsing |

## Key Config

```yaml
# ~/.aimux/config.yaml
providers:
  claude:
    enabled: true
  codex:
    enabled: true
  gemini:
    enabled: true
shell: /bin/zsh
otel:
  enabled: true
  port: 4318
export:
  endpoint: "localhost:5001"
  insecure: true
  mlflow:
    experiment_id: "1"
  experiment_id: "1"          # MLflow experiment ID
```
