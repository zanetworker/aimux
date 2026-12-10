# Upgrading remote serve with `aimux upgrade`: what it needs

<!-- no-images: a list of requirements; the flow is the existing upgrade, described in upgrading-services.mdx -->

**Status: proposal for the owner to decide.** Nothing here is built. Today `aimux status` shows remote serve
(`com.aimux.remote-serve`) with its build and flags it when it is older than the CLI, with the fix
`launchctl kickstart -k gui/$(id -u)/com.aimux.remote-serve`. `aimux upgrade` lists it under the services it does
not move, like the tool gateway.

## Why it matters

Remote serve ran a three-day-old build after `parts.inference-proxy.engines.<name>.budget` was added to
`~/.aimux/config.yaml`. The old build read the file as having a problem, so `internal/profilerun` refused every
sandbox profile turn with `profile_unavailable`, and nothing said why. The status row now makes the stale build
visible. Moving remote serve to its own copy and restarting it from `aimux upgrade`, as the model proxy, the MCP
proxy and the collector are, would close the loop. Three review rounds showed that a safe restart of remote serve
needs more than those three services do. The requirements below come from those findings.

## Requirements

### 1. The Wingman fallback must not win the restart gap

When nothing answers on the Wingman socket, `browserhost.Relay.connect` takes `<socket>.lock` and starts
`aimux remote serve --local-only`. A launchd restart of the full serve leaves a gap in which the socket does not
answer. If a panel reconnects in that gap, the fallback takes the socket, and `remoteapp.Server.Run` then refuses
to start the full serve (`localOnlyOwnerError`), and the rollback too. The phone and web API stay offline while
Wingman keeps the fallback busy. This happens on any launchd restart, not only an upgrade.

A fix has to cover all of these:

- **Join the relay's lock.** The full serve takes `<socket>.lock` before it decides who owns the socket, checks
  ownership again once it holds the lock, and keeps the lock until its own socket listens. A fallback cannot then
  start in the gap.
- **Wait for the fallback's process to end, not its socket.** If a fallback already holds the socket, it is not
  enough that the socket stops answering. `http.Server.Shutdown` closes the listener first, and the serve's
  background jobs (the chat queue among them) still run after that. `chatqueue.Store` keeps its own in-memory
  copy of `remote-queue.json`, so a second process opening it early can lose a queue change. Wait for the old
  process to exit, or for a lock it holds for its whole life, before opening shared state.
- **Prove the full serve can start before stopping the fallback.** Resolve the full-only settings (allowed
  logins, Tailscale host names, device login) and reserve the TCP listener before signalling the fallback. If the
  port is taken or the host name lookup fails, the working fallback and its turn stay as they were.
- **Say what a takeover ends.** A Wingman turn running in the fallback ends. That is a change for Wingman users
  and belongs in the Wingman guide.

A tested attempt (SIGTERM to the fallback, then wait for the socket to close) was reverted because it met the
first requirement only partly and missed the other three.

### 2. Socket-only jobs

A `com.aimux.remote-serve` job may run `remote serve --local-only`. It has no TCP listener, so the status probe
can never see it, and an upgrade would restart a healthy job, wait for an answer that cannot come, and roll it
back, ending its turns twice. Before touching the job, read its arguments (`mcpproxy.ReadPlistArgs`). Then either
check the restart over the Wingman socket (`GET /v1/health` as a local client, with `localOnly` and a start
time) or skip the job with a note.

### 3. Who may read the job file

A remote serve job can carry secrets in `EnvironmentVariables` (for example the variable
`remote_access.push.ntfy.token_env` names). The first upgrade rewrites the job file to point at the service's own
copy. `mcpproxy.writePlist` writes a new file with mode `0644` and renames it over the old one. The rewrite must
keep everything that decides who can read the file, or refuse to write:

- **Mode:** keep the existing file's mode. A new file still gets `0644`.
- **Owner and group:** chown the temporary file to the original uid and gid before the rename, as
  `internal/jsonedit` does. On macOS a new file takes its folder's group, so without this a `0640` job changes
  hands. If the owner cannot be kept, do not write.
- **ACLs:** a macOS file can carry an ACL (for example a deny entry) beyond its mode. Copy it to the new file, or
  refuse to rewrite a file that has one. A new inode drops it otherwise.

`writePlist` is shared with the MCP proxy's job, so these rules apply to it too. They only make it stricter.

### 4. Rollback to a build without `/healthz`

`/healthz` is new. A build from before it answers that request with 403 (its Host check), so the probe gives no
start time. `controller.waitUpgraded` needs a start time after the restart even for a rollback. A failed first
upgrade therefore waits out the timeout, reports that putting the previous build back failed even when launchd
did restart it, and leaves the `.aimux-moved-from` note behind. A legacy rollback needs its own check: a fresh
launchd process (pid and start time from `launchctl print`) running the program the job names. A 403 alone does
not identify the process.

### 5. A serve started by hand

A full serve started by hand can be on an older build. Its fix must be a manual restart, and the System screen
must not offer an upgrade action, since there is no job to restart. Today the fix is the `launchctl kickstart`
line and no upgrade action is offered for remote serve at all, so this only matters once upgrade moves it.

### 6. Tests

- Restart and rollback tests run a real process (a disposable launchd job, or a subprocess of the test binary
  that is a real `remoteapp.Server`), not an HTTP handler swapped in place.
- The handoff test holds the relay's lock from a second process and races a fallback start against the full
  serve's start.
- The job-file tests cover mode, group, an ACL, and an owner that cannot be kept.

## Open questions for the owner

- Should a full serve take over from a running fallback at all, given that it ends that fallback's turn? The
  alternative is to wait while the fallback is busy, up to a limit, then take over.
- Should `aimux setup` manage the job (the phone access part listing `remote-serve`) in the same change, or later?
