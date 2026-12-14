import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import rules  # noqa: E402


def write_subagent(root, name, brief, tools, meta):
    os.makedirs(root, exist_ok=True)
    lines = [{"type": "user", "isSidechain": True, "message": {"content": brief}}]
    for name_, inp in tools:
        lines.append({"type": "assistant", "message": {"content": [{"type": "tool_use", "name": name_, "input": inp}]}})
    with open(os.path.join(root, name + ".jsonl"), "w") as f:
        f.write("\n".join(json.dumps(x) for x in lines) + "\n")
    if meta is not None:
        with open(os.path.join(root, name + ".meta.json"), "w") as f:
            json.dump(meta, f)


class Brief(unittest.TestCase):
    def test_unwraps_a_teammate_message(self):
        self.assertEqual(rules.brief_text('<teammate-message teammate_id="lead" summary="x">\nFix the test\n</teammate-message>'),
                         "Fix the test")
        self.assertEqual(rules.brief_text([{"type": "text", "text": "Read a.go"}]), "Read a.go")
        self.assertEqual(rules.brief_text(None), "")


class Collect(unittest.TestCase):
    def test_labels_each_subagent_by_what_it_did(self):
        d = tempfile.mkdtemp()
        sub = os.path.join(d, "proj", "sess", "subagents")
        write_subagent(sub, "agent-a", "Find where the ledger writes tool calls", [("Grep", {}), ("Read", {})],
                       {"agentType": "Explore", "description": "find ledger writes"})
        write_subagent(sub, "agent-b", "Implement the fix in a.go", [("Read", {}), ("Edit", {"file_path": "a.go"})],
                       {"agentType": "general-purpose"})
        write_subagent(sub, "agent-c", "Say hello", [], {"agentType": "general-purpose"})  # no tools: no label
        write_subagent(sub, "agent-d", "Review the diff", [("Bash", {"command": "git diff"})], None)  # no meta
        rows = sorted(rules.collect([os.path.join(sub, f) for f in os.listdir(sub) if f.endswith(".jsonl")]),
                      key=lambda r: r["brief"])
        self.assertEqual([(r["brief"], r["agent_type"], r["kind"]) for r in rows],
                         [("Find where the ledger writes tool calls", "Explore", "understand"),
                          ("Implement the fix in a.go", "general-purpose", "implement"),
                          ("Review the diff", "", "review")])


class Predict(unittest.TestCase):
    def test_type_alone(self):
        self.assertEqual(rules.by_type("Explore", "anything"), "understand")
        self.assertEqual(rules.by_type("autoworkflow:reviewer", ""), "review")
        self.assertEqual(rules.by_type("web-fetch", ""), "look_up")
        self.assertIsNone(rules.by_type("general-purpose", "Implement the fix"))  # type says nothing

    def test_type_then_cues(self):
        self.assertEqual(rules.by_type_and_cues("Explore", "Implement the fix"), "understand")  # the type wins
        self.assertEqual(rules.by_type_and_cues("general-purpose", "Implement the change in a.go and run go test"), "implement")
        self.assertEqual(rules.by_type_and_cues("general-purpose", "Review PR 12 for correctness"), "review")
        self.assertEqual(rules.by_type_and_cues("general-purpose", "Search the web for vLLM routing papers"), "look_up")
        self.assertEqual(rules.by_type_and_cues("general-purpose", "Draft a one-page doc for the README"), "write")
        self.assertEqual(rules.by_type_and_cues("general-purpose", "Explain how the hedge works in decide.go"), "understand")
        self.assertIsNone(rules.by_type_and_cues("general-purpose", "Hello there"))


class Score(unittest.TestCase):
    def test_accuracy_coverage_and_confusion(self):
        rows = [{"kind": "implement", "p": "implement"}, {"kind": "implement", "p": None},
                {"kind": "review", "p": "implement"}, {"kind": "look_up", "p": "look_up"}]
        s = rules.score(rows, "p")
        self.assertEqual((s["n"], s["decided"], s["right"]), (4, 3, 2))
        self.assertAlmostEqual(s["accuracy_when_decided"], 2 / 3)
        self.assertAlmostEqual(s["coverage"], 3 / 4)
        self.assertAlmostEqual(s["accuracy_all"], 2 / 4)  # an abstain counts as wrong here
        self.assertEqual(s["confusion"]["review"]["implement"], 1)
        self.assertEqual(rules.score([], "p")["n"], 0)


if __name__ == "__main__":
    unittest.main()
