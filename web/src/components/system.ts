// The pure parts of the System page: the shapes the server answers with (GET /api/services, /api/proxy/doctor,
// /api/engines and /api/meter, the documents `aimux status`, `aimux model proxy doctor`, `aimux engine list` and
// `aimux cost` print as JSON) and the words the page puts on them, which are the commands' words.

export interface Attention { problem: string; fix: string; }

export interface Service {
  name: string;
  state: 'ok' | 'degraded' | 'down' | 'not installed' | string;
  reason?: string;
  build?: string;
  build_note?: string;
  started_at?: string;
  address?: string;
  last_activity?: string;
  activity_note?: string;
}

export interface ServicesDoc { cli_build: string; services: Service[]; attention: Attention[]; }

export interface Finding { id: string; level: 'ok' | 'warn' | 'fail' | string; detail: string; fix?: string; }

// allowance: the plan allowance the proxy last saw, a line per engine; absent until an answer has said.
export interface DoctorDoc { port: number; verdict: string; findings: Finding[]; allowance?: string[]; }

export interface Engine {
  name: string;
  on: boolean;
  type: string;
  auth?: string;
  url?: string;
  key_at?: string;
  running?: boolean; // absent when the proxy did not say
  stated: boolean;
}

export interface Role { role: string; entry?: string; model?: string; engine?: string; note?: string; }

export interface Subagent { name: string; defined_in: string; model?: string; runs_on?: string; from_role?: boolean; }

// A budget as GET /api/engines carries it; line is controller.BudgetLine's words.
export interface Budget { engine: string; state: string; line: string; }
export interface EnginesDoc { port: number; engines: Engine[]; roles: Role[]; subagents: Subagent[]; budgets?: Budget[]; budgets_error?: string; }

// A budget's state, in the page's levels: past its warning is warn, at its limit fail.
export function budgetLevel(state: string): 'ok' | 'warn' | 'fail' {
  if (state === 'reached') return 'fail';
  if (state === 'warn') return 'warn';
  return 'ok';
}

export interface MeterRow {
  key: string;
  requests: number;
  failed?: number;
  input_tokens?: number;
  cached_input_tokens?: number;
  output_tokens?: number;
  estimated?: boolean; // a call in the row had estimated usage
  models?: string[];
  engines?: string[];
}

export interface MeterDoc {
  rows: MeterRow[] | null;
  total?: MeterRow;
  unmatched?: number;
  skipped?: number;
  torn?: number;
  no_usage?: number;
  incomplete?: boolean; // lines were skipped, torn or missing
  files?: number; // ledger files read; 0: nothing has written a ledger here yet
}

// A token count short enough for a table cell: 950, 1.0k, 136k, 7.9M, 43M.
export function shortTokens(n: number | undefined): string {
  if (n === undefined || n === null) return '-';
  for (const [size, unit] of [[1e6, 'M'], [1e3, 'k']] as const) {
    if (n >= size) {
      const v = n / size;
      return (v >= 10 ? String(Math.round(v)) : v.toFixed(1)) + unit;
    }
  }
  return String(n);
}

// How long ago a time was, largest unit only.
export function ago(iso: string | undefined, now: number): string {
  const at = iso ? Date.parse(iso) : NaN;
  if (!Number.isFinite(at)) return '-';
  const seconds = Math.max(0, Math.floor((now - at) / 1000));
  if (seconds >= 86400) return `${Math.floor(seconds / 86400)}d`;
  if (seconds >= 3600) return `${Math.floor(seconds / 3600)}h`;
  if (seconds >= 60) return `${Math.floor(seconds / 60)}m`;
  return `${seconds}s`;
}

// A build as `aimux status` shows it: the commit count of v0.14.0-326-g2b30bc09, else the version itself.
export function buildNumber(version: string | undefined): string {
  if (!version) return '-';
  return /^v?[\d.]+-(\d+)-g[0-9a-f]+/.exec(version)?.[1] ?? version;
}

