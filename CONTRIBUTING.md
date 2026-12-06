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

### TUI screens

The TUI is tested without a terminal. `internal/frontend/tui/harness_test.go` builds the app as `NewApp` does (through `newApp`, with an empty temp `HOME`, no tmux cleanup, no startup cache, no telemetry receiver, no notifications or bell, and the preview's automatic `git diff --stat` stubbed; the diff picker (`d`) still reads the selected folder), sends it refreshes and keys, and compares the screen with a golden file in `internal/frontend/tui/testdata/screens/`. The screen is what a terminal shows: the last lines that fit the height, each cut to the width, without colours. `screens_test.go` has the screens; `TestScreen_SameRefreshSameScreen` fails when the same refresh draws a different screen.

```sh
go test ./internal/frontend/tui/ -run TestScreen            # compare with the golden screens
go test ./internal/frontend/tui/ -run TestScreen -update    # rewrite them after an intended change; review the diff
```

A golden file that is missing fails the test, so a new screen is added by running `-update` and committing the file.

The real binary's TUI is driven end to end in the `test/e2e/discovery/` container by `tuicheck`, over the seeded sessions and stand-in agents: a step sends keys and waits for text on the screen (and for text to be gone). Use it for what the in-process harness cannot reach (the split view's embedded terminal, startup, quitting); add a step to `steps` in `test/e2e/discovery/tuicheck/main.go`. Keys that start loads (sessions, profiles) are followed by `h.settle(...)`, which runs the commands they return until all have returned (10 s at most, then the test fails) and never delivers the app's timer messages.

Run `pre-commit run --all-files` before you push; it runs the secrets scan, whitespace and YAML checks and the linters. With `pre-commit install --hook-type pre-push`, each push also lints the pushed commits with `GOOS=linux` (new issues on the lines they change; `make lint` runs the full lint) and runs the MCP proxy conformance check when the proxy changed. CI runs lint and the tests on every pull request to `main`, and the gitleaks secrets scan on every push. A verified false positive goes in `.gitleaksignore` by its fingerprint; a real secret gets rotated, never ignored.

## Pull requests

- Keep each change small and focused, with a test for any behavior change.
- Describe what changed and why in the PR; link the issue it fixes.
- Update the README and the docs site in the same PR when you change something users see (flags, commands, keys, output).

Coding agents: `CLAUDE.md` and `.claude/CLAUDE.md` have the project guide.
