import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import records  # noqa: E402


def transcript(lines):
    d = tempfile.mkdtemp()
    p = os.path.join(d, "agent-x.jsonl")
    with open(p, "w") as f:
        f.write("\n".join(json.dumps(x) for x in lines) + "\n")
    return p


def a_tool(name, **inp):
    return {"type": "assistant", "message": {"content": [{"type": "tool_use", "name": name, "input": inp}]}}


class Activity(unittest.TestCase):
    def test_counts_tools_files_and_the_last_answer(self):
        p = transcript([
            {"type": "user", "message": {"content": "brief"}},
            a_tool("Read", file_path="/r/a.go"), a_tool("Read", file_path="/r/a.go"),
            a_tool("Edit", file_path="/r/b.md"), a_tool("Bash", command="go test ./..."),
            {"type": "assistant", "message": {"content": [{"type": "text", "text": "first"}]}},
            {"type": "assistant", "message": {"content": [{"type": "text", "text": "Done: fixed it.\nMore."}]}},
        ])
        a = records.activity(p)
        self.assertEqual(a["tools"], {"Read": 2, "Edit": 1, "Bash": 1})
        self.assertEqual(a["edited"], ["b.md"])
        self.assertEqual(a["read"], ["a.go"])
        self.assertEqual(a["commands"], ["go test ./..."])
        self.assertEqual(a["answer"], "Done: fixed it.\nMore.")

    def test_bounds(self):
        long_cmd = "x" * 500
        p = transcript([{"type": "user", "message": {"content": "b"}}] +
                       [a_tool("Bash", command=f"{i} {long_cmd}") for i in range(20)] +
                       [{"type": "assistant", "message": {"content": [{"type": "text", "text": "y" * 5000}]}}])
        a = records.activity(p)
        self.assertEqual(len(a["commands"]), records.MAX_ITEMS)
        self.assertTrue(all(len(c) <= records.MAX_CMD for c in a["commands"]))
        self.assertEqual(len(a["answer"]), records.MAX_ANSWER)

    def test_empty_transcript(self):
        a = records.activity(transcript([{"type": "user", "message": {"content": "b"}}]))
        self.assertEqual((a["tools"], a["edited"], a["answer"]), ({}, [], ""))


class Pick(unittest.TestCase):
    def test_stratified_by_the_tool_label_and_repeatable(self):
        rows = [{"kind": k, "brief": f"{k}{i}"} for k in ("implement", "review") for i in range(10)]
        a, b = records.pick(rows, 3), records.pick(rows, 3)
        self.assertEqual(a, b)
        self.assertEqual(sorted(r["kind"] for r in a), ["implement"] * 3 + ["review"] * 3)
        self.assertEqual(len(records.pick(rows, 50)), 20)  # fewer than asked: all of them


if __name__ == "__main__":
    unittest.main()