// What an engine's row says, in the words of `aimux engine list`. differs: the file and the running proxy
// disagree, which `aimux setup --apply` settles.
export function engineWords(e: Engine): { file: string; running: string; differs: boolean } {
  let file = 'off';
  if (e.type === 'not in the file') file = '-';
  else if (!e.stated) file = 'not stated';
  else if (e.on) file = 'on';
  if (e.running === undefined || e.running === null) return { file, running: '-', differs: false };
  return { file, running: e.running ? 'yes' : 'no', differs: e.stated && e.running !== e.on };
}

const things = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

// The diagnosis in one line, as `aimux model proxy doctor` heads its findings.
export function verdictLine(findings: Finding[]): string {
  const fails = findings.filter(f => f.level === 'fail').length;
  const warns = findings.filter(f => f.level === 'warn').length;
  if (fails > 0 && warns > 0) return `${things(fails, 'thing is', 'things are')} failing, ${things(warns, 'thing', 'things')} to look at.`;
  if (fails > 0) return `${things(fails, 'thing is', 'things are')} failing.`;
  if (warns > 0) return `${things(warns, 'thing', 'things')} to look at; nothing is failing.`;
  return 'Nothing to fix.';
}

// Whether a fix is a command to run, rather than advice in words: it starts with a program this machine has.
export function isCommand(fix: string): boolean {
  return /^(aimux|claude|codex) \S/.test(fix);
}

// A service's last activity: how long ago and what it was, or whichever of the two there is.
export function activityText(s: Pick<Service, 'last_activity' | 'activity_note'>, now: number): string {
  const parts = [s.last_activity ? `${ago(s.last_activity, now)} ago` : '', s.activity_note ?? ''].filter(Boolean);
  return parts.length > 0 ? parts.join(' · ') : '-';
}

// What the meter's figures leave out or cannot vouch for, a sentence each; empty when there is nothing to say.
export function meterNotes(doc: MeterDoc): string[] {
  const rows = doc.rows ?? [];
  if (doc.files === 0) return ['No ledger has been written on this machine yet.'];
  const notes: string[] = [];
  if (rows.length === 0) notes.push('No model calls passed the proxy in this time.');
  if (doc.incomplete) notes.push('The ledger has lines that could not be counted, so these figures are low.');
  const outside = [
    doc.skipped ? `${doc.skipped} of another schema` : '',
    doc.torn ? `${doc.torn} torn` : '',
  ].filter(Boolean);
  if (outside.length > 0) notes.push(`Not in the table: ${outside.join(', ')}.`);
  if (doc.unmatched === 1) notes.push('1 call with no session is counted in a row of its own.');
  else if (doc.unmatched) notes.push(`${doc.unmatched} calls with no session are counted in a row of their own.`);
  if (doc.no_usage) notes.push(`${doc.no_usage} of the calls counted carried no token figures.`);
  if (rows.some(r => r.estimated)) notes.push('~ marks tokens that are partly estimated.');
  return notes;
}

// GET /api/findings: what is worth a look and what to do about it, the report `aimux findings --json` prints.
export interface FindingRow { name: string; value: string; }
export interface UsageFinding { id: string; level: 'warn' | 'note' | string; title: string; rows: FindingRow[]; fix?: string; }
export interface FindingsDoc { findings: UsageFinding[]; incomplete?: boolean; files?: number; }

// GET /api/meter?by=tool: the ledger's tool calls per tool, what `aimux cost --by tool --json` prints.
export interface ToolRow { server?: string; tool: string; calls: number; failed: number; timed: number; duration_ms: number; }
export interface ToolDoc { rows: ToolRow[] | null; total?: ToolRow; not_returned?: number; reported?: number; incomplete?: boolean; files?: number; }

// GET /api/meter?by=subagent: subagent runs by kind and what their tools show they did.
export interface SubagentWorkRow { type: string; did: string; runs: number; model_calls: number; tool_calls: number; tokens: number; }
export interface SubagentDoc { rows: SubagentWorkRow[] | null; total?: SubagentWorkRow; incomplete?: boolean; files?: number; }

// A duration for a table cell: 29ms, 4.2s, 2.0m, 1.5h.
export function shortDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return '-';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms < 3_600_000) return `${(ms / 60_000).toFixed(1)}m`;
  return `${(ms / 3_600_000).toFixed(1)}h`;
}

