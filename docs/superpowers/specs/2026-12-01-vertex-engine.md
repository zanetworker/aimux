# A Vertex engine

Status: approved by the owner on 2026-12-05, after Codex's review (gpt-6.2-astra, on main 278682b: sound, with
the changes folded in below, "After the review"); his answers are under "Decided". Stage: the Vertex engine row of the roadmap
(owner's order of 2026-12-05: after 4d, before stage 6). Budgets are not part of the first build.

<!-- no-images: the request path fits in a text block -->

## Why

Claude models are also sold through Google Vertex AI, billed to a Google Cloud project. Someone with Vertex
access, through an employer or their own project, can use it as another engine: a session picks
`vertex:<model>` in `/model` beside the Anthropic and Codex rows, and the call is recorded like any other.

## What exists (checked on main, 0f43d887)

- Engines: Codex (`codex:`), Anthropic passthrough on the caller's own login (`internal/modelproxy/anthropic.go`),
  named Messages-API upstreams with a key (`internal/modelproxy/upstreams.go`). Chosen by model prefix and
  credentials in `chooseEngine` (`internal/modelproxy/engines.go:249`).
- `modelproxy.RouteOf` treats `CLAUDE_CODE_USE_VERTEX` as another provider: a shell in Claude Code's own
  Vertex mode does not go through the proxy (`internal/modelproxy/route.go:19`).
- `golang.org/x/oauth2` is already an indirect dependency (`go.mod:103`).

Checked against Vertex on 2026-12-01: a one-token `rawPredict` to `claude-opus-5-5` and `claude-opus-5` in a
project with both enabled, region `global`, application-default credentials, answered HTTP 200 with the model
named in the answer. In that project an organisation policy refused the count-tokens model, so `count_tokens`
cannot be passed through as a Vertex call there.

## The design

```text
/model vertex:claude-opus-5-5
  └─► proxy: prefix "vertex:" ─► vertex engine
        ├─ model moves from the body into the path:
        │    {base}/v1/projects/{project}/locations/{region}/publishers/anthropic/models/{model}:streamRawPredict
        │    (:rawPredict when the request does not stream)
        ├─ body: "model" removed, "anthropic_version": "vertex-2023-10-16" added
        ├─ auth: a Google token from application-default credentials, refreshed by the proxy;
        │        the caller's Claude login and the proxy key never leave the machine
        ├─ budget: checked before forwarding (budgets spec)
        └─ the answer streams back unchanged (Vertex answers in the Messages API's own events)
  ledger: engine "vertex", model as named, tokens read by the existing usage reader
```

Settings:

```yaml
engines:
  vertex:
    type: vertex
    project: my-gcp-project
    region: global
    budget: {limit: 250 USD, per: month}
```

- Credentials: the proxy key is required to reach this engine, as for a named upstream. A caller's own Claude
  login is not enough: it is not what pays for Vertex.
- The Google token is never written to the ledger, the request history or a log line.
- `aimux model proxy doctor` checks the engine: credentials present and refreshable, and the project answers.
  It never makes a model call.
- Picker: a `vertex:` row needs the model's context window; the settings may state it (`models:` already
  names models), or it comes from what a status line reported.

Rejected: Claude Code's own Vertex mode pointed at the proxy (`CLAUDE_CODE_USE_VERTEX=1`,
`ANTHROPIC_VERTEX_BASE_URL`). A shell in that mode sends every model to Vertex, so it cannot mix engines in
one picker.

## The first thing to find out

Claude Code sends `anthropic-beta` headers and newer body fields that the Anthropic API accepts and Vertex may
refuse. Before building: capture one real Claude Code request (a tool call, thinking on, caching on), send it
to Vertex, and record which headers and fields it refuses. That decides whether the engine passes requests
through or filters them, and with what list.

## Open questions for review

1. A session that moves between `vertex:claude-opus-5-5`, plain `claude-opus-5-5` and `codex:` in one
   conversation: do thinking blocks signed by one provider fail on the other? Does the engine need to drop or
   keep them?
2. `count_tokens`: answer it locally (the proxy's own estimate, as for Codex today) or try Vertex's endpoint
   where it is allowed?
3. Model IDs: Vertex may name a model with an `@version`. Map, or require the setting to say the exact ID?
4. Region: one per engine, or one per model?

## After the review

What the review changed, and the answers to the four open questions. Where this section and the design above
disagree, this section holds.

**Where a request is routed.** A `vertex:` model is dispatched through the configured engine table before the
named-upstream and Codex paths (today `serveNamedUpstream` refuses an unknown prefix and a key-only request goes
to Codex, `internal/modelproxy/http.go:111`), on both `/v1/messages` and `/v1/messages/count_tokens`, and also
when the Anthropic engine is off. The adapter is chosen by the engine's configured `type`, not its name: a
Messages upstream already named `vertex` keeps going where it goes today.

**The request to Google is built fresh.** The Anthropic forwarder copies the caller's headers and query
(`anthropic.go:90`); Vertex does not. A fixed Google host for the configured location, the model as one
validated path segment, `anthropic_version: vertex-2023-10-16`, the supported `anthropic-beta` values in one
header, and a bearer from the Mac's application-default credentials, refreshed by the proxy. The caller's Claude
login, the proxy key, a lease, cookies and any caller-set Google billing header never leave the machine. A safe
part of Vertex's error reaches Claude Code, so it can recover (for example a feature the endpoint does not
take). The answer streams back through the existing copier, so usage is read as today.

