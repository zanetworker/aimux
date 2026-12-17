# How to split a session into phases

You read the owner's interactive coding-agent sessions, one compact line per turn, and split each session into
phases: runs of consecutive turns that are the same kind of work. The point is to learn where a session changes
from one kind of work to another, because that is where a different model might fit.

Each session starts with `## session <id> (<project>, <N> turns)`. Each turn line is:

`<n> | <model(s) that answered> | <seconds> | <tools used, by count> | <files edited, or -> | <what the owner typed>`

Short messages ("ok", "go", "sounds good") continue the phase around them unless the tools after them change
(an "ok" after a design discussion followed by edits starts an implement phase).

## Kinds

| kind | The owner and agent are mainly |
|---|---|
| `design` | deciding what to build or how: discussing options, specs, plans, priorities, trade-offs, roadmaps |
| `implement` | changing code or configuration: edits, tests, builds |
| `review` | judging work: code review, checking findings, fact-checking, verifying something works |
| `research` | gathering information from outside the machine's code: web, papers, Slack, Jira, mail, other sessions |
| `write` | producing prose: docs, posts, slides, chapters, messages |
| `understand` | investigating code or a system on this machine: reading, tracing, debugging without fixing |
| `operate` | running things: git, PRs, CI, merges, releases, installs, upgrades, cluster and service work |

Use the owner's words and the tools together. Edits to `.md` files are `write` unless they are code docs written as
part of implementing. A phase is at least one turn; prefer fewer, longer phases over flipping on every turn: split
only where the work clearly changes for several turns.

## Output

One JSON object per session, one per line, in the order the sessions appear, nothing else. Phases cover turns 1 to
N exactly once, in order, with no gaps or overlaps:

```json
{"session": "<id>", "phases": [{"from": 1, "to": 14, "kind": "design", "confidence": "high"}, {"from": 15, "to": 40, "kind": "implement", "confidence": "low"}]}
```

`confidence` is `high` or `low`. Never copy the owner's words into the output.
