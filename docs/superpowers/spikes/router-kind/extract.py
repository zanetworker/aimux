"""Label the owner's typed requests by the kind of work their turn did, from the tools the turn used.

Deterministic: no model reads the prompts. A turn is a typed message (entrypoint cli, promptSource typed or
queued) and every assistant tool call up to the next typed message. Kinds, first match wins:

  implement   edited a file that is not prose, or ran a build, test or commit command
  write       edited only prose files (.md, .mdx, .txt) or created a Google doc
  review      read a diff or a pull request, or ran a review skill or reviewer agent, without editing
  look_up     used a source outside the machine's code (web, Slack, Jira, Google, Granola, session search), without editing
  understand  read code or files on this machine (Read, Grep, Glob, shell reads, an Explore agent), without editing

Turns with no tool, slash commands, short acknowledgements and automated sessions are left out; they are
continuations or chat, and the router decides only at a new request. The dataset holds the owner's prompts: it is
written under ~/.aimux/router-kind/ (0600) and never committed.

Run: python3 -I extract.py [--since 2026-11-01] [--per-kind 150] [--out ~/.aimux/router-kind/dataset.jsonl]
"""

import argparse
import glob
import json
import os
import random
import re
import sys
from datetime import datetime, timezone

KINDS = ("implement", "write", "review", "look_up", "understand")
PROSE = (".md", ".mdx", ".txt")
EDIT_TOOLS = {"Edit", "Write", "MultiEdit", "NotebookEdit"}
READ_TOOLS = {"Read", "Grep", "Glob", "LSP", "NotebookRead"}
WEB_TOOLS = {"WebSearch", "WebFetch"}
BUILD = re.compile(r"\b(go (test|build|vet)|npm (run|test|ci)|make\b|pytest|cargo (build|test)|git (commit|ship)|gh pr (create|merge)|xcodebuild)")
REVIEW_CMD = re.compile(r"\b(gh pr (diff|view|checks)|git diff|codex(-lean)? exec review)")
SHELL_READ = re.compile(r"^\s*(cd [^;&]+(&&|;)\s*)?(cat|sed -n|head|tail|grep|rg|ls|find|git (log|show|status|blame)|wc|tree)\b")
REVIEW_SKILLS = ("code-review", "pr-review", "simplify", "requesting-code-review", "receiving-code-review")
REVIEW_AGENTS = ("code-reviewer", "reviewer", "security-auditor")
UNDERSTAND_AGENTS = ("Explore", "Plan")
LOOKUP_MCP = ("slack", "jira", "JirAIa", "google_workspace", "granola", "deepwiki", "context7", "aimux", "github",
              "redditapis", "x-mcp", "telemetry", "red-hat-docs", "lennysdata", "brief", "devpulse", "rh-portal")
DOC_CREATE = ("create_doc", "import_to_google_doc", "batch_update_doc", "Claude_Docs__create")
MIN_CHARS = 25


def tool_kind(name, inp):
    """What one tool call says about the turn: 'edit_code', 'edit_prose', 'build', 'review', 'external', 'local'
    or None (says nothing)."""
    inp = inp or {}
    if name in EDIT_TOOLS:
        path = inp.get("file_path") or inp.get("notebook_path") or ""
        return "edit_prose" if path.lower().endswith(PROSE) else "edit_code"
    if name == "Bash":
        cmd = inp.get("command", "")
        if BUILD.search(cmd):
            return "build"
        if REVIEW_CMD.search(cmd):
            return "review"
        if SHELL_READ.search(cmd):
            return "local"
        return None
    if name == "Skill":
        return "review" if any(s in inp.get("skill", "") for s in REVIEW_SKILLS) else None
    if name in ("Agent", "Task"):
        t = inp.get("subagent_type", "")
        if any(t.endswith(a) for a in REVIEW_AGENTS):
            return "review"
        if t in UNDERSTAND_AGENTS:
            return "local"
        return None
    if name in READ_TOOLS:
        return "local"
    if name in WEB_TOOLS:
        return "external"
    if name.startswith("mcp__"):
        if any(d in name for d in DOC_CREATE):
            return "edit_prose"
        server = name.split("__")[1]
        if any(server.startswith(s) or s in server for s in LOOKUP_MCP):
            return "external"
    return None


