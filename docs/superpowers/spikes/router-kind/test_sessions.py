import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sessions  # noqa: E402


def user(text, ts, source="typed"):
    return {"type": "user", "entrypoint": "cli", "promptSource": source, "timestamp": ts, "message": {"content": text}}


def reply(ts, model="claude-opus-5-5", tools=(), inp=100, out=20, cached=1000, text=""):
    content = [{"type": "tool_use", "name": n, "input": i} for n, i in tools]
    if text:
        content.append({"type": "text", "text": text})
    return {"type": "assistant", "timestamp": ts, "message": {"model": model, "content": content,
            "usage": {"input_tokens": inp, "output_tokens": out, "cache_read_input_tokens": cached}}}


class Turns(unittest.TestCase):
    def test_a_session_as_turns(self):
        lines = [
            user("let's design the router so nobody feels it", "2026-12-01T10:00:00Z"),
            reply("2026-12-01T10:00:30Z", tools=[("Read", {"file_path": "/r/decide.go"})]),
            reply("2026-12-01T10:01:00Z", text="Here is a design."),
            user("ok", "2026-12-01T10:05:00Z"),  # short, still a turn: it ends the one before
            reply("2026-12-01T10:06:00Z", model="codex:gpt-6.2-sol", tools=[("Edit", {"file_path": "/r/a.go"})]),
        ]
        t = sessions.turns(lines)
        self.assertEqual(len(t), 2)
        self.assertEqual(t[0]["n"], 1)
        self.assertEqual(t[0]["text"], "let's design the router so nobody feels it")
        self.assertEqual(t[0]["tools"], {"Read": 1})
        self.assertEqual(t[0]["models"], ["claude-opus-5-5"])
        self.assertEqual((t[0]["in"], t[0]["cached"], t[0]["out"]), (200, 2000, 40))
        self.assertEqual(t[0]["seconds"], 60)
        self.assertEqual(t[1]["text"], "ok")
        self.assertEqual(t[1]["models"], ["codex:gpt-6.2-sol"])
        self.assertEqual(t[1]["edited"], ["a.go"])

    def test_text_is_cut_and_automated_lines_are_not_turns(self):
        lines = [user("x" * 1000, "2026-12-01T10:00:00Z"), reply("2026-12-01T10:00:01Z"),
                 user("an automated prompt of some length", "2026-12-01T10:01:00Z", source="sdk"),
                 reply("2026-12-01T10:01:02Z")]
        t = sessions.turns(lines)
        self.assertEqual(len(t), 1)
        self.assertEqual(len(t[0]["text"]), sessions.MAX_TURN_TEXT)
        self.assertEqual(t[0]["seconds"], 62)  # the automated prompt's reply still belongs to the open turn

    def test_no_typed_turns(self):
        self.assertEqual(sessions.turns([reply("2026-12-01T10:00:00Z")]), [])


class Pick(unittest.TestCase):
    def test_min_turns_and_spread_across_projects(self):
        cands = [{"project": p, "session": f"{p}{i}", "turns": 20} for p in ("a", "b") for i in range(10)]
        cands.append({"project": "c", "session": "c0", "turns": 5})  # too short
        got = sessions.pick(cands, total=6, min_turns=15, per_project=2)
        self.assertEqual(len(got), 4)  # two projects with turns enough, two each
        self.assertEqual(sorted({g["project"] for g in got}), ["a", "b"])
        self.assertEqual(got, sessions.pick(cands, total=6, min_turns=15, per_project=2))


if __name__ == "__main__":
    unittest.main()
