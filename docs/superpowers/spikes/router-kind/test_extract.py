import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import extract as x  # noqa: E402


def user(text, source="typed", **kw):
    d = {"type": "user", "entrypoint": "cli", "promptSource": source, "message": {"content": text}, "timestamp": "t"}
    d.update(kw)
    return d


def tool(name, **inp):
    return {"type": "assistant", "message": {"content": [{"type": "tool_use", "name": name, "input": inp}]}}


class ToolKind(unittest.TestCase):
    def test_edits_split_by_file(self):
        self.assertEqual(x.tool_kind("Edit", {"file_path": "/a/b.go"}), "edit_code")
        self.assertEqual(x.tool_kind("Write", {"file_path": "/a/README.MD"}), "edit_prose")
        self.assertEqual(x.tool_kind("Edit", {}), "edit_code")  # no path: counts as code, not prose

    def test_shell(self):
        self.assertEqual(x.tool_kind("Bash", {"command": "cd x && go test ./..."}), "build")
        self.assertEqual(x.tool_kind("Bash", {"command": "gh pr diff 12"}), "review")
        self.assertEqual(x.tool_kind("Bash", {"command": "sed -n 1,20p a.go"}), "local")
        self.assertIsNone(x.tool_kind("Bash", {"command": "open http://x"}))

    def test_agents_skills_mcp(self):
        self.assertEqual(x.tool_kind("Agent", {"subagent_type": "Explore"}), "local")
        self.assertEqual(x.tool_kind("Agent", {"subagent_type": "autoworkflow:reviewer"}), "review")
        self.assertIsNone(x.tool_kind("Agent", {"subagent_type": "general-purpose"}))
        self.assertEqual(x.tool_kind("Skill", {"skill": "qa-tools:pr-review"}), "review")
        self.assertEqual(x.tool_kind("mcp__slack__search_messages", {}), "external")
        self.assertEqual(x.tool_kind("mcp__google_workspace__create_doc", {}), "edit_prose")
        self.assertIsNone(x.tool_kind("mcp__playwright__browser_click", {}))


class Label(unittest.TestCase):
    def test_precedence(self):
        self.assertEqual(x.label({"local", "external", "edit_code"}), "implement")
        self.assertEqual(x.label({"build"}), "implement")
        self.assertEqual(x.label({"edit_prose", "review", "external"}), "write")
        self.assertEqual(x.label({"review", "local"}), "review")
        self.assertEqual(x.label({"external", "local"}), "look_up")
        self.assertEqual(x.label({"local"}), "understand")
        self.assertIsNone(x.label(set()))


class Turns(unittest.TestCase):
    def test_a_turn_runs_to_the_next_typed_message(self):
        lines = [user("please fix the failing budget test in cmd"), tool("Read", file_path="a.go"),
                 tool("Edit", file_path="a.go"),
                 user("what does the ledger index hold for tool calls?"), tool("Grep", pattern="x")]
        got = [(t, sorted(s)) for t, _, s in x.turns(lines)]
        self.assertEqual(got, [("please fix the failing budget test in cmd", ["edit_code", "local"]),
                               ("what does the ledger index hold for tool calls?", ["local"])])

    def test_a_left_out_typed_message_still_ends_the_turn(self):
        # "ok go" is too short to keep, but its own tool calls must not be added to the request before it.
        lines = [user("explain how the router hedges a slow call"), tool("Read", file_path="d.go"),
                 user("ok go"), tool("Bash", command="git ship -m x a.go"),
                 user("and what does the ledger hold for it?"), tool("Grep", pattern="x")]
        got = [(t, sorted(s)) for t, _, s in x.turns(lines)]
        self.assertEqual(got, [("explain how the router hedges a slow call", ["local"]),
                               ("and what does the ledger hold for it?", ["local"])])

    def test_not_typed_requests_are_skipped(self):
        self.assertIsNone(x.typed_text(user("ok go")))  # an acknowledgement, under MIN_CHARS
        self.assertIsNone(x.typed_text(user("<command-name>/model</command-name> and more text here")))
        self.assertIsNone(x.typed_text(user("a long enough automated prompt here", source="sdk")))
        self.assertIsNone(x.typed_text(user("a long enough sidechain prompt here", isSidechain=True)))
        self.assertEqual(x.typed_text(user("  a queued request with enough text  ", source="queued")),
                         "a queued request with enough text")
        # exactly MIN_CHARS characters is kept, one fewer is not
        self.assertIsNotNone(x.typed_text(user("a" * x.MIN_CHARS)))
        self.assertIsNone(x.typed_text(user("a" * (x.MIN_CHARS - 1))))

    def test_collect_drops_duplicates_and_tool_free_turns(self, ):
        import json
        import tempfile
        d = tempfile.mkdtemp()
        p = os.path.join(d, "proj", "s1.jsonl")
        os.makedirs(os.path.dirname(p))
        lines = [user("explain how the router hedges a slow call"), tool("Read", file_path="d.go"),
                 user("Explain how the router  hedges a slow call"), tool("Read", file_path="d.go"),
                 user("thanks, that is really helpful to know"), ]
        with open(p, "w") as f:
            f.write("\n".join(json.dumps(line) for line in lines) + "\nnot json\n")
        rows = x.collect([p])
        self.assertEqual([(r["kind"], r["session"], r["project"]) for r in rows], [("understand", "s1", "proj")])


class WritePrivate(unittest.TestCase):
    def test_a_bare_name_and_an_existing_open_file(self):
        import stat
        import tempfile
        d = tempfile.mkdtemp()
        old = os.getcwd()
        os.chdir(d)
        try:
            x.write_private("rows.jsonl", [{"a": 1}])  # no folder in the path
            self.assertEqual(open("rows.jsonl").read(), '{"a": 1}\n')
            os.chmod("rows.jsonl", 0o644)  # a file someone left readable
            x.write_private("rows.jsonl", [{"b": 2}])
            self.assertEqual(stat.S_IMODE(os.stat("rows.jsonl").st_mode), 0o600)
            self.assertEqual(open("rows.jsonl").read(), '{"b": 2}\n')
            x.write_private(os.path.join("new", "dir", "rows.jsonl"), [])
            self.assertEqual(stat.S_IMODE(os.stat(os.path.join("new", "dir")).st_mode), 0o700)  # the folder holding the file
        finally:
            os.chdir(old)


class Sample(unittest.TestCase):
    def test_caps_each_kind_and_is_repeatable(self):
        rows = [{"kind": k, "prompt": f"{k}{i}"} for k in x.KINDS for i in range(5)]
        a, b = x.sample(rows, 2), x.sample(rows, 2)
        self.assertEqual(a, b)
        self.assertEqual(len(a), 10)
        self.assertEqual({r["kind"] for r in a}, set(x.KINDS))


if __name__ == "__main__":
    unittest.main()
