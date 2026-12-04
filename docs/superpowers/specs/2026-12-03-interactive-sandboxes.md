# Interactive sandboxes through the entrance (stage 4d, phase 2, slice 4)

Status: the owner agreed on 2026-12-04 to the pass in an `X-Aimux-Lease` header with a 60 s lifetime, after step 0 (`2026-12-04-interactive-sandbox-step0.md`) found that OpenShell 0.1.7 resolves a placeholder only in `Authorization`, and a second Codex review. Slice 1 (the core and `aimux claude --profile`) is built; the TUI's launcher is next. He agreed on 2026-12-03 to: a pass that lives while aimux is attached (option A),
his Claude plan paying through the entrance until the Vertex engine exists, his folder copied in, and
`claude --profile <sandbox profile>` opening a sandbox for the current folder with changes coming back as a diff
he approves. This note is how, and what it changes.

![Today a TUI sandbox carries your credentials and calls the model directly; with slice 4 it holds none, calls the entrance with a pass, and every call is recorded](assets/interactive-sandboxes.png)

## What is there today

The TUI's sandbox launch (`internal/compose`, `:new` with the `openshell` environment) creates a sandbox from
OpenShell's default policy plus one endpoint for telemetry, and attaches the TUI with `openshell sandbox
connect`, which opens a shell inside. Claude Code reaches a model with the owner's credentials: his
`ANTHROPIC_API_KEY` or token written into the sandbox's `.bashrc`, or Vertex through the gateway's
`inference.local`. The folder the owner picks is accepted and dropped (`_ = dir`). None of its model calls
reach the ledger.

The profile engine (slice 3) already does it right for one-command turns: a policy compiled from a profile,
with the model endpoint at the entrance and Claude Code's login bound to it, a pass (lease) put for the turn
and delivered on the wrapper's stdin.

## The design

**An interactive sandbox runs under a sandbox profile.** The entrance and the login's binding exist only in a
policy compiled from a profile (`profile.Compile` with `GatewayAddr.EntrancePort`). So the launch takes a
profile whose `runs` is `sandbox`: `claude --profile research`, the TUI launcher's Profile row (which offers
sandbox profiles when the environment is `openshell`), the dashboard's dialog. With the entrance off, a launch
with no profile keeps today's path unchanged. With the entrance on, a launch with no profile is refused with
"choose a sandbox profile", never started on the old path with credentials inside.

**One sandbox per profile and folder, reused.** Named from the profile and a short hash of the folder, within
OpenShell's 19 characters, and kept apart from the profile engine's `aimux-<profile>` sandboxes, which serve
Wingman's turns. The first launch creates it and uploads the folder (`openshell sandbox upload`, honouring
`.gitignore`). On detach it is stopped, not deleted, so the next launch for that folder starts it again and
`claude -c` inside carries on. `aimux sandbox list` shows them; `aimux sandbox delete` removes one.

**The pass.** The attaching process makes a lease token (`modelproxy.NewLeaseToken`) and puts the lease
`{session, sandbox, profile}` over the proxy's control socket before attaching. A put that fails refuses the
attach, saying why. It renews every 10 seconds while attached (a restarted proxy has lost every lease; Claude
Code retries for 10 to 20 seconds), re-puts on `ErrUnknownLease`, and deletes on detach. A new attach makes a
new token, so a pass never outlives the attach that made it.

**Delivering the pass without argv or a shell file.** The address carries the token
(`http://<entrance>/l/<token>`). Before attaching, aimux writes it with `openshell sandbox exec` reading the
address from stdin into `~/.aimux/model` (mode 0600) inside the sandbox. A line in `/etc/profile.d` exports
`ANTHROPIC_BASE_URL` from that file at shell start; the line holds the file's name, never the address. Each
attach rewrites the file before the shell starts. The `.bashrc` writes of credentials go away.

**Who attaches.** The TUI, while its sandbox pane is open. `aimux claude --profile <sandbox profile>` stays
the parent of `openshell sandbox connect` (it does not replace itself, as it does for the host) so it can renew
the pass, and deletes it when the connect ends.

**Changes come back as a diff.** `aimux sandbox diff <sandbox>` downloads the workspace into a temporary folder
and shows the difference against the owner's folder; `aimux sandbox apply` writes it, after he says yes. Never
automatic.

