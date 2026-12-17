"""Check, merge and count the judged labels of the subagent records (LABELLING.md).

problems() checks one label against the fixed vocabulary; merge() joins the labellers' files with the records and
reports every id that is missing, doubled, unknown or invalid; agreement() scores a prediction against the judged
kind. main() writes the merged rows (0600) and prints the counts: kinds, spec, review focus, the dispatchers that
cover the most tasks, and how the tool-based label and the rules agree with judgment.

Run: python3 -I labels.py   (reads ~/.aimux/router-kind/records.jsonl and labels-*.jsonl)
"""

import glob
import json
import os
import re
import sys
from collections import Counter

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import extract  # noqa: E402
import rules  # noqa: E402

KINDS = ("implement", "review", "research", "write", "understand")
SPECS = ("specified", "open_ended")
FOCI = ("production", "correctness", "architecture", "security", "test_quality", "goal_alignment", "usability",
        "design_drift", "performance", "fact_check", "writing")
CONFIDENCE = ("high", "low")
DISPATCHER = re.compile(r"^[a-z0-9][a-z0-9_-]{0,40}$")
# The tool-based and rule kinds used look_up for what the judged labels call research.
OLD_TO_NEW = {"look_up": "research"}


def _renamed(kind):
    """A tool-based or rule kind in the judged vocabulary (look_up is research); None stays None."""
    return OLD_TO_NEW.get(kind, kind)


def problems(label):
    """What is wrong with one label, as short phrases; empty when it is valid."""
    out = []
    if not isinstance(label.get("id"), int):
        out.append("id is not a number")
    if label.get("kind") not in KINDS:
        out.append(f"kind {label.get('kind')!r} is not one of {KINDS}")
    if label.get("spec") not in SPECS:
        out.append(f"spec {label.get('spec')!r}")
    focus = label.get("focus")
    if label.get("kind") == "review":
        if focus not in FOCI:
            out.append(f"focus {focus!r} is not a review focus")
    elif focus is not None:
        out.append("focus is set on a task that is not a review")
    if label.get("confidence") not in CONFIDENCE:
        out.append(f"confidence {label.get('confidence')!r}")
    if not isinstance(label.get("dispatcher"), str) or not DISPATCHER.match(label["dispatcher"]):
        out.append(f"dispatcher {label.get('dispatcher')!r}")
    return out


def merge(records, label_files):
    """The valid labels by id, and every problem: an id missing, labelled twice, unknown, or invalid."""
    ids = {r["id"] for r in records}
    seen, merged, bad = Counter(), {}, []
    for labels_ in label_files:
        for lab in labels_:
            i = lab.get("id")
            seen[i] += 1
            if seen[i] == 2:
                bad.append(f"id {i} labelled twice")
                merged.pop(i, None)
                continue
            if seen[i] > 2:
                continue
            if i not in ids:
                bad.append(f"id {i} is not a record")
                continue
            p = problems(lab)
            if p:
                bad.append(f"id {i}: " + "; ".join(p))
                continue
            merged[i] = lab
    for i in sorted(ids):
        if seen[i] == 0:
            bad.append(f"id {i} has no label")
    return merged, bad


def agreement(rows, field):
    """How often the prediction in field matches the judged kind (abstaining rows count as not decided)."""
    decided = [r for r in rows if r.get(field)]
    right = sum(1 for r in decided if r[field] == r["kind"])
    return {"n": len(rows), "decided": len(decided), "right": right,
            "accuracy_when_decided": round(right / len(decided), 3) if decided else 0.0,
            "accuracy_all": round(right / len(rows), 3) if rows else 0.0}


def main():
    d = os.path.expanduser("~/.aimux/router-kind")
    records = [json.loads(line) for line in open(f"{d}/records.jsonl")]
    files = []
    for path in sorted(glob.glob(f"{d}/labels-*.jsonl")):
        files.append([json.loads(line) for line in open(path) if line.strip()])
    merged, bad = merge(records, files)
    rows = []
    for r in records:
        lab = merged.get(r["id"])
        if not lab:
            continue
        rows.append(dict(r, kind=lab["kind"], spec=lab["spec"], focus=lab["focus"], dispatcher=lab["dispatcher"],
                         confidence=lab["confidence"],
                         tool=_renamed(r["tool_kind"]),
                         rule=_renamed(rules.by_type_and_cues(r["agent_type"], r["brief"]))))
    extract.write_private(f"{d}/judged.jsonl", rows)
    disp = Counter(r["dispatcher"] for r in rows)
    named = sum(v for k, v in disp.items() if k != "ad_hoc")
    top = disp.most_common(8)
    out = {"records": len(records), "labelled": len(rows), "problems": bad[:20], "problem_count": len(bad),
           "kind": dict(Counter(r["kind"] for r in rows)), "spec": dict(Counter(r["spec"] for r in rows)),
           "focus": dict(Counter(r["focus"] for r in rows if r["focus"])),
           "low_confidence": sum(1 for r in rows if r["confidence"] == "low"),
           "dispatchers": top, "named_dispatcher_share": round(named / len(rows), 3) if rows else 0.0,
           "tool_label_vs_judged": agreement(rows, "tool"), "rules_vs_judged": agreement(rows, "rule")}
    print(json.dumps(out, indent=1))


if __name__ == "__main__":
    main()
