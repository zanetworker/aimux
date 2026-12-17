"""Split sessions into phases by judgment, check the splits, and build the work profile.

  python3 -I phases.py batch [--budget 300000]   write phase-batch-<n>.txt from sessions.jsonl: one compact line
                                                 per turn, whole sessions only, about budget characters each
  python3 -I phases.py profile                   check phases-<n>.jsonl against the sessions and print the profile

A judge (PHASES.md) returns {"session", "phases": [{"from", "to", "kind", "confidence"}]} per session; the phases
must cover turns 1..N once each, in order. The profile counts turns, seconds and tokens per kind, the changes from
one kind to the next, and phases per session, in total and per project. All files are 0600 in ~/.aimux/router-kind.
"""

import argparse
import glob
import json
import os
import re
import sys
from collections import Counter, defaultdict

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import extract  # noqa: E402

KINDS = ("design", "implement", "review", "research", "write", "understand", "operate")
DIR = os.path.expanduser("~/.aimux/router-kind")


def line(t):
    """One turn as a line: number, model, seconds, tools by count, files edited, the owner's words."""
    models = "+".join(m.replace("claude-", "") for m in t["models"]) or "-"
    tools = ", ".join(f"{k} {v}" for k, v in sorted(t["tools"].items(), key=lambda kv: (-kv[1], kv[0]))) or "-"
    edited = "edited " + ", ".join(t["edited"]) if t["edited"] else "-"
    text = " ".join(t["text"].split())
    return f'{t["n"]} | {models} | {t["seconds"]}s | {tools} | {edited} | {text}'


def render(session):
    head = f'## session {session["session"]} ({session.get("project", "")}, {len(session["turns"])} turns)'
    return head + "\n" + "\n".join(line(t) for t in session["turns"]) + "\n"


def batches(sessions, budget):
    """Whole sessions packed in order into batches of about budget characters (a larger session goes alone)."""
    out, cur, size = [], [], 0
    for s in sessions:
        n = len(render(s))
        if cur and size + n > budget:
            out.append(cur)
            cur, size = [], 0
        cur.append(s)
        size += n
    if cur:
        out.append(cur)
    return out


def problems(phs, n):
    """What is wrong with a session's phases, given its number of turns; empty when they cover 1..n once each."""
    if not phs:
        return ["empty: no phases"]
    out, expect = [], 1
    for p in phs:
        if p.get("kind") not in KINDS:
            out.append(f"kind {p.get('kind')!r}")
        f, t = p.get("from"), p.get("to")
        if not isinstance(f, int) or not isinstance(t, int) or f > t:
            out.append(f"order: from {f} to {t}")
            continue
        if f > expect:
            out.append(f"gap: turns {expect} to {f - 1}")
        elif f < expect:
            out.append(f"overlap: turn {f} again")
        expect = max(expect, t + 1)
    if expect != n + 1:
        out.append(f"end: phases stop at {expect - 1}, the session has {n} turns")
    return out


def profile(sessions, labelled):
    """Turns, seconds and tokens per phase kind, the changes between kinds, phases per session, and per project."""
    turns, seconds, out_tok, ctx_tok = Counter(), Counter(), Counter(), Counter()
    changes, per_project = Counter(), defaultdict(Counter)
    count = 0
    for s in sessions:
        phs = labelled.get(s["session"])
        if not phs:
            continue
        count += 1
        by_n = {t["n"]: t for t in s["turns"]}
        prev = None
        for p in phs:
            k = p["kind"]
            for n in range(p["from"], p["to"] + 1):
                t = by_n.get(n)
                if not t:
                    continue
                turns[k] += 1
                seconds[k] += t["seconds"]
                out_tok[k] += t["out"]
                ctx_tok[k] += t["in"] + t["cached"]
                per_project[s.get("project", "")][k] += 1
            if prev and prev != k:
                changes[f"{prev}->{k}"] += 1
            prev = k
    return {"sessions": count, "turns": dict(turns), "seconds": dict(seconds), "output_tokens": dict(out_tok),
            "context_tokens": dict(ctx_tok), "changes": dict(changes),
            "phases_per_session": round(sum(len(labelled[s["session"]]) for s in sessions if s["session"] in labelled) / count, 2) if count else 0.0,
            "per_project": {p: dict(c) for p, c in per_project.items()}}


def judge_files(folder):
    """The judges' output files (phases-<n>.jsonl), never the checked file this script writes beside them."""
    return sorted((f for f in glob.glob(os.path.join(folder, "phases-*.jsonl"))
                   if re.fullmatch(r"phases-\d+\.jsonl", os.path.basename(f))),
                  key=lambda f: int(re.search(r"\d+", os.path.basename(f)).group()))


def main(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("cmd", choices=("batch", "profile"))
    ap.add_argument("--budget", type=int, default=300000)
    a = ap.parse_args(argv)
    sessions = [json.loads(x) for x in open(f"{DIR}/sessions.jsonl")]
    if a.cmd == "batch":
        for i, b in enumerate(batches(sessions, a.budget), 1):
            path = f"{DIR}/phase-batch-{i}.txt"
            fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            os.fchmod(fd, 0o600)
            with os.fdopen(fd, "w") as f:
                f.write("\n".join(render(s) for s in b))
            print(f"{path}: {len(b)} sessions, {sum(len(render(s)) for s in b)} chars")
        return
    turns_of = {s["session"]: len(s["turns"]) for s in sessions}
    labelled, bad = {}, []
    for path in judge_files(DIR):
        for x in open(path):
            if not x.strip():
                continue
            r = json.loads(x)
            sid = r.get("session")
            if sid not in turns_of:
                bad.append(f"{sid}: not in the sample")
                continue
            p = problems(r.get("phases") or [], turns_of[sid])
            if p:
                bad.append(f"{sid}: " + "; ".join(p))
            elif sid in labelled:
                bad.append(f"{sid}: split twice")
            else:
                labelled[sid] = r["phases"]
    missing = [s for s in turns_of if s not in labelled]
    out = {"problems": bad, "missing": len(missing), "profile": profile(sessions, labelled)}
    extract.write_private(f"{DIR}/phases-checked.jsonl", [{"session": k, "phases": v} for k, v in labelled.items()])
    print(json.dumps(out, indent=1))


if __name__ == "__main__":
    main(sys.argv[1:])