**Who may use it.** On this machine, the proxy key (as for a named upstream); a caller's own Claude login is not
enough, since it is not what pays for Vertex. Sandboxes may not, at first: the entrance refuses every prefix but
`codex:` today, and allowing `vertex:` there would give every live lease the corporate project. Later, a profile
or lease granted that engine by name, checked before the key is added.

**Where a session's calls go.** Choosing `vertex:` for the main conversation does not move everything: a pinned
subagent stays on its engine, an unpinned one follows the subagent default, and background calls follow their
own rules ([roles evidence](2026-11-26-roles-and-limits-evidence.md)). Before `claude-vertex` is retired, one real
session is checked call by call: the first prompt, a tool continuation, a subagent, compaction and the
background calls. A session started on `vertex:` keeps every call it makes on that engine (decided below). A Vertex model that does not answer gives an error that says so; aimux never
moves a call to another payer by itself.

**The picker.** A model configured for the Vertex engine gets its row on first launch, with the context window
the settings state, even with no ledger history (today `PickerLineup` needs a known window of at least 100k and
drops unused models, `internal/controller/picker.go:62`). The proxy's health lists the engine by name.

**The ledger.** One line per inference attempt: the engine's name, the model as requested (`vertex:<id>`), the
model the answer names, the project and the endpoint location (`global` names the endpoint, not where it ran),
session, role, outcome and known usage. A failed token refresh is an attempt with an outcome and no served
model. Two fixes come first: `ledgerModel` erases a whole name that contains `@` (`ledgerline.go:68`), and an
empty served name passes as a match in doctor (`served.go:18`). A proxy whose ledger is off (it could not open its file
at start: another proxy holds it, or the folder cannot be written) still answers Vertex calls; health and doctor
already say the ledger is off, and doctor reports any later gap (decided below).

**Doctor.** Checks, without a model call, that the running proxy (in its launchd context) gets and refreshes a
token, and shows the project and location; then the last successful inference for that target, or "model access
not verified yet". A metadata read that succeeds does not prove model access, and a refused count model does not
disprove it (as on 2026-12-01). It also says when this shell still goes to Vertex directly.

**Budgets** wait for the budgets work: the ledger's input already includes cache reads and writes, so a price
must subtract them first, five-minute and one-hour cache writes can differ in price, and calls with no session
must still count. Until then the `budget` key is refused, not ignored.

**The four questions.**

1. Thinking blocks: passed through unchanged (blocks, signatures, order, tool ids). Anthropic documents that a
   block from an incompatible account or model is left out of that request, while changing a signed prefix can
   give a 400. Codex already leaves thinking out. The owner's own round trip (his login, then Vertex, then Codex,
   then Claude) is what the replay check proves.
2. `count_tokens`: answered locally for the first build, marked as an estimate and kept out of billed usage. The
   owner's project refused the count model; Google's own count endpoint needs a separate grant and can come later.
3. Model IDs: the exact publisher id (`claude-opus-5-5`, or an exact `@version`), one path segment, with friendly
   names in `models:`. The requested and the served model are kept apart in the ledger.
4. Region: one project and location per named engine. Another location is another named engine, so payer,
   residency and budget show in the picker and the ledger. A failed regional call never falls back to `global`.

## Slices

1. **The replay check**: done on 2026-12-05 ([results](2026-12-05-vertex-replay.md)): the rewrite works, the
   cache hits, signed thinking crosses providers, and one beta Vertex refuses must be dropped by the engine.
   As planned, written down as evidence, on the owner's Claude Code build and his project, in a
   throwaway conversation, against Claude Code's own Vertex mode as the control: a tool round trip, thinking, a
   cache write then a cache hit, a streamed and a non-streamed answer, a signed continuation in both directions
   and back after a Codex turn, and where a subagent's call goes. Shapes, field names, statuses and counts only;
   no credentials and no conversation content. A final 200 is not enough: Claude Code may retry without the
   thinking.
2. **One engine on this machine**: built, apart from its last two pieces, and checked live on 2026-12-05 (a
   session through a test proxy on the owner's project: a tool round trip, the refused beta learned, a cache
   hit, every call under the engine's name). Left: the first-launch picker row with its window, and a
   session's side calls and subagents kept on the engine (one payer per session).
   As planned: settings (`type: vertex`, project, location, models with windows), routing,
   the fresh request, local counting, the ledger fixes and lines, the first-launch picker row. Tests with a fake
   Google origin that checks the path, body and headers, and that no caller credential reaches it, plus the
   credential matrix (proxy key, key in the base URL with a Claude login, a Claude login alone, a wrong key).
3. **The cutover check** on one real session, call by call, then `claude-vertex` and `claude-sub` go.
4. **Doctor.**
5. Later: a sandbox granted the engine; budgets enforced (with the budgets work).

## Decided (the owner, 2026-12-05)

1. **One payer per session.** A session started on `vertex:` keeps every call it makes on that engine:
   subagents, background calls and compaction, unless the owner picks another model himself.
2. **Vertex calls are not refused while the ledger is off.** The ledger is off only when the proxy could not
   open its file at start; health and doctor say so, which is where it is caught.
3. **On this machine first.** Sessions started on the Mac (a terminal, the TUI, the dashboard) can pick
   `vertex:` models. A sandboxed session cannot: its calls come through the entrance, which refuses `vertex:`,
   so it uses Claude on the owner's own login or `codex:`. Google credentials stay on the Mac, and no sandbox can
   spend the corporate project by default. Later, a profile can be granted the engine by name, checked before
   the call leaves the proxy.
4. **The replay check** may make a few small calls on the corporate project.