def label(signals):
    """The kind of a turn from the set of its tool signals, or None when they say nothing."""
    if "edit_code" in signals or "build" in signals:
        return "implement"
    if "edit_prose" in signals:
        return "write"
    if "review" in signals:
        return "review"
    if "external" in signals:
        return "look_up"
    if "local" in signals:
        return "understand"
    return None


def is_typed(d):
    """Whether the line is a message a human typed in an interactive session (kept or not)."""
    if d.get("type") != "user" or d.get("isSidechain") or d.get("isMeta"):
        return False
    return d.get("entrypoint") == "cli" and d.get("promptSource") in ("typed", "queued")


def typed_text(d):
    """The text a human typed, or None when the line is not a typed request worth keeping."""
    if not is_typed(d):
        return None
    c = d.get("message", {}).get("content")
    if isinstance(c, list):
        c = "\n".join(x.get("text", "") for x in c if isinstance(x, dict) and x.get("type") == "text")
    if not isinstance(c, str):
        return None
    text = c.strip()
    if len(text) < MIN_CHARS or text.startswith("<command-name>") or text.startswith("/"):
        return None
    return text


def turns(lines):
    """Each typed request of one transcript with the tool signals of its turn: (text, timestamp, signals)."""
    current = None
    for d in lines:
        if is_typed(d):
            # Every typed message ends the turn before it, kept or not, so its tool calls are never added to it.
            if current:
                yield current
            text = typed_text(d)
            current = (text, d.get("timestamp", ""), set()) if text is not None else None
            continue
        if current and d.get("type") == "assistant":
            for block in d.get("message", {}).get("content", []) or []:
                if isinstance(block, dict) and block.get("type") == "tool_use":
                    k = tool_kind(block.get("name", ""), block.get("input"))
                    if k:
                        current[2].add(k)
    if current:
        yield current


def read_jsonl(path):
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            try:
                yield json.loads(line)
            except ValueError:
                continue


def collect(paths):
    rows, seen = [], set()
    for path in paths:
        session = os.path.basename(path)[:-6]
        project = os.path.basename(os.path.dirname(path))
        for text, ts, signals in turns(read_jsonl(path)):
            kind = label(signals)
            key = re.sub(r"\s+", " ", text.lower())[:200]
            if kind is None or key in seen:
                continue
            seen.add(key)
            rows.append({"kind": kind, "prompt": text[:1500], "signals": sorted(signals), "session": session,
                         "project": project, "ts": ts})
    return rows


def write_private(path, rows):
    """Write rows as JSON lines readable by the owner only: the folder is made 0700, and the file is 0600 even when
    it already existed with a wider mode. A bare file name writes in the current folder."""
    folder = os.path.dirname(path)
    if folder:
        os.makedirs(folder, mode=0o700, exist_ok=True)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    os.fchmod(fd, 0o600)  # O_CREAT's mode applies only to a new file
    with os.fdopen(fd, "w") as f:
        for r in rows:
            f.write(json.dumps(r) + "\n")


def sample(rows, per_kind, seed=7):
    """At most per_kind rows of each kind, picked at random with a fixed seed, in a fixed order."""
    rng = random.Random(seed)
    out = []
    for k in KINDS:
        of = [r for r in rows if r["kind"] == k]
        rng.shuffle(of)
        out.extend(of[:per_kind])
    return out


def main(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("--since", default="2026-11-01")
    ap.add_argument("--per-kind", type=int, default=150)
    ap.add_argument("--out", default=os.path.expanduser("~/.aimux/router-kind/dataset.jsonl"))
    a = ap.parse_args(argv)
    since = datetime.fromisoformat(a.since).replace(tzinfo=timezone.utc).timestamp()
    paths = sorted(p for p in glob.glob(os.path.expanduser("~/.claude/projects/*/*.jsonl")) if os.path.getmtime(p) >= since)
    rows = collect(paths)
    picked = sample(rows, a.per_kind)
    write_private(a.out, picked)
    counts = {k: sum(1 for r in rows if r["kind"] == k) for k in KINDS}
    print(json.dumps({"transcripts": len(paths), "labelled": len(rows), "by_kind": counts, "written": len(picked), "out": a.out}))


if __name__ == "__main__":
    main(sys.argv[1:])
