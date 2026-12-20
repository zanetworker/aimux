// The data behind the Find Session command: running agents from `aimux agents --json`
// and past sessions from `aimux sessions --all --list --json`, merged into one list.
// No Raycast imports here, so it is tested with plain `node --test`.

export interface Item {
  id: string; // session id, or the pid of a running agent that has none
  pid?: number;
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

interface SessionJSON {
  id: string;
  provider: string;
  project: string;
  title?: string;
  first_prompt?: string;
  cwd?: string;
  last_active?: string;
  model?: string;
  cost_usd?: number;
  git_branch?: string;
  last_action?: string;
}

function parse<T>(raw: string, key: string, command: string): T[] {
  let doc: unknown;
  try {
    doc = JSON.parse(raw);
  } catch {
    throw new Error(`${command} did not print JSON: ${raw.slice(0, 120)}`);
  }
  const list = (doc as Record<string, unknown>)?.[key];
  if (!Array.isArray(list)) {
    throw new Error(`${command} printed no "${key}" list`);
  }
  return list as T[];
}

export function parseAgents(raw: string): Item[] {
  return parse<AgentJSON>(raw, "agents", "aimux agents --json").map((a) => ({
    id: a.session_id || String(a.pid),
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

export function parseSessions(raw: string): Item[] {
  return parse<SessionJSON>(raw, "sessions", "aimux sessions --json").map((s) => ({
    id: s.id,
    provider: s.provider,
    status: "",
    project: s.project,
    model: s.model ?? "",
    cwd: s.cwd ?? "",
    title: s.title || s.first_prompt || s.id,
    running: false,
    lastActive: s.last_active,
    cost: s.cost_usd,
    branch: s.git_branch,
    lastAction: s.last_action,
  }));
}

// mergeItems lists running agents first; a past session that is also running appears once,
// as the running agent, with the past session's title when the agent has only a display name.
export function mergeItems(running: Item[], past: Item[]): Item[] {
  const byId = new Map(past.map((p) => [p.id, p]));
  const live = running.map((r) => {
    const p = byId.get(r.id);
    return p ? { ...r, title: p.title, cost: p.cost, lastActive: p.lastActive } : r;
  });
  const liveIds = new Set(running.map((r) => r.id));
  return [...live, ...past.filter((p) => !liveIds.has(p.id))];
}

function shellQuote(s: string): string {
  return `'${s.replace(/'/g, `'\\''`)}'`;
}

// resumeCommand is the command that continues a session in a terminal, safe to paste.
export function resumeCommand(item: Pick<Item, "id" | "cwd">): string {
  const resume = `claude --resume ${shellQuote(item.id)}`;
  return item.cwd ? `cd ${shellQuote(item.cwd)} && ${resume}` : resume;
}
