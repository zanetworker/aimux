# aimux

Multi-agent TUI dashboard. See `.claude/CLAUDE.md` for full project guide.

## Quick Commands

```bash
go build -o aimux ./cmd/aimux
make test  # go test ./... -timeout 300s
```

## Single-File Verification

```bash
gofmt internal/agent/agent.go
go vet ./internal/agent/
go test ./internal/agent/ -timeout 30s -run TestName
```

## Pattern References

- New provider: follow the pattern in `internal/provider/claude.go`
- New TUI view: use `internal/tui/views/agents.go` as a template
- New API endpoint: based on `internal/frontend/web/` existing handlers
- New keybinding: see `internal/tui/app.go` for examples

## Learned rules (from feedback)


### Controller first

Always implement "Controller First, Frontend Second" per the aimux CLAUDE.md. Every user-visible operation goes in controller/ as a pure function first, then TUI/Web/CLI wire it as thin adapters.

**How to apply:** Before writing any feature code in a frontend file (app.go, handlers.go, cmd/*.go), first create the controller function in internal/controller/ with its own tests. Then wire it from each frontend. Check the operations table in CLAUDE.md to see if a controller function already exists.

### Durable worktrees

Create git worktrees under `~/go/src/github.com/zanetworker/aimux-worktrees/<topic>`, never under `/tmp` or `/private/tmp`. Remove a worktree only once its work is merged or explicitly abandoned, and only after checking `git status` shows nothing uncommitted.

**How to apply:** when a skill or plan suggests a temp worktree (e.g. superpowers:using-git-worktrees), override the path. Commit or copy uncommitted work out before removing any worktree. Related: project-backend-architecture

### No mock tests

No mock tests. Always test against real implementations.

**How to apply:** Use real Local environments in dispatcher tests (actually run `sh -c`), real SQLite databases (not in-memory fakes), real subprocess I/O. The only exception is external services that cost money per call (e.g., Claude API) — use a real test binary (like mock-sdk) that implements the protocol faithfully, but never a Go interface mock that just records calls. Related: always-write-real-tests

### Rebuild after merge

After merging anything to aimux `main`, rebuild and install the local `aimux` binary in the same turn, without being asked.

**How to apply:**
- The binary on PATH is `~/go/bin/aimux` (first in PATH; `/usr/local/bin` and `/opt/homebrew/bin` copies are shadowed, so `make install` alone does NOT update what runs).
- Build from `origin/main`, not whatever branch is checked out (another session may have a feature branch checked out). A detached worktree works; copy `internal/frontend/web/dist` into it first (gitignored, embed fails without it).
- `go build -ldflags "-X main.version=$(git describe --tags --always)"`, then `mv` (not `cp`) over `~/go/bin/aimux`: the model proxy, the MCP proxy and the collector use that file until `aimux upgrade` has moved each to its own copy (`~/.aimux/services/<service>/aimux`); the tool gateway and remote serve are never moved and keep running the binary their job names. Remote serve's restart (`launchctl kickstart -k gui/$(id -u)/com.aimux.remote-serve`) restarts the job launchd has loaded and does not reread the job file, so it takes the new build only when the loaded job runs `~/go/bin/aimux`. Check which program the loaded job runs first (`launchctl print gui/$(id -u)/com.aimux.remote-serve`, its `program` line). If it is another path, do not overwrite it (it may be a wrapper): tell the user. Pointing the job elsewhere means editing the job file and reloading it with `launchctl bootout` then `launchctl bootstrap`, not a kickstart. Overwriting in place can get a running service killed on macOS.
- **First check what is installed:** run `~/go/bin/aimux version`. If it is ahead of `main` (a feature-branch build, e.g. `feat/clients` with the proxy install and phone server), do NOT replace it: tell the user and the session that owns that branch instead. On 2026-11-04 a main rebuild after PR #83 replaced the `feat/clients` build, which removed `mcp proxy install` and the phone server features that another session depended on.
- Verify with `aimux version` showing the merge commit.

### Frozen migrations

A store migration is frozen once any build has run it, even an unmerged branch build tried on the owner's real store: change the schema with a new migration, never by editing one. On 2026-12-19 a column added to migration 3 after a test build had applied it left the owner's task store at schema 3 without the column, and a task stuck as running.

**How to apply:** before editing an entry in a `migrations` list, check whether a build that ran it ever touched a real store; if in doubt, add a migration. Test a store left at the previous schema (build it from `migrations[:n]`).

### Docs move with the feature

Every user-facing change (command, flag, setting, screen, service) updates the docs in the same change, in the style of `docs-site/STYLE.md`: a short guide section that sells the value, the detail in its reference page, a figure from a spec in `docs/illustrations/` when one carries the idea, and a line on the home page (`docs-site/src/pages/index.astro`) and in the README when it is worth one.

**How to apply:** before pushing, run `cd docs-site && npm run build && python3 scripts/check_docs.py dist src/content/docs` and look at the changed page in both themes. Re-record `docs/assets/demo.gif` (`~/videos/aimux/record.sh`) when the change shows in the demo.
