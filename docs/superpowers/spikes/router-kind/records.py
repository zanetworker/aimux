"""Compact records of subagent tasks for labelling by judgment.

Each record is what a labeller needs and no more: the brief (cut), the description, and what the subagent did:
tool counts, the files it read and edited (base names), the commands it ran (cut), and the start of its last answer.
The tool-based kind from rules.py only stratifies the pick (the same number of each), it is not shown as a label.

Run: python3 -I records.py [--per-kind 120] [--out ~/.aimux/router-kind/records.jsonl]
Reads ~/.aimux/router-kind/subagents.jsonl (rules.py's output). Records hold the owner's prompts: 0600, never committed.
"""

import argparse
import json
import os
import random
import sys
from collections import Counter

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import extract  # noqa: E402

MAX_BRIEF = 1500
MAX_ANSWER = 600
MAX_CMD = 120
MAX_ITEMS = 8


def _keep(items, value):
    if value and value not in items and len(items) < MAX_ITEMS:
        items.append(value)


def activity(path):
    """What one subagent did: tools by count, files read and edited, commands, and its last text answer."""
    tools, read, edited, commands, answer = Counter(), [], [], [], ""
    for d in extract.read_jsonl(path):
        if d.get("type") != "assistant":
            continue
        for b in d.get("message", {}).get("content", []) or []:
            if not isinstance(b, dict):
                continue
            if b.get("type") == "text" and b.get("text", "").strip():
                answer = b["text"].strip()
            if b.get("type") != "tool_use":
                continue
            name, inp = b.get("name", ""), b.get("input") or {}
            tools[name] += 1
            target = os.path.basename(inp.get("file_path") or inp.get("notebook_path") or "")
            if name in extract.EDIT_TOOLS:
                _keep(edited, target)
            elif name in ("Read", "NotebookRead"):
                _keep(read, target)
            elif name == "Bash":
                _keep(commands, (inp.get("command") or "").strip()[:MAX_CMD])
    return {"tools": dict(tools), "read": read, "edited": edited, "commands": commands, "answer": answer[:MAX_ANSWER]}


def pick(rows, per_kind, seed=31):
    """The same number of rows of each tool-based kind (all of a kind when it has fewer), repeatable."""
    rng = random.Random(seed)
    out = []
    for k in sorted({r["kind"] for r in rows}):
        of = [r for r in rows if r["kind"] == k]
        rng.shuffle(of)
        out.extend(of[:per_kind])
    return out


def main(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("--per-kind", type=int, default=120)
    ap.add_argument("--src", default=os.path.expanduser("~/.aimux/router-kind/subagents.jsonl"))
    ap.add_argument("--out", default=os.path.expanduser("~/.aimux/router-kind/records.jsonl"))
    a = ap.parse_args(argv)
    rows = [json.loads(line) for line in open(a.src)]
    out = []
    for i, r in enumerate(pick(rows, a.per_kind), 1):
        out.append({"id": i, "brief": r["brief"][:MAX_BRIEF], "description": r.get("description", ""),
                    "agent_type": r.get("agent_type", ""), "project": r.get("project", ""),
                    "did": activity(r["path"]), "tool_kind": r["kind"]})
    extract.write_private(a.out, out)
    print(json.dumps({"records": len(out), "by_tool_kind": dict(Counter(r["tool_kind"] for r in out)), "out": a.out}))


if __name__ == "__main__":
    main(sys.argv[1:])
