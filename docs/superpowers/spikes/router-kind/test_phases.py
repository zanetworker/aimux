import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import phases  # noqa: E402

TURN = {"n": 1, "text": "let's design the router\nso nobody feels it", "tools": {"Read": 3, "Edit": 1, "Bash": 2},
        "edited": ["a.go"], "models": ["claude-opus-5-5"], "in": 10, "cached": 900, "out": 40, "seconds": 75}


class Line(unittest.TestCase):
    def test_one_line_per_turn(self):
        self.assertEqual(phases.line(TURN),
                         '1 | opus-5-5 | 75s | Read 3, Bash 2, Edit 1 | edited a.go | let\'s design the router so nobody feels it')

    def test_no_tools_or_model(self):
        self.assertEqual(phases.line(dict(TURN, tools={}, edited=[], models=[])),
                         "1 | - | 75s | - | - | let's design the router so nobody feels it")


class Check(unittest.TestCase):
    def test_phases_must_cover_every_turn_once(self):
        ok = [{"from": 1, "to": 3, "kind": "design", "confidence": "high"},
              {"from": 4, "to": 5, "kind": "implement", "confidence": "low"}]
        self.assertEqual(phases.problems(ok, 5), [])
        self.assertIn("gap", " ".join(phases.problems([dict(ok[0]), dict(ok[1], **{"from": 5})], 5)))
        self.assertIn("overlap", " ".join(phases.problems([dict(ok[0]), dict(ok[1], **{"from": 3})], 5)))
        self.assertIn("end", " ".join(phases.problems(ok, 6)))
        self.assertIn("kind", " ".join(phases.problems([dict(ok[0], kind="chat"), ok[1]], 5)))
        self.assertIn("order", " ".join(phases.problems([dict(ok[0], to=0), ok[1]], 5)))
        self.assertIn("empty", " ".join(phases.problems([], 5)))


class Batches(unittest.TestCase):
    def test_by_size_never_splitting_a_session(self):
        sessions = [{"session": s, "turns": [dict(TURN, n=i + 1) for i in range(k)]} for s, k in (("a", 3), ("b", 3), ("c", 1))]
        size = len(phases.render(sessions[0]))
        got = phases.batches(sessions, budget=size * 2)
        self.assertEqual([[s["session"] for s in b] for b in got], [["a", "b"], ["c"]])
        big = phases.batches(sessions, budget=1)  # a session bigger than the budget gets a batch of its own
        self.assertEqual(len(big), 3)


class Files(unittest.TestCase):
    def test_only_the_judges_files_are_read(self):
        import tempfile
        d = tempfile.mkdtemp()
        for name in ("phases-1.jsonl", "phases-12.jsonl", "phases-checked.jsonl", "phase-batch-1.txt"):
            open(os.path.join(d, name), "w").close()
        self.assertEqual([os.path.basename(f) for f in phases.judge_files(d)], ["phases-1.jsonl", "phases-12.jsonl"])


class Profile(unittest.TestCase):
    def test_shares_by_kind_and_changes(self):
        sessions = [{"session": "a", "project": "p", "turns": [dict(TURN, n=i, out=10, seconds=60) for i in (1, 2, 3, 4)]}]
        labelled = {"a": [{"from": 1, "to": 3, "kind": "design", "confidence": "high"},
                          {"from": 4, "to": 4, "kind": "implement", "confidence": "high"}]}
        p = phases.profile(sessions, labelled)
        self.assertEqual(p["turns"], {"design": 3, "implement": 1})
        self.assertEqual(p["seconds"], {"design": 180, "implement": 60})
        self.assertEqual(p["changes"], {"design->implement": 1})
        self.assertEqual(p["phases_per_session"], 2.0)


if __name__ == "__main__":
    unittest.main()
