import { test } from "node:test";
import assert from "node:assert/strict";
import { parseAgents, parseSessions, mergeItems, resumeCommand } from "./sessions.ts";

const agentsJSON = JSON.stringify({
  agents: [
    { pid: 101, provider: "claude", status: "Active", project: "api", display_name: "claude:api", session_id: "s-run", model: "opus", working_dir: "/src/api" },
    { pid: 102, provider: "codex", status: "Idle", project: "web", display_name: "codex:web", session_id: "", model: "", working_dir: "/src/web" },
  ],
});

const sessionsJSON = JSON.stringify({
  count: 2,
  sessions: [
    { id: "s-run", provider: "claude", project: "/src/api", title: "Add idempotency keys", cwd: "/src/api", last_active: "2026-12-20T10:00:00Z", model: "opus", cost_usd: 1.25, resumable: true },
    { id: "s-old", provider: "claude", project: "/src/docs", title: "", first_prompt: "Document the header", cwd: "/src/docs", last_active: "2026-12-19T10:00:00Z", model: "sonnet", cost_usd: 0, resumable: true },
  ],
});

test("parseAgents reads aimux agents --json", () => {
  const a = parseAgents(agentsJSON);
  assert.equal(a.length, 2);
  assert.deepEqual(a[0], { id: "s-run", pid: 101, provider: "claude", status: "Active", project: "api", model: "opus", cwd: "/src/api", title: "claude:api", running: true });
  assert.equal(a[1].id, "102", "an agent with no session id is addressed by its pid");
});

test("parseSessions reads aimux sessions --json and titles untitled sessions by their first prompt", () => {
  const s = parseSessions(sessionsJSON);
  assert.equal(s.length, 2);
  assert.equal(s[1].title, "Document the header");
  assert.equal(s[1].running, false);
  assert.equal(s[0].cost, 1.25);
});

test("mergeItems lists running agents first and drops their copy from the past sessions", () => {
  const items = mergeItems(parseAgents(agentsJSON), parseSessions(sessionsJSON));
  assert.deepEqual(items.map((i) => i.id), ["s-run", "102", "s-old"]);
  assert.equal(items[0].running, true);
});

test("parse functions reject output that is not aimux JSON", () => {
  assert.throws(() => parseAgents("unknown command"), /aimux agents/);
  assert.throws(() => parseSessions("{}"), /aimux sessions/);
});

test("resumeCommand quotes paths with spaces and quotes", () => {
  assert.equal(resumeCommand({ id: "s-old", cwd: "/src/docs" }), "cd '/src/docs' && claude --resume 's-old'");
  assert.equal(resumeCommand({ id: "s", cwd: "/my repo/it's" }), "cd '/my repo/it'\\''s' && claude --resume 's'");
  assert.equal(resumeCommand({ id: "s", cwd: "" }), "claude --resume 's'");
});
