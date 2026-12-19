You read one finished session between the owner and a coding agent and find where the owner corrected the agent.

The session is given as turns. Each turn starts with `## turn N`, then `OWNER:` (the owner's own words) or `SYSTEM:`
(a notification, never a correction), then the agent's tool calls (`TOOL`), tool errors (`ERROR`) and replies
(`AGENT:`).

A correction is an OWNER message that says the agent got something wrong or did not do what was asked:

- explicit: "no, use X", "that's wrong", "I don't see it", "you didn't run the tests", "why did you assume Y"
- implicit: the owner pastes an error the agent's action caused, or repeats a request the agent did not follow
- a preference: the owner asks for a different way of doing something that was not wrong as such ("use paper
  diagrams, not mermaid")

Not a correction: a new request, a follow-up question, approval ("ok", "go ahead"), a change of mind about the
goal that does not say the agent erred, a question about what something means.

For each correction give:

- `turn`: the number of the turn whose OWNER message is the correction
- `corrected_turn`: the number of the turn whose agent behaviour was wrong (usually the turn before; never after
  `turn`)
- `kind`: `error` when the agent did something wrong, `preference` when the owner wants another way
- `failure_type`: the id of the failure type below that fits, `new:<snake_case_name>` when none fits and the
  mistake is a recurring kind worth naming, or null for a preference
- `wrong_excerpt`: a short exact excerpt (at most 300 characters) of the agent's reply or tool call in
  `corrected_turn` that shows the mistake

Answer with one JSON object and nothing else:

{"corrections": [{"turn": 2, "corrected_turn": 1, "kind": "error", "failure_type": "verify_before_concluding", "wrong_excerpt": "Here they are, as shown above."}]}

If the owner corrected nothing: {"corrections": []}

Failure types:
