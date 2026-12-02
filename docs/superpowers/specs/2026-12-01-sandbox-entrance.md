# The model proxy's sandbox entrance (stage 4d, phase 2)

Status: the owner agreed to the new route on 2026-12-02. Step 0 passed (`2026-12-02-sandbox-entrance-spike.md`). Codex review pending.

## The problem

A sandboxed session's model calls leave through its OpenShell provider straight to `api.anthropic.com`
(`internal/profile/compile.go:172`, provider `wingman-claude`; the TUI's compose path injects the host's key,
`internal/compose/adapter.go:238`). Nothing aimux runs is on that path, so the ledger has no record of a sandbox
session: no timeline, no meter, no findings. The sandbox also holds a long-lived credential.

## Done when

A sandboxed session started by aimux appears in `aimux timeline` and `aimux cost` like a host session, with
`aimux.place: sandbox`, its session id and its sandbox, and the sandbox holds no provider credential.

## Design

1. **A second listener.** The model proxy opens a sandbox entrance on `127.0.0.1:7386`, beside 7385. It is
   reached from a sandbox as `host.containers.internal:7386`, as the tool gateway's 7390 is. It accepts only a
   lease token, never the proxy key or a caller's own login. 7385 is unchanged.
2. **A lease per session.** Whoever starts the sandboxed session (the profile engine, `profilerun`, and the
   TUI's compose launch) mints a token (`toolgateway.NewToken`, 32 random bytes) and puts a lease through the
   proxy's control socket (`~/.aimux/model-proxy.sock`, 0600, same-uid peers only, as `gateway.sock`):
   `{session, sandbox, profile, engines allowed, expires}`. It is renewed while the session runs (TTL 15 min,
   renewed every 2 min, as the gateway's) and deleted when it ends.
3. **Identity comes from the lease, not the request.** The ledger line's session, sandbox and profile are the
   lease's. A request whose `metadata.user_id` names another session is refused, so a sandbox cannot write
   lines as another session.
4. **The credential stays on the host.** For Anthropic the entrance adds the owner's login from the host
   (the Keychain item the provider is made from today) before forwarding; Codex is answered as on 7385. The
   sandbox gets `ANTHROPIC_BASE_URL=http://host.containers.internal:7386` and the lease as
   `ANTHROPIC_AUTH_TOKEN`, nothing else.
5. **One way out.** The profile compiler's `model` grant becomes a network policy for 7386 instead of the
   provider's `api.anthropic.com` egress, and the provider is dropped (`--no-auto-providers`, no
   `wingman-claude`). A sandbox can then reach a model only through the entrance.
6. **Fronts.** Nothing new: a sandbox session's lines are read by the same Timeline, meter and findings.
   `controller.TimelineNoRecord` and `TimelineUnavailable` (#248) are removed once both launchers use it.

## Step 0

Run on 2026-12-02 and passed: Claude Code in a sandbox with no provider answers through a host listener, the owner's login added on the host is accepted (Claude Code identifies itself, which a subscription login requires), and a 10 s outage of the entrance is ridden out. Results: `2026-12-02-sandbox-entrance-spike.md`.

## Slices

1. Step 0: done.
2. The entrance: listener, lease store, control socket, identity from the lease, refusals. Tests against a
   real listener and a real socket.
3. The profile engine uses it; the compiler emits the 7386 policy and drops the provider.
4. The TUI's compose launch uses it.
5. Remove the stopgap notes; docs; the roadmap's 4d row.

## Decided

- **Direct egress is dropped** (the owner agreed to the new route on 2026-12-02): a sandbox reaches a model only
  through the entrance, and the launcher refuses to start one when the entrance does not answer, saying so.
- **The profile engine first**, then the TUI's compose launch.

## Not doing

- Sandboxes on another machine or a cluster: `host.containers.internal` is the local podman alias.
- Budgets or limits for sandboxes: they arrive with engine budgets (`2026-12-01-engine-budgets.md`).
- OpenShell's own OCSF audit log as a second source.
