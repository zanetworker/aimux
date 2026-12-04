# Interactive sandboxes, step 0 results

<!-- no-images: a results table; the design note beside it has the figure -->

Run on the owner's Mac on 2026-12-04 against the local OpenShell gateway (0.1.7, Podman), image
`localhost/wingman-sandbox:2.1.319`, with fake values only. A throwaway sandbox `test-s0` had one provider,
`test-s0-two`, from an endpointless test profile with two credentials (a stand-in login and a stand-in pass),
bound by the sandbox policy to one endpoint on the host, `host.containers.internal:7398`. A listener there
recorded each request's path and `Authorization` header. Everything was deleted afterwards.

The question (Codex's review of the design, finding 1): can the pass reach the entrance as an OpenShell
placeholder, so the sandbox never holds the real value, beside Claude Code's login, which must be the request's
`Authorization: Bearer`?

| Check | Result |
|---|---|
| What the sandbox holds | placeholders only: `openshell:resolve:env:v…_AIMUX_LEASE`, `…_CLAUDE_CODE_OAUTH_TOKEN` |
| The login in `Authorization` | resolved: the listener got the real value |
| The pass in `Authorization` | resolved, whatever `auth_style` its profile declares |
| The pass in the path (`auth_style: path`, `path_template: /l/{credential}/v1/messages`, then `/l/{credential}`) | refused, 403 `credential_placement_mismatch` |
| The pass in a header of its own (`auth_style: header`, `header_name: x-aimux-lease`) beside the login | refused, 403 `credential_placement_mismatch` |
| The pass as a query parameter | refused, 403 `credential_placement_mismatch` |
| A made-up placeholder in the path | refused, 403; nothing forwarded |
| A plain value in the path (no placeholder), as slice 3 sends the pass | forwarded |
| OpenShell's own log of requests (`openshell logs`, OCSF `HTTP:POST`) | a placeholder is written `[CREDENTIAL]`; **a plain value in the path is written in full** |

What this settles:

- In OpenShell 0.1.7 a static credential resolves only in the `Authorization` header. The docs list path,
  query and body placements, and their roadmap table says general profile-driven placement is not current
  behaviour; this run agrees with the roadmap table, not the placement list.
- A request has one `Authorization` header and Claude Code's login needs it (option A, the owner's choice of
  2026-12-02). So the pass cannot be a placeholder beside the login. It reaches the entrance as a plain value.
- A plain value in the path is recorded in full in OpenShell's request log on the owner's Mac. That is true of
  slice 3's profile turns today, not only of interactive sandboxes.

## A pass in a header of our own (suggested by the session that built slice 3)

The same sandbox, the pass no longer a credential: a plain value in `X-Aimux-Lease`, the login still a
placeholder in `Authorization`.

| Check | Result |
|---|---|
| `curl` with both headers | forwarded; the listener got the real login and the pass unchanged |
| Claude Code itself, `ANTHROPIC_BASE_URL=http://host.containers.internal:7398` and `ANTHROPIC_CUSTOM_HEADERS="X-Aimux-Lease: <pass>"` | sent `POST /v1/messages?beta=true` with the login resolved in `Authorization` and `X-Aimux-Lease` as given |
| OpenShell's request log | records the request (`ALLOWED POST …/v1/messages`) and no header: the pass appears nowhere |
| What the policy needs | Claude Code's binary (`…/claude-code/bin/claude.exe`) among the binaries allowed to reach the entrance |

So the pass can travel in a header: out of the address, out of OpenShell's log, beside the login. It is still a
plain value inside the sandbox, readable by processes there, as any value Claude Code sends must be.

Not tested: OpenShell's gateway-side logs beyond `openshell logs <sandbox>`; a body placement
(`request_body_credential_rewrite`), which needs the entrance to read the pass from the request body.
