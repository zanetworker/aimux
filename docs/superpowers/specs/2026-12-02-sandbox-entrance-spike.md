# Sandbox entrance, step 0 results

Run on the owner's Mac on 2026-12-02 against the local OpenShell gateway (0.1.7, Podman), image
`localhost/wingman-sandbox:2.1.319`. The entrance was a stand-in: a small forwarder on `127.0.0.1:7386` that
accepted only a random lease, replaced it with the owner's subscription login read from the Keychain on the
host (`wingman-claude-oauth`), added the `oauth-2025-04-20` beta, and forwarded to `api.anthropic.com`. The
sandbox had no provider (`--no-auto-providers`) and one network policy: `host.containers.internal:7386`,
`allowed_ips: [192.168.127.254/32]`, for node and claude.exe.

| Check | Result |
|---|---|
| A wrong lease | 401 from the entrance; nothing forwarded |
| The owner's login added on the host, bare request | Refused by Anthropic (429 `rate_limit_error` while the plan stood at 8% of the week) |
| The same with Claude Code's system line | 200, answered |
| Direct egress from the sandbox with no provider | `curl https://api.anthropic.com` cannot connect (exit 7) |
| `claude -p` in the sandbox with `ANTHROPIC_BASE_URL=http://host.containers.internal:7386` and the lease as `ANTHROPIC_AUTH_TOKEN` | Answered in 5.8 s; the entrance saw only the lease and got 200s from upstream |
| The entrance down for the first 10 s of a call | Claude Code retried and answered after 20.7 s; one request reached the entrance |

What this settles:
- A sandbox reaches a loopback listener on the host through the Podman alias, as the tool gateway does.
- The sandbox needs no credential: the subscription login can live on the host and be added there.
- A subscription login is accepted only for requests that identify as Claude Code. Claude Code always does;
  another harness in a sandbox (Codex) goes to its own engine, as on 7385.
- A proxy restart of about 10 s is ridden out by Claude Code's retries.

Not tested: streaming over long answers, tool use, subagents, and a lease that expires mid-session.
