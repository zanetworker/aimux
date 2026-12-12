// The pure parts of the Timeline tab: the shapes GET /api/timeline?by=span answers with (controller.WaterfallPage,
// what `aimux timeline --by span --json` prints, plus one window with every span placed), and the words the tab
// puts on them. Where a bar sits is the server's: `left` and `width` are fractions of the window, and the page
// only multiplies. Nothing here lays anything out.

export interface Sums {
  model_calls: number; model_failed: number;
  reasoned: number; not_reasoned: number; reasoned_unknown: number;
  input_tokens: number; cached_input_tokens: number; output_tokens: number;
  tool_calls: number; tool_failed: number; tool_timed: number; tool_ms: number;
}

export interface TimelineAgent { id: string; parent?: string; parent_assumed?: boolean; type?: string; depth: number; total: Sums; }

export interface Span {
  id: string; kind: 'model_call' | 'tool_call' | string; agent: string; depth: number;
  name: string; server?: string; asked_by?: string; turn?: string;
  start: string; end: string; timed: boolean;
  outcome?: string; error_type?: string; learned?: string; effort?: string;
  reasoned?: boolean; usage_unknown?: boolean;
  input_tokens?: number; cached_input_tokens?: number; output_tokens?: number;
  // Why a failed call failed (controller.FailureReason) and the facts it is said from.
  reason?: string; http_status?: number; limit?: string; asked?: string; request_id?: string; ttfb_ms?: number;
  request?: string; // what a model call sent, in words: size, images, upload time (controller.RequestLine)
  engine?: string;
  left: number; width: number;
}

export interface TimelineWindow { turn: string; index: number; of: number; latest: boolean; start: string; end: string; spans: Span[]; }

export interface TimelinePage {
  version: string;
  session: { id: string; harness?: string; harness_version?: string; place?: string };
  agents: TimelineAgent[];
  turns: { turn: string; start: string; end: string; spans: number }[];
  not_seen: string[]; not_returned: string[]; reported: number; incomplete: boolean;
  window: TimelineWindow;
}

// A duration as a table shows it: 29ms, 4.2s, 2.0m, 1.5h.
export function took(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return '?';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms < 3_600_000) return `${(ms / 60_000).toFixed(1)}m`;
  return `${(ms / 3_600_000).toFixed(1)}h`;
}

// How long a span ran, or '?' when nobody timed it.
export function spanTook(s: Pick<Span, 'start' | 'end' | 'timed'>): string {
  return s.timed ? took(Date.parse(s.end) - Date.parse(s.start)) : '?';
}

// What a row is called: the model with "reasoned" when its answer held reasoning, or the tool with its MCP server.
export function spanName(s: Pick<Span, 'kind' | 'name' | 'server' | 'reasoned' | 'asked'>): string {
  if (s.kind === 'tool_call') {
    const name = s.name || '(tool not named)';
    return s.server ? `${s.server}: ${name}` : name;
  }
  return (s.name || s.asked || '(model not named)') + (s.reasoned ? ' · reasoned' : '');
}

// Why a failed call failed, as the TUI says it: the controller's reason, else the tool's class of failure, else
// the raw outcome. Empty for an answered call.
export function failureText(s: Pick<Span, 'outcome' | 'reason' | 'error_type'>): string {
  if (!failed(s)) return '';
  return s.reason || s.error_type || s.outcome || '';
}

// The chosen call's facts beyond its id and tokens: the engine, the model asked for when another answered, why it
// failed, the time to its first byte, what the request sent and the engine's request id.
export function spanDetail(s: Pick<Span, 'engine' | 'name' | 'asked' | 'reason' | 'ttfb_ms' | 'request' | 'request_id'>): string[] {
  const out: string[] = [];
  if (s.engine) out.push(s.engine);
  if (s.asked && s.name) out.push(`asked for ${s.asked}`);
  if (s.reason) out.push(s.reason);
  if (s.ttfb_ms && s.ttfb_ms > 0) out.push(`first byte ${took(s.ttfb_ms)}`);
  if (s.request) out.push(s.request);
  if (s.request_id) out.push(s.request_id);
  return out;
}

// What a session with one or two model calls is, since a bar or two tell nothing alone; empty for a longer one.
// modelCalls is the session's count; spans holds its calls.
export function fewCallsLine(spans: Pick<Span, 'kind' | 'outcome' | 'reason' | 'error_type'>[], modelCalls: number): string {
  if (modelCalls < 1 || modelCalls > 2) return '';
  const models = spans.filter(s => s.kind === 'model_call');
  const last = models[models.length - 1];
  if (!last) return '';
  const what = modelCalls === 1 ? '1 model call' : '2 model calls; the last';
  return failed(last) ? `${what}, failed: ${failureText(last)}` : `${what}, answered`;
}

