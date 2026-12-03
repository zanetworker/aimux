# The model proxy's sandbox entrance (stage 4d, phase 2)

Status: the owner agreed to the new route on 2026-12-02, and to option A for credentials (below) after the Codex review. Step 0 passed (`2026-12-02-sandbox-entrance-spike.md`). Slice 2 is built (the entrance, off unless `--sandbox-entrance`).

## The problem

A sandboxed session's model calls leave through its OpenShell provider straight to `api.anthropic.com`
(`internal/profile/compile.go:172`, provider `wingman-claude`; the TUI's compose path injects the host's key,
`internal/compose/adapter.go:238`). Nothing aimux runs is on that path, so the ledger has no record of a sandbox
session: no timeline, no meter, no findings. The sandbox also holds a long-lived credential.

## Done when

A sandboxed session started by aimux appears in `aimux timeline` and `aimux cost` like a host session, with
`aimux.place: sandbox`, its session id and its sandbox, and the sandbox holds no provider credential.

## Design

1. **A second listener.** The model proxy opens a sandbox entrance on `127.0.0.1:7387`, beside 7385 (7386 is the
   dev proxy's port when promoting). It is reached from a sandbox as `host.containers.internal:7387`, as the tool
   gateway's 7390 is. It accepts only a lease, in the address: `/l/<token>/v1/messages`. 7385 is unchanged.
2. **A lease per session.** The launcher makes a token (`NewLeaseToken`) and puts a lease through the proxy's
   control socket (`~/.aimux/model-proxy.sock`, 0600, same-uid peers only, as `gateway.sock`):
   `{session, sandbox, profile, token}`. It is renewed while the session runs (TTL 15 min, renewed every 2 min) and
   deleted when it ends. Since the launcher holds the token, it puts the same lease again after a proxy restart.
3. **Identity comes from the lease, not the request.** The ledger line's session, place, sandbox and profile are
   the lease's. A request whose body or session header names another session is refused.
4. **No login is added or swapped.** A Claude model goes to Anthropic with the login Claude Code itself sends: its
   own setup-token, which reaches the sandbox through its provider as today. A `codex:` model is answered by the
   Codex on the host, with the proxy key the entrance holds; no OpenAI credential enters the sandbox. The sandbox's
   Claude Code gets only `ANTHROPIC_BASE_URL=http://host.containers.internal:7387/l/<token>`.
5. **One way out.** The profile compiler's `model` grant becomes a network policy for 7387 instead of the
   provider's direct `api.anthropic.com` egress. The provider stays, for Claude Code's own login only.
6. **Fronts.** Nothing new: a sandbox session's lines are read by the same Timeline, meter and findings.

## Credentials: why option A

Anthropic's terms allow a Free, Pro or Max subscription login only in Claude Code and Claude.ai; a third party
may not route requests with plan credentials. The first build of slice 2 added the owner's stored login on the
host (the spike needed Claude Code's system line for it to be accepted), which is exactly that. The options:

| Option | Ledger complete | Credential in the sandbox | Terms |
|---|---|---|---|
| A. Claude Code's own login, passed through (chosen) | yes | Claude Code's own setup-token | as on the host today |
| B. An API key or a cloud provider added on the host | yes | none | clean; billed per token |
| C. The owner's login added on the host | yes | none | not allowed |

B stays available as a per-profile choice for sandboxes that should hold no credential at all.

**How Claude Code's own login reaches the entrance under OpenShell** (found on 2026-12-02). An OpenShell provider
does not put the real token in the sandbox: Claude Code gets a placeholder, which the sandbox's proxy replaces with
the token only on requests to the provider profile's endpoints. Sent to the entrance, the placeholder is refused
inside the sandbox (403 `credential_endpoint_mismatch`), and `claude-code-oauth` profiles fix their endpoints to
Anthropic, so a policy cannot bind them elsewhere ("profile endpoints remain the credential boundary"). A policy
can bind an **endpointless** profile's credential to a chosen endpoint (`credential_binding.provider`). So option A
under OpenShell is: a provider for Claude Code's setup-token whose profile declares no endpoints, bound in the
policy to the entrance's endpoint only. The sandbox then holds only a placeholder, OpenShell puts Claude Code's own
login on its requests to the entrance, and the entrance passes it on untouched. Run on 2026-12-03: `aimux sandbox setup` imported the
embedded profile `aimux-claude-login` and created the provider; a sandbox with only that provider, bound to the
entrance, could not reach Anthropic directly (`curl` exit 7), held only a placeholder, and Claude Code answered
through the entrance with its own login, recorded as `sandbox test-entrance · profile spike`.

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

- **Direct egress is dropped** (2026-12-02): a sandbox reaches a model only through the entrance, and the
  launcher refuses to start one when the entrance does not answer or the lease cannot be put, saying so.
- **Option A for credentials** (2026-12-02), above.
- **The profile engine first**, then the TUI's compose launch.

## Review (Codex, 2026-12-02) and what became of it

- Identity must reach every reader, not only the ledger line; conflicting ids refused, absent ones accepted: done
  for the ledger, the session header and the body; the request history and Codex thread reuse read the same
  body, which can now only name the lease's session.
- A subscription login relayed by aimux is not allowed: option A.
- Port 7386 is the dev proxy's: moved to 7387.
- Leases per turn for profile runs, which start one process per turn, and a fresh lease on reconnect for
  compose; renew and delete bound to the lease, not only the session: slices 3 and 4.
- The token must reach the launched process privately, not in argv or shell start files: slices 3 and 4.
- Refuse launches when the lease cannot be put; restore leases after a restart (the launcher holds the token);
  check the providers attached to existing sandboxes: slices 3 and 4.
- First release for Claude Code only, with its `codex:` route; a native Codex CLI in a sandbox needs its own
  integration.

## Not doing

- Sandboxes on another machine or a cluster: `host.containers.internal` is the local podman alias.
- Budgets or limits for sandboxes: they arrive with engine budgets (`2026-12-01-engine-budgets.md`).
- OpenShell's own OCSF audit log as a second source.
