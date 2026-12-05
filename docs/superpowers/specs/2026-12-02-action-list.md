# From findings to actions (stage 5c)

Status: agreed by the owner, with the changes under Decided. To be built after 5b.

## The problem

The ledger answers "what happened", and findings say what is worth a look. But every finding ends in text to
copy: `aimux upgrade model-proxy`, `openshell sandbox delete <name>`, `aimux cost --by tool`. Some point
only at more data. An insight that does not change what the owner does is decoration.

## The rule

Every item on the System overview's "needs you" list has three parts:

- **Insight:** one sentence, with the figure that matters. Example: `playwright: browser_navigate` failed 14
  of 30 calls this week.
- **Evidence:** the calls behind it, one key away. Example: the Timeline at the failing calls, the session it
  happened in.
- **Action:** what aimux can do about it, previewed, then done on one key. Example: "upgrade the model proxy".

An item with no action aimux can take says what the owner can do and why it can't be done here. It never ends
on "see `aimux cost`".

The "needs you" list holds warnings and failures only (`SystemOverview`, `internal/controller/system_overview.go`);
a finding at note level stays on the Findings page. Actions hang on "needs you" items, so a finding gets an
action only when it can be a warning.

When a new item appears on the list, aimux sends a macOS notification that links to the System overview. There
is no daily digest and no second page.

## The actions, first set

Local actions over a controller function that exists, or one this stage adds where the table says "new".
Reversible ones are applied after one confirmation; the rest are asked twice, naming what cannot be undone.

| Insight (finding) | Action | Controller function | Reversible |
|---|---|---|---|
| A service runs an older build (`services`) | Upgrade it | `UpgradeServices` (rolls back if it does not answer) | yes: the previous build is kept |
| A service's job is under an old name | Move it | `MoveJob` (puts the old job back if the moved one does not answer) | no: a move that succeeded is not undone |
| A sandbox is in Error (`sandboxes`) | Delete the sandbox | new, over `openshell` | no: asked twice |
| A sandbox is in Error (`sandboxes`) | Restart its gateway | new, over `openshell` | no: it restarts every sandbox on that gateway, and the confirmation names them |
| A tool fails often (`failing-tools`) | Open the failing calls; none can be fixed from here | (evidence only) | |

Later, with their own data or decision:
- **An MCP server not called this week** (`unused-servers`). The install's `--skip` only keeps a server
  direct: Claude Code still starts it in every session, so it is no action for this insight. Stopping the
  server for new sessions needs a controller function that disables it in Claude Code's config, and the
  finding is a note today, so it never reaches "needs you".
- **Put the subagent role on a cheaper engine** (`subagent-spend`, over `parts.SetRole` and apply). This waits
  for stage 6, where cost to performance is measured.
- **A permission prompt you keep answering.** Offer the allow rule, which comes from the waiting markers
  once they are in the ledger.
- **Your allowance will run out before it resets.** Offer the switch to another engine; this comes with
  engine budgets.
- **One engine is as good as another for a task kind.** This comes from the eval engine and Stage 6.

## How it works

- `controller.Action{ID, Finding, Label, Preview(ctx) (string, error), Apply(ctx) (Result, error),
  Reversible bool}`. A finding carries zero or more actions; the overview's NeedsYou items carry them through.
- Each NeedsYou item gets an `ID`: the problem it is about, not where it was seen. A service's problem is
  `service:<service id>` (for example `service:model-proxy`), a finding row is `<finding id>:<row name>`
  (for example `sandboxes:dev-1`). Today one stale model proxy is three items: the service's own attention
  (`system_overview.go:73`), the proxy doctor's `build` check (`:97`) and the `services` finding (`:114`). With
  the ID they are one item, and its action is owned by the service's attention, the source that names the
  service; the other two add nothing but their evidence. `aimux findings --fix <id>` and
  `POST /api/actions/{id}` take this ID.
- Preview is a dry run, the same as `--dry-run` or `--check` of the command it wraps. Apply runs it and returns
  what changed. An action that is not reversible needs a second confirmation that names what cannot be undone.
- TUI: on the System overview, `Enter` on an item opens its evidence, and `a` previews its action, then `y`
  applies it. Web: the same, from `GET /api/system/overview` plus `POST /api/actions/{id}` (preview, then
  apply with the preview's digest, so a stale preview is refused). CLI: `aimux findings --fix <id>`.
- Each applied action writes a ledger line (`kind: action`, which finding, what was done, the outcome), so
  "did acting on it help" can be read back later.

## Not doing

- Acting without the owner: no auto-fix, not even for reversible ones, until the owner asks for it.
- Actions that edit a repository or the owner's own files beyond aimux's own keys.

## Decided

- The first set of actions stands, without "put the subagent role on a cheaper engine": that waits for stage 6,
  where cost to performance is measured.
- The digest is a macOS notification, sent only when a new item needs the owner, linking to the System overview.
  No daily ping, and no second page.
- "Stop proxying an unused MCP server" moves to Later: skip does not stop the server, and the finding is a
  note. The sandbox row is split by what each action can undo, and each NeedsYou item gets an ID.

<!-- no-images: a rule, one comparison table and an interface; no flow or architecture to draw -->