// The time a tool's calls took: the sum over those timed, with how many those are when not all; a dash when none
// was timed, since the harness reports a duration and not for every call.
export function toolTime(r: Pick<ToolRow, 'calls' | 'timed' | 'duration_ms'>): string {
  if (!r.timed) return '-';
  const sum = shortDuration(r.duration_ms);
  return r.timed < r.calls ? `${sum} (${r.timed} of ${r.calls})` : sum;
}

// What the findings section says when there is nothing to list.
export function noFindings(doc: FindingsDoc, since: string): string {
  const window = since === 'all' ? 'everything recorded' : `the last ${since}`;
  return doc.files === 0
    ? `Nothing worth a look in ${window}. No ledger has been written on this machine yet, so this covers the services and sandboxes only.`
    : `Nothing worth a look in ${window}.`;
}

// What the tool table leaves out, a sentence each.
export function toolNotes(doc: ToolDoc): string[] {
  const notes: string[] = [];
  if (doc.files === 0) return ['No ledger has been written on this machine yet.'];
  if ((doc.rows ?? []).length === 0) notes.push('No tool calls were recorded in this time.');
  if (doc.not_returned) notes.push(`${doc.not_returned} ${doc.not_returned === 1 ? 'call' : 'calls'} a model asked for never came back.`);
  if (doc.reported) notes.push(`${doc.reported} reported by a harness with no record of the call.`);
  if (doc.incomplete) notes.push('The ledger has lines that could not be counted, so these figures are low.');
  return notes;
}

// The System tab's first screen, as GET /api/system/overview serves controller.SystemOverview.
export interface OverviewItem {
  id: string; text: string; level: string; page: string; session?: string; fix?: string;
  kind?: string; service?: string; row?: string; evidence?: string[];
}

// An action an item on the overview offers (GET /api/actions), and the preview of what it would do.
export interface ActionInfo { id: string; item: string; label: string; reversible: boolean; undo?: string; }
export interface ActionPreview { text: string; digest: string; }

// actionFor is the action an item offers, or null: the same list aimux findings --fix takes.
export function actionFor(actions: ActionInfo[] | null | undefined, itemId: string): ActionInfo | null {
  return actions?.find(a => a.item === itemId) ?? null;
}

// applyBody is the POST /api/actions/{id} body that applies an action against the preview the owner saw; null
// while an action that cannot be undone still lacks its second confirmation.
export function applyBody(a: ActionInfo, p: ActionPreview, undoConfirmed: boolean): { digest: string; confirm_undo: boolean } | null {
  if (!a.reversible && !undoConfirmed) return null;
  return { digest: p.digest, confirm_undo: !a.reversible };
}
export interface OverviewPage { id: string; key: string; name: string; line: string; level: string; window: string; }
export interface OverviewDoc { verdict: string[]; level: string; needs_you: OverviewItem[]; pages: OverviewPage[]; }

// pageForKey is the page a pressed key opens ("1" to "7"), or null; keys typed into a field never count.
export function pageForKey(doc: OverviewDoc | null, key: string, typing: boolean): string | null {
  if (typing || !doc) return null;
  return doc.pages.find(p => p.key === key)?.id ?? null;
}

// tabFromHash is the tab a link opens: #system (aimux's notification of a new item that needs you) opens the
// System tab; anything else, fallback.
export function tabFromHash(hash: string, fallback: string): string {
  return hash === '#system' ? 'system' : fallback;
}

// A correction as GET /api/evals/corrections gives it: the fields the Evals page shows.
export interface Correction {
  case_key: string; session_id: string; project?: string; captured_at: string; kind: string; failure_type?: string | null;
  correction: { text?: string }; // what you said (Go's Said field)
}
export interface CorrectionList { items: Correction[]; unreadable: number; }

// correctionType is the TYPE column, worded as the TUI's Evals page words it: the failure type, "-" for an error
// without one, "(preference)" for a preference.
export function correctionType(c: { kind: string; failure_type?: string | null }): string {
  if (c.kind !== 'error') return '(preference)';
  return c.failure_type || '-';
}
