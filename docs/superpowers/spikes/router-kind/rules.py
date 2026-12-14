"""How well plain rules predict the kind of work a subagent does, with no model and nothing leaving the machine.

Each subagent transcript (~/.claude/projects/*/*/subagents/agent-*.jsonl) is one task: its first message is the
brief, its .meta.json names the agent type, and the tools it used give the label (extract.label: implement,
write, review, look_up, understand). Two rule sets are scored against that label:

  by_type          the agent type only (what the proxy can learn without reading the brief)
  by_type_and_cues the type, then keyword cues in the brief (a regex, microseconds)

Run: python3 -I rules.py [--since 2026-11-01] [--out ~/.aimux/router-kind/subagents.jsonl]
It prints the scores as JSON and writes the rows (briefs included, 0600) for later model runs.
"""

import argparse
import glob
import json
import os
import re
import sys
from collections import Counter, defaultdict
from datetime import datetime, timezone

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import extract  # noqa: E402

TYPE_KIND = (
    (("Explore", "Plan", "claude-code-guide"), "understand"),
    (("code-reviewer", "reviewer", "security-auditor", "accessibility-auditor", "web-performance-auditor"), "review"),
    (("web-fetch",), "look_up"),
    (("test-engineer", "tester", "pinned-impl", "unpinned-impl", "debugger"), "implement"),
)

# First match wins, in this order: a brief that asks to change code is implement even when it also says "read".
CUES = (
    ("implement", re.compile(r"\b(implement|fix|refactor|add (a |the )?(test|flag|field|function)|write (the )?(code|test)|"
                             r"edit|apply (the )?(fix|change)|make (the|this) change|go test|npm (run|test)|commit|wire)\b", re.I)),
    ("review", re.compile(r"\b(review|audit|critique|second opinion|find (bugs|issues)|verify (each|the) finding)\b", re.I)),
    ("write", re.compile(r"\b(draft|write (a|the) (doc|post|section|summary|brief|report|readme)|rewrite|polish|blog)\b", re.I)),
    ("look_up", re.compile(r"\b(search (the )?(web|online|slack|jira|gmail|drive)|look up|research|fetch|news|https?://|"
                           r"slack|jira|granola|gmail|google doc)\b", re.I)),
    ("understand", re.compile(r"\b(explain|read|trace|find (where|how)|how does|what does|investigate|explore|map|"
                              r"locate|understand|summari[sz]e)\b", re.I)),
)


def brief_text(content):
    """The brief of a subagent's first message, without a teammate-message wrapper."""
    if isinstance(content, list):
        content = "\n".join(x.get("text", "") for x in content if isinstance(x, dict) and x.get("type") == "text")
    if not isinstance(content, str):
        return ""
    m = re.match(r"\s*<teammate-message[^>]*>\s*(.*?)\s*(</teammate-message>\s*)?$", content, re.S)
    return (m.group(1) if m else content).strip()


def collect(paths):
    """One row per subagent transcript whose tools give a label: brief, agent type, kind, signals, project."""
    rows = []
    for path in paths:
        meta = {}
        try:
            with open(path[:-6] + ".meta.json") as f:
                meta = json.load(f)
        except (OSError, ValueError):
            pass
        brief, signals = None, set()
        for d in extract.read_jsonl(path):
            if brief is None and d.get("type") == "user":
                brief = brief_text(d.get("message", {}).get("content"))
                continue
            if d.get("type") == "assistant":
                for b in d.get("message", {}).get("content", []) or []:
                    if isinstance(b, dict) and b.get("type") == "tool_use":
                        k = extract.tool_kind(b.get("name", ""), b.get("input"))
                        if k:
                            signals.add(k)
        kind = extract.label(signals)
        if not brief or kind is None:
            continue
        project = os.path.basename(os.path.dirname(os.path.dirname(os.path.dirname(path))))
        rows.append({"brief": brief[:4000], "agent_type": meta.get("agentType", ""),
                     "description": meta.get("description", ""), "kind": kind, "signals": sorted(signals),
                     "project": project, "model": meta.get("model", "")})
    return rows


def by_type(agent_type, brief):
    """The kind the agent type implies, or None when the type says nothing (general-purpose, forks)."""
    for names, kind in TYPE_KIND:
        if any(agent_type == n or agent_type.endswith(":" + n) for n in names):
            return kind
    return None


def by_type_and_cues(agent_type, brief):
    """The type's kind when it has one, else the first keyword cue in the brief, else None."""
    k = by_type(agent_type, brief)
    if k:
        return k
    for kind, pattern in CUES:
        if pattern.search(brief):
            return kind
    return None


def score(rows, field):
    """Accuracy of the prediction in field against kind: when it decided, over all rows (abstain wrong), and coverage."""
    n = len(rows)
    decided = [r for r in rows if r.get(field)]
    right = sum(1 for r in decided if r[field] == r["kind"])
    confusion = defaultdict(Counter)
    for r in decided:
        confusion[r["kind"]][r[field]] += 1
    return {"n": n, "decided": len(decided), "right": right,
            "accuracy_when_decided": right / len(decided) if decided else 0.0,
            "coverage": len(decided) / n if n else 0.0,
            "accuracy_all": right / n if n else 0.0,
            "confusion": {k: dict(v) for k, v in confusion.items()}}


def main(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("--since", default="2026-11-01")
    ap.add_argument("--out", default=os.path.expanduser("~/.aimux/router-kind/subagents.jsonl"))
    a = ap.parse_args(argv)
    since = datetime.fromisoformat(a.since).replace(tzinfo=timezone.utc).timestamp()
    paths = sorted(p for p in glob.glob(os.path.expanduser("~/.claude/projects/*/*/subagents/*.jsonl"))
                   if os.path.getmtime(p) >= since)
    rows = collect(paths)
    for r in rows:
        r["type_only"] = by_type(r["agent_type"], r["brief"])
        r["type_and_cues"] = by_type_and_cues(r["agent_type"], r["brief"])
    os.makedirs(os.path.dirname(a.out), mode=0o700, exist_ok=True)
    fd = os.open(a.out, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        for r in rows:
            f.write(json.dumps(r) + "\n")
    out = {"transcripts": len(paths), "rows": len(rows), "by_kind": dict(Counter(r["kind"] for r in rows)),
           "by_type": dict(Counter(r["agent_type"] or "(none)" for r in rows).most_common(8)),
           "type_only": score(rows, "type_only"), "type_and_cues": score(rows, "type_and_cues")}
    print(json.dumps(out, indent=1))


if __name__ == "__main__":
    main(sys.argv[1:])
