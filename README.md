<h1 align="center"><img src="assets/aimux-lockup.svg" alt="aimux" height="56"></h1>

<p align="center">Every coding agent, accounted for.</p>

<p align="center">
  <a href="https://github.com/zanetworker/aimux/releases/latest"><img src="https://img.shields.io/github/v/release/zanetworker/aimux?style=flat-square" alt="release"></a>
  <a href="https://github.com/zanetworker/aimux/actions"><img src="https://img.shields.io/github/actions/workflow/status/zanetworker/aimux/ci.yml?style=flat-square" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue?style=flat-square" alt="MIT license"></a>
</p>

<p align="center">
  <a href="https://aimux.ai">Docs</a> ·
  <a href="#install">Install</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="https://github.com/zanetworker/aimux/releases">Changelog</a>
</p>

<p align="center">
  <img src="docs/assets/demo.gif" alt="aimux TUI: the agent list, then a split view with the trace and diff on the left and the live Claude Code session on the right, a GOOD label, and the costs view" width="800">
  <br><em>Four agents in one list, then one agent's trace beside its live session, a turn labeled GOOD, and cost per project.</em>
</p>

Run ten agents at once and still know which one broke the build, which one burned your budget, and which run is worth keeping. Then put any of them on any model, give them one shared set of MCP servers, and steer them from anywhere: your terminal, the browser or your phone.

## Install

```sh
brew install zanetworker/aimux/aimux
```

No config, no SDK: aimux reads the session files Claude Code and Codex already write. tmux is needed only for sessions started detached and for the dashboard's embedded terminals.

## Quickstart

```sh
aimux          # terminal UI
aimux web      # browser UI at localhost:3000
aimux agents   # or just list them
```

```text
PID   PROVIDER  STATUS   PROJECT       MODEL
7     claude    Active   payments-api  opus
25    claude    Idle     docs          opus
19    claude    Waiting  infra         opus
```

## Why aimux

- **It finds the sessions it never started.** Most tools see only the agents you launch through them. aimux reads the files Claude Code and Codex already write, so every session shows up, past ones included.
- **Read any session like a pull request.** Every turn as its prompt, tool calls and diff, beside the live terminal.
- **Every call priced, every engine budgeted.** Each model call is recorded and priced as it happens, with a monthly budget per engine.
- **Real runs become evals.** Label turns good, bad or waste and export them to MLflow, any OpenTelemetry backend, or JSONL.
- **A control plane underneath.** An inference proxy (Codex, Anthropic, Vertex AI or your gateway), one shared MCP proxy, a telemetry collector, phone access and sandboxes, each a local service that `aimux status` checks.

## How it works

<p align="center">
  <img src="docs/assets/parts.light.svg" alt="Your agents reach the inference proxy, the MCP proxy and the collector; the proxy answers with Codex, Anthropic, Vertex or a gateway, the MCP proxy runs your servers, and the proxy and collector write a ledger that every aimux screen reads" width="860">
</p>

## What's inside

