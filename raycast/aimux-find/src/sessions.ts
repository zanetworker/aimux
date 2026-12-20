// The data behind the Find Session command: running agents from `aimux agents --json`
// and past sessions from `aimux sessions --all --list --json`, merged into one list.
// No Raycast imports here, so it is tested with plain `node --test`.

export interface Item {
  sessionId: string; // "" for a running agent aimux has no session for yet
  pid?: number; // set for running agents only
  provider: string;
  status: string; // Active, Idle, Waiting, Error for running agents; "" for past sessions
  project: string;
  model: string;
  cwd: string;
  title: string;
  running: boolean;
  lastActive?: string;
  cost?: number;
  branch?: string;
  lastAction?: string;
}

interface AgentJSON {
  pid: number;
  provider: string;
  status: string;
  project: string;
  display_name: string;
  session_id: string;
  model: string;
  working_dir: string;
}

export interface TitleFields {
  title?: string;
  title_by?: string;
  custom_title?: string;
  ai_title?: string;
  first_prompt?: string;
}

interface SessionJSON extends TitleFields {
  id: string;
  provider: string;
  project: string;
  cwd?: string;
  last_active?: string;
  model?: string;
  cost_usd?: number;
  git_branch?: string;
  last_action?: string;
}

function parseDoc(raw: string, command: string): Record<string, unknown> {
  try {
    const doc = JSON.parse(raw);
    if (doc && typeof doc === "object") return doc as Record<string, unknown>;
  } catch {
    // fall through to the error below
  }
  throw new Error(`${command} did not print JSON: ${raw.slice(0, 120)}`);
}

export function parseAgents(raw: string): Item[] {
  const list = parseDoc(raw, "aimux agents --json").agents;
  if (!Array.isArray(list)) throw new Error('aimux agents --json printed no "agents" list');
  return (list as AgentJSON[]).map((a) => ({
    sessionId: a.session_id || "",
    pid: a.pid,
    provider: a.provider,
    status: a.status,
    project: a.project,
    model: a.model,
    cwd: a.working_dir,
    title: a.display_name,
    running: true,
  }));
}

// shownTitle picks a session's title in aimux's own order (history.ShownTitle): the owner's
// title, then Claude Code's /rename, then the namer's title, then Claude Code's ai-title, then
// the first message.
export function shownTitle(s: TitleFields): string {
  if (s.title && s.title_by === "owner") return s.title;
  return s.custom_title || s.title || s.ai_title || s.first_prompt || "";
}

export function parseSessions(raw: string): Item[] {
  const doc = parseDoc(raw, "aimux sessions --json");
  // An empty history prints {"count": 0, "sessions": null}.
  if (doc.sessions === null && doc.count === 0) return [];
  if (!Array.isArray(doc.sessions)) throw new Error('aimux sessions --json printed no "sessions" list');
  return (doc.sessions as SessionJSON[]).map((s) => ({
    sessionId: s.id,
    provider: s.provider,
    status: "",
    project: s.project,
    model: s.model ?? "",
    cwd: s.cwd ?? "",
    title: shownTitle(s) || s.id,
    running: false,
    lastActive: s.last_active,
    cost: s.cost_usd,
    branch: s.git_branch,
    lastAction: s.last_action,
  }));
}

// mergeItems lists every running process first (two processes may share one session) and
// leaves out the past sessions they are running. A running agent takes its session's title.
export function mergeItems(running: Item[], past: Item[]): Item[] {
  const bySession = new Map(past.map((p) => [p.sessionId, p]));
  const live = running.map((r) => {
    const p = r.sessionId ? bySession.get(r.sessionId) : undefined;
    return p ? { ...r, title: p.title, cost: p.cost, lastActive: p.lastActive, branch: p.branch } : r;
  });
  const liveSessions = new Set(running.map((r) => r.sessionId).filter(Boolean));
  return [...live, ...past.filter((p) => !liveSessions.has(p.sessionId))];
}

function shellQuote(s: string): string {
  return `'${s.replace(/'/g, `'\\''`)}'`;
}

// resumeFromDryRun turns `aimux resume --dry-run --json <id>` into a command to paste: aimux has
// already checked the resume (it refuses one that would break a profile's limits) and chosen
// the provider's command and the folder the session recorded.
export function resumeFromDryRun(raw: string): string {
  const doc = parseDoc(raw, "aimux resume --dry-run");
  // Builds before the profile check print the same command without checking anything.
  if (doc.profile_checked !== true) {
    throw new Error("This aimux does not check profiles before resuming; update aimux (brew upgrade aimux) to copy resume commands");
  }
  if (typeof doc.command !== "string" || !doc.command) throw new Error("aimux resume --dry-run printed no command");
  const dir = typeof doc.work_dir === "string" ? doc.work_dir : "";
  return dir ? `cd ${shellQuote(dir)} && ${doc.command}` : doc.command;
}

// canResume says whether Copy Resume Command is offered: aimux resumes Claude Code sessions only,
// and needs a session id.
export function canResume(item: Pick<Item, "provider" | "sessionId">): boolean {
  return item.provider === "claude" && item.sessionId !== "";
}