**Telemetry** keeps its endpoint, now in the compiled policy.

## Done when

`claude --profile research` in a folder opens a sandbox with that folder in it; a prompt there shows in
`aimux timeline` with `place: sandbox`, the sandbox and the profile; the sandbox's environment, files and
OpenShell providers hold no Anthropic key or token; detaching, then `claude --profile research -c`, carries on
the same conversation; with the proxy stopped, the launch is refused with the reason.

## Slices

1. The compose launch compiles a sandbox profile, attaches `aimux-claude-login`, puts and renews the pass,
   delivers it by file, uploads the folder; the TUI's launcher offers sandbox profiles for `openshell`.
2. `aimux claude --profile` for both kinds of profile (host: as `aimux spawn`; sandbox: create or start the
   folder's sandbox and attach this terminal), and `aimux profile list` carrying each profile's meaning.
3. `aimux sandbox diff` and `apply`.

## Not doing

- Vertex through the entrance: waits for the Vertex engine.
- Sharing a sandbox between Wingman's turns and an interactive session.
- Syncing changes back continuously.

## Review (Codex, 2026-12-03) and what becomes of it

1. **The pass in a file is a bearer token every process in the sandbox can read**, kept by shells and tmux
   started before a rewrite, missed by a non-login shell, blocked by a read-only `/etc`, and possibly recorded
   by OpenShell's telemetry in the URL path. Changed: the pass becomes a per-sandbox OpenShell provider
   credential. The sandbox holds only its placeholder, in the entrance address; OpenShell rewrites the
   placeholder to the real token on the way to the entrance, as it does for the login. To check live first (step
   0 of this slice): that 0.1.7 rewrites a placeholder in a URL path, alongside the login's binding, and that
   `entranceAddr` can accept the placeholder's shape.
2. **Leases are keyed by session**: `Renew` and `Delete` take a session id, so a stale pane can renew or revoke
   its successor's pass. Changed: one attach per sandbox at a time (a lock across processes); renew and delete
   take the token. This changes `internal/modelproxy`'s lease API (an open P2 from slice 3, agreed with the
   session that built it).
3. **The TUI does not use `connect`**: it runs `openshell sandbox exec --tty -- bash -l`. Changed: both the TUI
   and `aimux claude --profile` run Claude Code itself (`exec --tty -- claude --session-id <id>`) and supervise
   it; a reconnect runs `claude --resume <the same id>`, never bare `-c`, which may pick another transcript whose
   session the entrance refuses (403).
4. **Uploading the folder carries secrets** (a tracked `.env`; everything outside git), and a diff against the
   live host folder turns the owner's own edits since into reversions. Changed: folder import and keeping the
   sandbox move to their own slice, with secrets excluded, a size cap, the uploaded baseline recorded, and the
   diff taken against that baseline and checked against the host before applying.
5. **No new profile is needed for the first slice**: compile `research`, with auto-providers and Vertex off,
   and check the attached providers on reuse.
6. **Cut the first slice to one fresh Claude session** in the TUI under `research`, with its ledger identity
   checked and its pass revoked on detach.

## Slices, after the review

1. Step 0, live: a placeholder rewritten in a URL path by OpenShell 0.1.7, with the login bound beside it.
2. One fresh interactive session: the TUI and `aimux claude --profile research` run Claude Code in a new
   `research` sandbox through the entrance; the pass is a provider credential, renewed and revoked by token,
   one attach at a time; detach revokes it; the session is in `aimux timeline` with `place: sandbox`.
3. The folder and keeping the sandbox: upload without secrets, the baseline recorded, stop on detach, resume
   by id.
4. `aimux sandbox diff` and `apply` against the baseline.
5. Other sandbox profiles in the pickers, once interactive launches honour a profile's tool grants and settings.

## Questions for the owner

1. With the entrance on, a TUI sandbox launch with no profile is refused. Today's "everything allowed" sandbox
   has no builtin equivalent; `research` allows the model and the read-only web, nothing else. Is a builtin
   sandbox profile that reaches the whole web (but holds no credential) wanted for day-to-day sandboxed work?
2. One sandbox per profile and folder, stopped on detach: fine, or deleted on detach unless asked to keep?
</content>
</invoke>
