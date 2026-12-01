# Budgets per engine

Status: draft for review. Stage: 6 (numbers and rules). The first engine expected to use it is Vertex
([its spec](2026-12-01-vertex-engine.md)).

<!-- no-images: a settings shape and one rule; the flow fits in a text block -->

## Why

A backend that is paid per call can spend a month's money in a day. Measured on one owner's ledger: a heavy
day of Claude Code through the proxy read 482 M input tokens (96% from cache) and wrote 2 M; at Opus 5.5 list
prices that is about $224. Nothing in aimux today says how much an engine has spent this month, or stops it.

aimux is an open source tool, so the budget is a setting anyone can put on any engine, with any limit. Nothing
about one person's employer, country or plan goes in the code.

## What exists (checked on main, 0f43d887)

- Engines are named entries in the `parts:` section of `~/.aimux/config.yaml`, each with `type`, `auth`,
  `url` and a key reference (`internal/parts/settings.go:87`).
- Every model call through the proxy writes a ledger line with its engine, model and token counts, cached
  parts apart (`internal/modelproxy/ledgerline.go:90-110`). The ledger's index answers "what happened in a
  period" (`internal/ledger/index`).
- `internal/cost/tracker.go` prices models per million tokens; `cost.Priced` says whether a model has a price.
- The proxy already reports, and never acts on, a plan limit (`on_limit: report`).

## The setting

```yaml
parts:
  inference-proxy:
    engines:
      vertex:
        type: vertex
        budget:
          limit: 250 USD   # money: a number and an ISO currency code
          per: month       # day | week | month
          warn_at: 80%     # optional; default 80%
          at_limit: warn   # warn (default) | refuse
      codex:
        budget:
          tokens: 50M      # tokens: input + output, cached reads included; M and k allowed
          per: week
```

- A budget has exactly one of `limit` (money) and `tokens`. Both, or neither, is a problem the settings check
  names, as every other mistake in that file is named today.
- `per` is a calendar period on the machine's local clock: a day from midnight, a week from Monday, a month
  from the 1st. No rolling windows: a period someone can read off a calendar is the one they can plan with.
- An engine with no `budget` behaves as today. No engine has a default budget.
- Prices: a money budget uses the price table, and an engine may say its own prices for its models, since a
  gateway or a cloud may not charge the public list price:

  ```yaml
  budget: {limit: 250 USD, per: month}
  prices:
    claude-opus-5-5: {input: 4.00, output: 20.00, cache_read: 0.20, cache_write: 5.00}  # USD per M tokens
  ```

  A money budget on an engine with a model that has no price refuses that model's calls and says which model
  has no price. It never counts an unpriced call as free.
- Currency: one currency per budget. Prices are in the budget's currency; aimux converts nothing.

## The rule

```text
call arrives ─► engine chosen ─► the engine has a budget?
                                   no  ─► forward, as today
                                   yes ─► spent this period (ledger index, kept in memory, refreshed per call)
                                           spent <  warn      ─► forward
                                           spent >= warn      ─► forward; the views say so
                                           spent >= limit and at_limit: warn   ─► forward; the views say so
                                           spent >= limit and at_limit: refuse ─► refuse before forwarding
```

- The check runs before a call is forwarded. A call's cost is known only once it has answered, so a budget
  can be passed by the calls in flight when it is reached. The documentation says so; aimux does not promise a
  hard stop, and does not estimate a call's cost in advance.
- A refusal is an answer the harness shows as an error, never a server error it retries: HTTP 400,
  `invalid_request_error`, with the engine, what was spent, the limit, when the period starts again, and the
  two ways out (switch model, or raise the budget). Claude Code shows the text; `/model` moves to another
  engine.
- A refused call writes a ledger line with outcome `budget_reached` and no tokens, so the record shows it.
- Spend counts every role on the engine: main conversation, subagents and background calls.
- Which calls count: those the ledger's `Count` counts, by its existing rules, so the budget and `aimux cost`
  never disagree.

## Where it shows

One controller function, read by every front:

- `controller.Budgets(index, settings, now)`: per engine with a budget, spent, limit, unit, share, state
  (`ok`, `warn`, `reached`), and when the period ends.
- CLI: `aimux cost` prints a line per budget above its table; `aimux engine list` shows each engine's budget.
- TUI: the System view's engines section. Dashboard: the System tab, over `GET /api/budgets`.
- `aimux model proxy route --json` carries the budget of the engine the shell's model goes to, so a status
  line can show it.
- Setting one: `aimux engine budget <engine> 250 USD --per month [--refuse]` and `aimux engine budget
  <engine> --clear`, editing the file as text like the other engine commands (`internal/parts/engines.go`).

## Not doing

- Budgets per model, per session, per role or per person. Per engine first; per model can follow if asked.
- Pricing from a provider's billing API. The price table and the engine's own prices are the source.
- Moving a refused call to another engine on its own. That is stage 4b's fallback, and stays the owner's
  decision.

## Open questions for review

1. Is the ledger index fast enough to read on every call, or is an in-memory running total (seeded at start,
   added to after each call) needed? The index counts a day in about 5 ms.
2. `warn` as the default: the owner chose it. A budget that does not stop anything by default must be loud:
   is a line in `aimux cost`, the views and the route answer enough, or should the proxy also add a notice to
   the answer itself?
3. The week starts on Monday everywhere. Is a setting for it worth having?

## Slices

1. Settings: `budget` and `prices` parsed, checked and listed; `aimux engine budget`. No enforcement.
2. `controller.Budgets` over the ledger index; shown in `aimux cost`, `aimux engine list`, the route answer.
3. The proxy enforces `refuse`, writes `budget_reached` lines; end-to-end test with a fake upstream.
4. TUI System view, dashboard System tab, `GET /api/budgets` with handler and smoke tests.
