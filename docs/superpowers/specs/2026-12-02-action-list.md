# From findings to actions (stage 5c)

Status: agreed by the owner on 2026-12-05, with the changes under Decided. Built after 5b.

## The problem

The ledger answers "what happened", and findings say what is worth a look. But every finding ends in text to
copy: `aimux upgrade model-proxy`, `openshell sandbox delete <name>`, `aimux cost --by tool`. Some point
only at more data. An insight that does not change what the owner does is decoration.

## The rule

Every item on the System overview's "needs you" list (and the daily digest, which is the same list once a day)
has three parts:

| Part | What it is | Example |
|---|---|---|
| Insight | One sentence, with the figure that matters | `playwright: browser_navigate` failed 14 of 30 calls this week |
| Evidence | The calls behind it, one key away | the Timeline at the failing calls, the session it happened in |
| Action | What aimux can do about it, previewed, then done on one key | "stop proxying playwright for new sessions" |

An item with no action aimux can take says what the owner can do and why it can't be done here. It never ends
on "see `aimux cost`".

## The actions, first set

Only actions that are reversible, local and already have a controller function:

| Insight (finding) | Action | Controller function | Undo |
|---|---|---|---|
| A service runs an older build (`services`) | Upgrade it | `UpgradeServices` (rolls back if it does not answer) | the previous build is kept |
| A service's job is under an old name | Move it | `MoveJob` | puts the old one back on failure |
| A sandbox is in Error (`sandboxes`) | Restart the gateway, or delete the sandbox | new, over `openshell` | delete has none: asked twice |
| An MCP server was not called this week (`unused-servers`) | Stop proxying it for new sessions | `mcpproxy` skip | unskip |
| Subagent runs that only read or gather spend the most (`subagent-spend`) | Put the subagent role on a cheaper engine | `parts.SetRole` + apply | `ClearRole` |
| A tool fails often (`failing-tools`) | Open the failing calls; none can be fixed from here | (evidence only) | |

Later, with their own data:
- **A permission prompt you keep answering.** Offer the allow rule, which comes from the waiting markers
  once they are in the ledger.
- **Your allowance will run out before it resets.** Offer the switch to another engine; this comes with
  engine budgets.
- **One engine is as good as another for a task kind.** This comes from the eval engine and Stage 6.

## How it works

- `controller.Action{ID, Finding, Label, Preview(ctx) (string, error), Apply(ctx) (Result, error),
  Reversible bool}`. A finding carries zero or more actions; the overview's NeedsYou items carry them through.
- Preview is a dry run, the same as `--dry-run` or `--check` of the command it wraps. Apply runs it and returns
  what changed. An irreversible one (sandbox delete) needs a second confirmation that names it.
- TUI: on the System overview, `Enter` on an item opens its evidence, and `a` previews its action, then `y`
  applies it. Web: the same, from `GET /api/system/overview` plus `POST /api/actions/{id}` (preview, then
  apply with the preview's digest, so a stale preview is refused). CLI: `aimux findings --fix <id>`.
- Each applied action writes a ledger line (`kind: action`, which finding, what was done, the outcome), so
  "did acting on it help" can be read back later.

## Not doing

- Acting without the owner: no auto-fix, not even for reversible ones, until the owner asks for it.
- Actions that edit a repository or the owner's own files beyond aimux's own keys.

## Decided (2026-12-05)

- The first set of actions stands, without "put the subagent role on a cheaper engine": that waits for stage 6,
  where cost to performance is measured.
- The digest is a macOS notification, sent only when a new item needs the owner, linking to the System overview.
  No daily ping, and no second page.
