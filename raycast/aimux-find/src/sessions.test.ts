import { test } from "node:test";
import assert from "node:assert/strict";
import { parseAgents, parseSessions, mergeItems, resumeFromDryRun, shownTitle, canResume } from "./sessions.ts";

const agentsJSON = JSON.stringify({
  agents: [
    { pid: 101, provider: "claude", status: "Active", project: "api", display_name: "claude:api", session_id: "s-run", model: "opus", working_dir: "/src/api" },
    { pid: 102, provider: "codex", status: "Idle", project: "web", display_name: "codex:web", session_id: "", model: "", working_dir: "/src/web" },
    { pid: 103, provider: "claude", status: "Waiting", project: "api", display_name: "claude:api #2", session_id: "s-run", model: "opus", working_dir: "/src/api" },
  ],
});

const sessionsJSON = JSON.stringify({
  count: 2,
  sessions: [
    { id: "s-run", provider: "claude", project: "/src/api", title: "Add idempotency keys", title_by: "owner", cwd: "/src/api", last_active: "2026-12-20T10:00:00Z", model: "opus", cost_usd: 1.25 },
    { id: "s-old", provider: "claude", project: "/src/docs", title: "", first_prompt: "Document the header", cwd: "/src/docs", model: "sonnet", cost_usd: 0 },
  ],
});

test("parseAgents keeps the process id apart from the session id", () => {
  const a = parseAgents(agentsJSON);
  assert.equal(a.length, 3);
  assert.equal(a[0].sessionId, "s-run");
  assert.equal(a[0].pid, 101);
  assert.equal(a[1].sessionId, "", "an agent with no session keeps an empty session id, never its pid");
  assert.equal(a[1].pid, 102);
});

test("parseSessions reads aimux sessions --json", () => {
  const s = parseSessions(sessionsJSON);
  assert.equal(s.length, 2);
  assert.equal(s[0].cost, 1.25);
  assert.equal(s[0].running, false);
});

test("parseSessions accepts an empty history, which aimux prints as null", () => {
  assert.deepEqual(parseSessions(JSON.stringify({ count: 0, sessions: null })), []);
});

test("parse functions reject output that is not aimux JSON", () => {
  assert.throws(() => parseAgents("unknown command"), /aimux agents/);
  assert.throws(() => parseSessions("{}"), /aimux sessions/);
  assert.throws(() => parseSessions(JSON.stringify({ count: 3, sessions: null })), /aimux sessions/);
});

test("mergeItems lists every running process once and drops their sessions from the past list", () => {
  const items = mergeItems(parseAgents(agentsJSON), parseSessions(sessionsJSON));
  assert.deepEqual(
    items.map((i) => [i.pid ?? null, i.sessionId]),
    [[101, "s-run"], [102, ""], [103, "s-run"], [null, "s-old"]],
  );
  assert.equal(items[0].title, "Add idempotency keys", "a running agent takes its session's title");
});

test("shownTitle follows aimux's order: owner title, rename, namer title, ai title, first prompt", () => {
  assert.equal(shownTitle({ title: "Mine", title_by: "owner", custom_title: "Renamed" }), "Mine");
  assert.equal(shownTitle({ title: "Namer's", title_by: "namer", custom_title: "Renamed" }), "Renamed");
  assert.equal(shownTitle({ title: "Namer's", title_by: "namer", ai_title: "AI" }), "Namer's");
  assert.equal(shownTitle({ ai_title: "AI", first_prompt: "first" }), "AI");
  assert.equal(shownTitle({ first_prompt: "first" }), "first");
  assert.equal(shownTitle({}), "");
});

test("resumeFromDryRun builds the command aimux checked, in the folder it recorded", () => {
  const out = JSON.stringify({ command: "/bin/claude --resume s-old", dry_run: true, profile_checked: true, work_dir: "/my repo/it's" });
  assert.equal(resumeFromDryRun(out), "cd '/my repo/it'\\''s' && /bin/claude --resume s-old");
  assert.equal(resumeFromDryRun(JSON.stringify({ command: "/bin/claude --resume s", dry_run: true, profile_checked: true, work_dir: "" })), "/bin/claude --resume s");
  assert.throws(() => resumeFromDryRun("refused"), /aimux resume/);
  assert.throws(() => resumeFromDryRun(JSON.stringify({ dry_run: true, profile_checked: true })), /aimux resume/);
});

test("resumeFromDryRun refuses an aimux build that does not check profiles before resuming", () => {
  const old = JSON.stringify({ command: "/bin/claude --resume s", dry_run: true, work_dir: "/src" });
  assert.throws(() => resumeFromDryRun(old), /update aimux/);
});

test("canResume offers a checked resume for Claude sessions only", () => {
  assert.equal(canResume({ provider: "claude", sessionId: "s" }), true);
  assert.equal(canResume({ provider: "codex", sessionId: "s" }), false);
  assert.equal(canResume({ provider: "claude", sessionId: "" }), false);
});
