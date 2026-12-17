"""Interactive sessions as a list of turns, for splitting into phases by judgment (the work profile).

A turn starts at each message the owner typed (any length: "ok" ends a phase as much as a long request does) and
holds every reply until the next one: the tools used, files edited, the models that answered, tokens (input,
cached, output) and seconds from the message to the last reply. Text is cut; nothing here leaves the machine.

pick() takes sessions with at least min_turns turns, at most per_project from each project, total at most total,
with a fixed seed.

Run: python3 -I sessions.py [--since 2026-11-01] [--total 100] [--min-turns 15] [--per-project 12]
Writes ~/.aimux/router-kind/sessions.jsonl (0600) and prints the project mix.
"""

import argparse
import glob
import json
import os
import random
import sys
from collections import Counter
from datetime import datetime, timezone

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import extract  # noqa: E402

MAX_TURN_TEXT = 300


def _ts(s):
    try:
        return datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()
    except (AttributeError, ValueError):
        return None


def _text(d):
    c = d.get("message", {}).get("content")
    if isinstance(c, list):
        c = "\n".join(x.get("text", "") for x in c if isinstance(x, dict) and x.get("type") == "text")
    return (c or "").strip() if isinstance(c, str) else ""


def turns(lines):
    """The typed turns of one transcript, in order, each with what its replies did and cost."""
    out, cur = [], None
    for d in lines:
        if extract.is_typed(d):
            cur = {"n": len(out) + 1, "text": _text(d)[:MAX_TURN_TEXT], "tools": Counter(), "edited": [],
                   "models": [], "in": 0, "cached": 0, "out": 0, "seconds": 0, "_start": _ts(d.get("timestamp", ""))}
            out.append(cur)
            continue
        if cur is None or d.get("type") != "assistant":
            continue
        m = d.get("message", {})
        model = m.get("model")
        if model and model not in cur["models"] and model != "<synthetic>":
            cur["models"].append(model)
        u = m.get("usage") or {}
        cur["in"] += u.get("input_tokens") or 0
        cur["cached"] += u.get("cache_read_input_tokens") or 0
        cur["out"] += u.get("output_tokens") or 0
        for b in m.get("content", []) or []:
            if isinstance(b, dict) and b.get("type") == "tool_use":
                cur["tools"][b.get("name", "")] += 1
                if b.get("name") in extract.EDIT_TOOLS:
                    name = os.path.basename((b.get("input") or {}).get("file_path") or "")
                    if name and name not in cur["edited"] and len(cur["edited"]) < 8:
                        cur["edited"].append(name)
        end, start = _ts(d.get("timestamp", "")), cur["_start"]
        if end is not None and start is not None:
            cur["seconds"] = max(cur["seconds"], int(end - start))
    for t in out:
        t["tools"] = dict(t["tools"])
        del t["_start"]
    return out


def pick(candidates, total, min_turns, per_project, seed=13):
    """Sessions with enough turns, spread across projects, repeatable."""
    rng = random.Random(seed)
    by = {}
    for c in candidates:
        if c["turns"] >= min_turns:
            by.setdefault(c["project"], []).append(c)
    out = []
    for p in sorted(by):
        group = sorted(by[p], key=lambda c: c["session"])
        rng.shuffle(group)
        out.extend(group[:per_project])
    rng.shuffle(out)
    return out[:total]


def main(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("--since", default="2026-11-01")
    ap.add_argument("--total", type=int, default=100)
    ap.add_argument("--min-turns", type=int, default=15)
    ap.add_argument("--per-project", type=int, default=12)
    ap.add_argument("--out", default=os.path.expanduser("~/.aimux/router-kind/sessions.jsonl"))
    a = ap.parse_args(argv)
    since = datetime.fromisoformat(a.since).replace(tzinfo=timezone.utc).timestamp()
    cands = {}
    for path in glob.glob(os.path.expanduser("~/.claude/projects/*/*.jsonl")):
        if os.path.getmtime(path) < since:
            continue
        t = turns(extract.read_jsonl(path))
        session = os.path.basename(path)[:-6]
        cands[session] = {"session": session, "project": os.path.basename(os.path.dirname(path)), "turns": len(t),
                          "turn_list": t}
    picked = pick(list(cands.values()), a.total, a.min_turns, a.per_project)
    extract.write_private(a.out, [{"session": c["session"], "project": c["project"], "turns": c["turn_list"]}
                                  for c in picked])
    eligible = sum(1 for c in cands.values() if c["turns"] >= a.min_turns)
    print(json.dumps({"sessions_seen": len(cands), "eligible": eligible, "picked": len(picked),
                      "projects": Counter(c["project"] for c in picked).most_common(),
                      "turns_picked": sum(c["turns"] for c in picked), "out": a.out}, indent=1))


if __name__ == "__main__":
    main(sys.argv[1:])
