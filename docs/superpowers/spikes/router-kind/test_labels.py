import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import labels  # noqa: E402

OK = {"id": 1, "kind": "review", "spec": "specified", "focus": "security", "dispatcher": "pr-review", "confidence": "high"}


class Check(unittest.TestCase):
    def test_a_good_label(self):
        self.assertEqual(labels.problems(OK), [])
        self.assertEqual(labels.problems(dict(OK, kind="implement", focus=None)), [])

    def test_vocabulary(self):
        self.assertIn("kind", " ".join(labels.problems(dict(OK, kind="look_up"))))
        self.assertIn("spec", " ".join(labels.problems(dict(OK, spec="vague"))))
        self.assertIn("focus", " ".join(labels.problems(dict(OK, focus="speed"))))
        self.assertIn("focus", " ".join(labels.problems(dict(OK, kind="write", focus="security"))))  # focus only on review
        self.assertIn("focus", " ".join(labels.problems(dict(OK, focus=None))))  # a review needs one
        self.assertIn("confidence", " ".join(labels.problems(dict(OK, confidence="medium"))))
        self.assertIn("dispatcher", " ".join(labels.problems(dict(OK, dispatcher="PR Review!"))))
        self.assertIn("id", " ".join(labels.problems(dict(OK, id="1"))))


class Merge(unittest.TestCase):
    def test_every_record_labelled_once(self):
        records = [{"id": 1}, {"id": 2}]
        merged, bad = labels.merge(records, [[OK], [dict(OK, id=2, kind="write", focus=None)]])
        self.assertEqual(sorted(merged), [1, 2])
        self.assertEqual(bad, [])

    def test_missing_duplicate_unknown_and_invalid(self):
        records = [{"id": 1}, {"id": 2}, {"id": 3}]
        merged, bad = labels.merge(records, [[OK, dict(OK)], [dict(OK, id=9)], [dict(OK, id=3, kind="x")]])
        text = " | ".join(bad)
        self.assertIn("id 1 labelled twice", text)
        self.assertIn("id 9 is not a record", text)
        self.assertIn("id 3", text)
        self.assertIn("id 2 has no label", text)
        self.assertEqual(sorted(merged), [])  # a doubled id is dropped: its two labels may disagree


class Agreement(unittest.TestCase):
    def test_rule_against_judged(self):
        rows = [{"kind": "review", "rule": "review"}, {"kind": "research", "rule": "implement"},
                {"kind": "write", "rule": None}]
        a = labels.agreement(rows, "rule")
        self.assertEqual((a["n"], a["decided"], a["right"]), (3, 2, 1))


if __name__ == "__main__":
    unittest.main()
