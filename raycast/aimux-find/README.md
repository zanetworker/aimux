# aimux Find for Raycast

Find any AI coding session from Raycast: running agents first, then your recent sessions, searchable by title, project, branch or model.

- **Jump to Session** brings a running agent's terminal pane to the front (`aimux jump`).
- **Copy Resume Command** asks `aimux resume --dry-run` first, so aimux decides: it copies the provider's resume command in the folder the session recorded, and shows aimux's reason when it refuses (a session started from a clean profile is never resumed with your own setup). It is offered for Claude Code sessions, which are the ones aimux resumes, and needs an aimux build that checks profiles (its dry run reports `profile_checked`).
- **Copy Session ID** copies the session's id.

It reads `aimux agents --json` and `aimux sessions --all --list --json`, so it needs `aimux` on your Mac (it looks in `~/go/bin`, `/opt/homebrew/bin` and `/usr/local/bin`).

## Install

```sh
cd raycast/aimux-find
npm install
npm run build    # installs it into Raycast
```

`npm run dev` runs it with live reload while you change it; `npm test` runs the tests of its data handling.
