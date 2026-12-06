# Budgets per engine

Status: agreed with the owner on 2026-12-06, after a Codex review (folded in below, "Decided after review"). Stage: 6 (numbers and rules). The first engine expected to use it is Vertex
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
          limit: 300       # money: a number, in the budget's currency
          currency: USD    # optional; USD when left out
          # usd_rate: 0.92 # required when currency is not USD (e.g. EUR): one USD in that currency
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
  budget: {limit: 300, per: month}
  prices:
    claude-opus-5-5: {input: 4.00, output: 20.00, cache_read: 0.20, cache_write: 5.00}  # per M tokens, in the budget's currency
  ```

  An unpriced call is never counted as free: the budget says its spend is incomplete and names the model.
  Under `at_limit: warn` the call is forwarded; under `refuse` it is refused before forwarding, with the price
  entry to add.
- Currency: `currency` is optional and USD when left out. A budget in another currency must give `usd_rate`
  (one USD in that currency, set by the owner and never fetched); without it the settings check names the line.
  The built-in table (USD) is converted with that rate; an engine's own `prices` are in the budget's currency
  and win for their models. `aimux cost` itself stays in USD; each budget line shows its own currency.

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
- Setting one: `aimux engine budget <engine> 300 --per month [--currency EUR --usd-rate 0.92] [--refuse]` and `aimux engine budget
  <engine> --clear`, editing the file as text like the other engine commands (`internal/parts/engines.go`).

## Not doing

- Budgets per model, per session, per role or per person. Per engine first; per model can follow if asked.
- Pricing from a provider's billing API. The price table and the engine's own prices are the source.
- Moving a refused call to another engine on its own. That is stage 4b's fallback, and stays the owner's
  decision.

## Decided after review

From the Codex review (gpt-6.2-astra, 2026-12-06) and the owner's answers:

- Engine spend counts every call on the engine, those with no session id too; the meter shows them as their
  own row instead of leaving them out.
- Each call is priced on its own, then summed: ordinary input is the ledger's input less cache reads and cache
  writes; a long-prompt tier is picked from that one call's full input. Money is rounded only for display.
- Cache writes carry their lifetime where the upstream says it (Anthropic and Vertex report
  `cache_creation.ephemeral_5m_input_tokens` and `ephemeral_1h_input_tokens`; Vertex's global endpoint charges
  Opus 5.5 $5 and $8 a million): the ledger keeps the total and, beside it, the one-hour part
  (`aimux.usage.cache_write_1h_input_tokens`), absent when the answer did not split them (unknown) and zero when
  every write was five-minute; a split that does not add up to the total counts as absent. One-hour writes cost
  twice the input rate. Writes of unknown lifetime are priced at the five-minute rate and the price is a floor
  (`≥`), never guessed upward (second review, 2026-12-06: Claude Code's lifetime varies by setting and role).
- Partial usage (`aimux.usage.partial`): some usage arrived and the final figures (a `message_delta`'s, or a
  whole answer's) never did. A final usage followed by a lost `message_stop` is whole. A failed or cut call's
  tokens are priced: they were billed. Charges the token counts do not show (web search fees, fast mode's
  doubled rates, compaction rounds that report no top-level tokens) are priced where the answer shows them or
  mark the spend incomplete; that is the slice after this one.
- Spend that may be incomplete says so: an unpriced model, a stream that ended before its final usage, a
  ledger that could not be written. The total shows the priced part and what it leaves out.
- A call belongs to the period of its start time.
- Notifications: one claim per engine, period start and threshold (warning share, limit), kept under a lock
  in a state file of its own until the period ends, so each crossing is told once and the 5c watcher's seen
  items (first reading silent, replaced whole) are not reused. The model proxy sends the macOS notification
  after a call on a budgeted engine crosses a threshold (after the answer, never on the forwarding path), so
  the owner hears with only terminals open; `notifications.enabled` is honoured.
- The status line (claude-hud) reads `~/.aimux/budgets.json`, written atomically (0600) by one publisher, the
  stable proxy listener, at start, after each budgeted call and every 2 minutes (which picks up the other
  listener's calls, config changes and a new period): the whole `controller.Budgets` result, with
  `written_at`. A failed refresh keeps the last good reading and its time; the HUD shows `stale <age>` past 10
  minutes and drops an entry at its `resets_at`. The route answer and `GET /api/budgets` stay. The figure is
  named "spend through this engine": Google's bill also counts traffic that did not pass the proxy.
- Spend whose record may be short says so: a proxy whose ledger is off, a failed last write (no gap marks
  it) or a failed refresh never reads as a fresh $0.
- Reports read the ledger's index; a running total in the proxy comes only with `refuse`, seeded from the
  index.
- The owner's own budget: `vertex`, 300 USD a month, warn only.

## Open questions for review (answered above, kept for the record)

1. Is the ledger index fast enough to read on every call, or is an in-memory running total (seeded at start,
   added to after each call) needed? The index counts a day in about 5 ms.
2. `warn` as the default: the owner chose it. A budget that does not stop anything by default must be loud:
   is a line in `aimux cost`, the views and the route answer enough, or should the proxy also add a notice to
   the answer itself?
3. The week starts on Monday everywhere. Is a setting for it worth having?

## Slices

1. Prices. Done: each call priced on its own in the meter and `aimux cost` in money (#308); cache-write
   lifetime and partial usage recorded and priced. Left: the charges the token counts do not show (web search,
   fast mode, compaction), engines' own `prices`, and the TUI cost view, the dashboard's header and `/api/costs`
   on the meter (this closes stage 4c).
2. Budgets. Done: `budget` parsed and checked, `aimux engine budget`, `controller.Budgets`, the lines in `aimux cost` and `aimux engine list`, `GET /api/budgets`. Left: the route answer, the System screens, the HUD file and segment, the notification. As planned: `aimux engine budget`, `controller.Budgets` (spent, limit,
   remaining, when it starts again) in `aimux cost`, `aimux engine list`, the route answer, the TUI System
   view and the dashboard System tab (`GET /api/budgets`); the thresholds as needs-you items and the proxy's
   notification; `~/.aimux/budgets.json` and its claude-hud segment.
3. The proxy enforces `refuse`, writes `budget_reached` lines; end-to-end test with a fake upstream.
