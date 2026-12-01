# A Vertex engine

Status: draft for review; not reviewed by Codex yet (its quota ran out mid-review on 2026-12-01). Stage: 3's
follow-on, a further engine by choice. Uses [budgets per engine](2026-12-01-engine-budgets.md).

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

## Slices

1. The replay check above, written down as evidence.
2. The engine behind a flag on a dev proxy: settings, routing, rewrite, token source, ledger line; tests with
   a fake upstream that checks path, body and that no caller credential reaches it.
3. Doctor checks and the picker row.
4. With budgets slice 3: the budget enforced on Vertex.