export function failed(s: Pick<Span, 'outcome'>): boolean {
  return !!s.outcome && s.outcome !== 'ok';
}

// Where a bar is drawn, as CSS: the server's fractions as percentages. A call nobody timed is a mark of fixed
// width where its result came back; one too short to see keeps a minimum width, since it happened.
export function barStyle(s: Pick<Span, 'left' | 'width' | 'timed'>): { left: string; width: string; minWidth: string } {
  const left = Math.min(Math.max(s.left, 0), 1);
  if (!s.timed) return { left: `${(left * 100).toFixed(3)}%`, width: '0%', minWidth: '4px' };
  const width = Math.min(Math.max(s.width, 0), 1 - left);
  return { left: `${(left * 100).toFixed(3)}%`, width: `${(width * 100).toFixed(3)}%`, minWidth: '2px' };
}

// How many answers reasoned, of those that show it.
export function reasonedText(t: Sums): string {
  const shown = t.reasoned + t.not_reasoned;
  if (shown > 0) return `${t.reasoned} of ${shown}`;
  return t.model_calls > 0 ? 'not known' : '-';
}

// The time an agent's tools took: the sum over those timed, and how many those are when not all.
export function toolTimeText(t: Sums): string {
  if (t.tool_timed === 0) return t.tool_calls > 0 ? 'not known' : '-';
  const sum = took(t.tool_ms);
  return t.tool_timed < t.tool_calls ? `${sum} (${t.tool_timed} of ${t.tool_calls})` : sum;
}

// The window's title: which turn of how many, when it began and how long it is.
export function windowTitle(w: TimelineWindow): string {
  const head = w.turn === '' ? 'Whole session' : `Turn ${w.index} of ${w.of}`;
  const start = Date.parse(w.start), end = Date.parse(w.end);
  if (!Number.isFinite(start) || !Number.isFinite(end) || w.spans.length === 0) return head;
  return `${head} · ${took(end - start)}`;
}

// The turn to ask for after a step: one back or forward from the window on the screen, clamped. Stepping onto
// the last turn asks for "latest", so the page follows a running session again.
export function stepTurn(page: Pick<TimelinePage, 'turns' | 'window'>, by: number): string {
  const n = page.turns.length;
  if (n === 0) return 'latest';
  const at = page.window.index > 0 ? page.window.index - 1 : n - 1;
  const next = Math.min(Math.max(at + by, 0), n - 1);
  return next === n - 1 ? 'latest' : page.turns[next].turn;
}

// How many agents the table lists: a long session starts dozens of subagents, and the calls should keep the
// screen. All of them when there are at most seven, else six with a line saying how many more.
export function shownAgents(n: number): number {
  return n <= 7 ? n : 6;
}

// unavailableNote says why a row's Timeline cannot be opened, or '' when it can: the words of
// controller.TimelineUnavailable, which the TUI shows.
export function unavailableNote(sessionId: string, sandbox: string): string {
  if (sessionId) return '';
  if (sandbox) return `This session runs in sandbox ${sandbox}, whose model calls do not go through the model proxy yet, so the ledger has no record of it.`;
  return 'This row has no session id yet, so there is nothing to look up in the ledger.';
}

// noRecordNote says why the ledger has no record of a session: the words of controller.TimelineNoRecord.
export function noRecordNote(sandbox: string): string {
  if (sandbox) return `The ledger has no record of this session: it runs in sandbox ${sandbox}, whose model calls do not go through the model proxy yet.`;
  return 'The ledger has no record of this session: its calls did not go through the model proxy.';
}

// turnAt is the index of the trace turn a moment falls in: the last turn that started at or before it, the
// first when it is before them all, -1 with no turns. The rule of controller.TurnAt, which the TUI uses.
export function turnAt(turns: { timestamp: string }[], at: string): number {
  if (turns.length === 0) return -1;
  const moment = Date.parse(at);
  let found = 0;
  turns.forEach((turn, i) => {
    const started = Date.parse(turn.timestamp);
    // Go's zero time (0001-01-01) is how the server sends a turn with no time: untimed, like NaN.
    if (!Number.isNaN(started) && started > 0 && started <= moment) found = i;
  });
  return found;
}