| Area | What you get | Docs |
|---|---|---|
| Discover | Every Claude Code and Codex session, live status, cross-session search, stars | [Dashboard](https://aimux.ai/guides/web-dashboard/) |
| Trace | Turn-by-turn trace, inline diffs, a timeline of model and tool calls | [Tracing](https://aimux.ai/guides/tracing/) |
| Cost | Each model call priced from the ledger; budgets per engine | [Cost](https://aimux.ai/guides/cost-tracking/) |
| Evaluate | Good, bad and waste labels with notes; MLflow, OTLP or JSONL export | [MLflow](https://aimux.ai/guides/mlflow-integration/) |
| Evals | The moments you corrected an agent, found in your finished sessions and recorded, so fixes can stay fixed | [Evals](https://aimux.ai/guides/evals/) |
| Launch | A launcher with profiles, Google Tasks launches, `aimux chat` for idle sessions | [Launch](https://aimux.ai/guides/launch-modes/) |
| Agent tasks | Hand a repository issue to an agent: it works in its own worktree under guard rails, a second model reviews the fix, and you open its pull request with `aimux tasks accept` or send it back with `aimux tasks revise` | [Agent tasks](https://aimux.ai/guides/agent-tasks/) |
| Jobs | Your launchd jobs in one list, the failed ones first with the line that says why, and their logs | [Recurring jobs](https://aimux.ai/guides/jobs/) |
| Remote | OpenShell sandboxes and Kubernetes pods; your sessions on your phone | [Remote access](https://aimux.ai/guides/remote-access/) |
| MCP | One shared daemon for your MCP servers; session tools for agents | [MCP proxy](https://aimux.ai/guides/mcp-proxy/) |
| Inference proxy | Claude Code on Codex, Anthropic, Vertex AI or your own gateway from one local address, every call counted (experimental) | [Inference proxy](https://aimux.ai/guides/inference-proxy/) |
| Health | `aimux findings`, `status` and `doctor`, each problem with its fix | [Troubleshooting](https://aimux.ai/guides/troubleshooting/) |

## Common tasks

| Task | Command |
|---|---|
| Search past sessions everywhere | `aimux sessions "auth.go" --all` |
| Start an agent here | `aimux spawn claude` |
| Resume or jump to a session | `aimux resume <id>`, `aimux jump <id>` |
| Continue an idle Claude session | `aimux chat <id> "next step?"` |
| Hand an issue to an agent | `aimux tasks create <issue>`, then `aimux tasks start` (`--all` works through every waiting task within a spending cap) |
| See what sessions spent | `aimux cost --since 7d` |
| See what happened in a session | `aimux timeline <id>` |
| See which scheduled jobs failed | `aimux jobs`, `aimux jobs logs <job>` |
| Check everything is healthy | `aimux status`, `aimux findings` |
| Follow sessions from your phone | `aimux remote serve` |

Every listing command takes `--json`; `aimux agent-context` prints the whole CLI for agents.

<details>
<summary>All commands</summary>

```text
agent-context  Machine-readable CLI surface for agents
agents         List running AI agents
browser        Wingman browser side panel: Chrome native messaging host and setup (the sandbox is aimux sandbox)
chat           Send a message to an existing Claude session and stream the reply
claude         Start claude in this terminal, with aimux's /model picker and the session recorded
collect        Run headless OTEL collector
configs        List named agent configurations
cost           Show what your sessions spent: model calls and tokens from the ledger
disable        Turn a part of aimux off
doctor         Read-only checks of tools, router, port 7390, Wingman serve, sandbox and gateway, each problem with its fix; exit 1 on any failure
enable         Turn a part of aimux on
engine         See and change which engines the inference proxy answers with
environments   List configured environments
evals          Find where you corrected your agents, and turn it into fixes that stay fixed
export         Export a session trace
feedback       Send feedback about the CLI
findings       Show what is worth a look on this machine, each with what to do about it
jobs           See your recurring jobs: which failed, when each last ran, what it logged
jump           Bring a running agent's terminal pane to the front
kill           Kill a running agent
mcp            MCP server for session search and remote agents
model          Work with model APIs
models         List the models aimux knows of: engine, context window, price, your names for them, and how much each answered
profile        Manage profiles (list, show, check, migrate; save|get|delete act on the v1 store)
remote         API for your sessions from other devices, through tailscale serve
resume         Resume a past session
router         Inspect and try Auto mode's mode router: status and test
sandbox        The OpenShell sandboxes profiles and the tool runner run in: status, setup (images and providers) and verify
servers        The MCP servers aimux knows: find the secrets a server needs
sessions       Browse, search and star past sessions
setup          Check every concern and run only the missing setup steps; on a terminal, offer to review changed tools
spawn          Start a new AI agent session
status         Show the health of aimux background services
tasks          Hand issues to agents: add them as tasks, run them, see where each stands
timeline       Show what happened in a session: each model call and the tool calls it asked for, or the session per agent
tools          Review the tools aimux exposes: status, diff and approve pins; add or remove sources
upgrade        Bring the background services to this build
version        Show aimux version
web            Launch web dashboard
```

</details>

Use the built-in history of Claude Code or Codex instead if you run one agent at a time; aimux pays off when several run in parallel. It does not plan or orchestrate multi-agent work, and it supports Claude Code and Codex today ([add a provider](https://aimux.ai/advanced/adding-a-provider/)).

## Contributing

Issues and PRs welcome; see [CONTRIBUTING.md](CONTRIBUTING.md). `aimux feedback "..."` reports friction straight from the CLI.

## License

[MIT](LICENSE)
