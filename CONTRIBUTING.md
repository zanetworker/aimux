# Contributing to aimux

Thanks for helping. Issues and pull requests are welcome. For small friction reports, `aimux feedback "..."` works straight from the CLI.

## Build

aimux embeds the web dashboard, so build the web UI once on a fresh checkout (needs pnpm), then the binary:

```sh
make web-build     # web/ with pnpm, copied into internal/frontend/web/dist
make build         # ./aimux
make build-all     # both
```

The docs site lives in `docs-site/` (Astro Starlight): `cd docs-site && npm ci && npm run dev`.

## Test

```sh
make test               # unit tests (300s timeout: the slow packages need it under parallel load)
make test-integration   # adds -tags integration
make test-all           # adds integration and e2e tags
make lint               # golangci-lint
make lint-linux         # golangci-lint with GOOS=linux, as CI lints (new issues since origin/main)
```

`test/e2e/discovery/` runs the real binary against seeded sessions in a container; its README has the commands, and CI runs it on pull requests to `main` that touch `cmd/`, `internal/` or `test/e2e/`.

### Where a test goes

| You are testing | It goes in | Built with |
|---|---|---|
| Logic with no UI: sorting, filtering, costs, state | `internal/controller/*_test.go` (or the core package that owns it) | plain Go |
| One TUI view's own behaviour: its cursor, keys, how it lays out a list | `internal/frontend/tui/views/<view>_test.go` | the view (`views.NewXView()`) |
| One `App` method that reads a few fields (a parser, an input handler) | `internal/frontend/tui/<area>_test.go` | an `App{...}` literal with those fields |
| How the app behaves across refreshes and keys | `internal/frontend/tui/<area>_test.go` | `newHarness(t, w, h)`, the app `NewApp` builds |
| What a screen looks like | `internal/frontend/tui/screens_<view>_test.go` | `newHarness` plus `h.golden("<view>-<state>-<W>x<H>")` |
| The real binary in a terminal: the embedded session, startup, quitting | `test/e2e/discovery/tuicheck/main.go` (`steps`) | the e2e container, stand-in agents, tmux |

### TUI screens

The TUI is tested without a terminal. `internal/frontend/tui/harness_test.go` builds the app as `NewApp` does, through `newApp`, with what would reach the machine left out: an empty temp `HOME` and `PATH`, no tmux cleanup, no startup cache, no telemetry receiver, no notifications or bell, the preview's automatic `git diff --stat` stubbed (the diff picker, `d`, still reads the selected folder). It sends refreshes and keys and compares the screen with a golden file in `internal/frontend/tui/testdata/screens/`. The screen is what a terminal shows: the last lines that fit the height, each cut to the width, without colours. Keys that start loads (sessions, profiles) are followed by `h.settle(...)`, which runs the commands they return until all have returned (10 s at most, then the test fails) and never delivers the app's timer messages.

```sh
go test ./internal/frontend/tui/ -run TestScreen            # compare with the golden screens
go test ./internal/frontend/tui/ -run TestScreen -update    # rewrite them after an intended change; review the diff
```

- A golden file is named `<view>-<state>-<W>x<H>.golden`, `<view>` being a `viewType` constant without `view` (`logs-one-session-120x30`). Name it in the test as a string literal. `TestScreens_EveryViewHasAGoldenScreen` reads the views from `app.go` and fails for a view with no golden screen, a file named after no view, or a file no test names, so a new view comes with a screen and a deleted test does not leave one behind. It skips under `-update`; run once more without it.
- A missing golden file fails the test: a new screen is added by running `-update` and committing the file.
- `TestScreen_SameRefreshSameScreen` fails when the same refresh draws a different screen.
- Fixtures (`fixtures_test.go`) are shaped like the real data (session ids are UUIDs); times shown as clock times are fixed, and the package runs in UTC.

The real binary's TUI is driven end to end in the `test/e2e/discovery/` container by `tuicheck`, over the seeded sessions and stand-in agents: a step sends keys and waits for text on the screen (and for text to be gone). Add a step to `steps` in `test/e2e/discovery/tuicheck/main.go`.

Run `pre-commit run --all-files` before you push; it runs the secrets scan, whitespace and YAML checks and the linters. With `pre-commit install --hook-type pre-push`, each push also lints the pushed commits with `GOOS=linux` (new issues on the lines they change; `make lint` runs the full lint) and runs the MCP proxy conformance check when the proxy changed. CI runs lint and the tests on every pull request to `main`, and the gitleaks secrets scan on every push. A verified false positive goes in `.gitleaksignore` by its fingerprint; a real secret gets rotated, never ignored.

## Pull requests

- Keep each change small and focused, with a test for any behavior change.
- Describe what changed and why in the PR; link the issue it fixes.
- Update the README and the docs site in the same PR when you change something users see (flags, commands, keys, output).

Coding agents: `CLAUDE.md` and `.claude/CLAUDE.md` have the project guide.
