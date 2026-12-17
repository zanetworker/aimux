# How to label a subagent task

You read records of tasks that a coding agent handed to a subagent, and say what kind of work each task was. Judge
the task the brief asked for, using what the subagent did and answered to settle doubt. Ignore `tool_kind`: it is a
guess from tool use and often wrong (a reviewer that runs tests is not implementing; a researcher that saves its
findings to a file is not writing).

Each record: `id`, `brief` (cut at 1,500 characters), `description`, `agent_type`, `project`, `did` (tools by
count, files read and edited, commands, the start of its last answer), `tool_kind`.

## Fields

**kind**, exactly one:

| kind | The task asked the subagent to |
|---|---|
| `implement` | change code or configuration: write, fix, refactor, wire, add tests, build or generate an artifact from code |
| `review` | judge existing work: code review, task review against a spec, fact-checking a text against sources, verifying claims or findings, auditing |
| `research` | gather information from outside this machine's code (web, papers, docs sites, Slack, Jira, Google, Granola, other sessions) and report it |
| `write` | produce or revise prose from material it already has or is given: a chapter, a section, a dossier from sources already gathered, a draft, edits to a document |
| `understand` | investigate code, files or a running system on this machine and explain it: trace, find where, map, debug without fixing |

When a task does two things, label the one the brief is mainly for. A "refresh this chapter so every fact is true"
task that researches and rewrites is `write` when the rewrite is the deliverable, `review` when the brief asks it to
check and report. A research task that writes its report to a file is `research`.

**spec**: `specified` when the brief names what to touch and how to tell it is done (files, steps, checks, an
output path and format); `open_ended` when the subagent has to find its own way.

**focus**, only when kind is `review`, else `null`. One of the pr-review lenses: `production`, `correctness`,
`architecture`, `security`, `test_quality`, `goal_alignment`, `usability`, `design_drift`, `performance`; or
`fact_check` (claims in a text against sources), or `writing` (style, clarity, editorial). Pick the main one. A
task review "against its spec, then quality" is `goal_alignment`.

**dispatcher**: a short name for the skill or recurring pattern that sent the task, when the brief shows it
(`pr-review`, `subagent-driven-development`, `book-refresh`, `book-fact-check`, `ai-news-feed`, `deep-research`,
`paper-diagram`, `fork`, ...), else `ad_hoc`. Lowercase, hyphens.

**confidence**: `high` or `low`.

## Output

One JSON object per record, one per line, in record order, nothing else:

```json
{"id": 17, "kind": "review", "spec": "specified", "focus": "fact_check", "dispatcher": "book-fact-check", "confidence": "high"}
```

Never copy text from the brief into the output.
