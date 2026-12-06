# End-to-end discovery and TUI test

Runs the real aimux binary against seeded sessions in a container and fails unless `aimux agents --json` finds:

| Project | Status |
|---|---|
| payments-api | Active |
| infra | Waiting |
| web | Idle |
| docs | Idle |

and then unless the TUI, run in a 160x45 tmux pane by `tuicheck`, passes every step of its walk: the 4 agents and the header's counts, the cursor and preview, the trace view, costs, help, the split view with the stand-in's transcript in the embedded terminal, leaving it with the key its hint names, and `q` quitting with status 0. A step that is not met within 15 s fails with the screen.

Inside the container `ps` sees only the stand-in `claude` processes (`fakeagent/`), so the result does not depend on the machine running it. CI runs it in `.github/workflows/e2e-discovery.yml`. Locally:

```sh
make web-build
cd test/e2e/discovery
GOOS=linux CGO_ENABLED=0 go build -o bin/aimux ../../../cmd/aimux
GOOS=linux CGO_ENABLED=0 go build -o bin/claude ./fakeagent
GOOS=linux CGO_ENABLED=0 go build -o bin/tuicheck ./tuicheck
podman build -t aimux-e2e -f Containerfile . && podman run --rm aimux-e2e
```

| File | Role |
|---|---|
| `seed.py` | Writes 4 realistic Claude Code sessions under `$HOME/.claude/projects` |
| `fakeagent/` | Stand-in `claude` binary: discovered by process name, prints the session if opened |
| `entrypoint.sh` | Starts one stand-in per session in tmux, writes `~/.claude/sessions/<pid>.json` the way Claude Code does, then runs the discovery check and `tuicheck` |
| `tuicheck/` | Drives the TUI in a tmux pane: each step sends keys and waits for text on the screen (and for text to be gone); add a step to `steps` in `main.go` |
| `Containerfile` | Debian image with tmux, lsof, procps and python3 |
