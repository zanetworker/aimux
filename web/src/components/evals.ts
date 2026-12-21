import { ago } from './system.ts';

// The Evals tab's data and wording, the same as the TUI's Evals view (controller.WeekStrip, FixLine, SaidText).

export interface PatternFix { at?: string; where?: string; since: number; }
export interface Pattern {
  id: string; label: string; all: number; new: number; weeks: number[]; newest: string; fixes: PatternFix[] | null;
}
export interface PatternReport { patterns: Pattern[]; total: number; new: number; unreadable: number; }
export interface EvalsCorrection {
  case_key: string; session_id: string; project?: string; captured_at: string; kind: string; failure_type?: string | null;
  request?: string; wrong_response?: { excerpt?: string }; correction: { text?: string };
}
export interface ReviewDoc { verdict: string; }
export interface PatternCorrections { items: EvalsCorrection[]; unreadable: number; reviews: Record<string, ReviewDoc>; }

const bars = '▁▂▃▄▅▆▇█';

// weekStrip draws counts as bars scaled to the busiest week; an empty week is a space.
export function weekStrip(weeks: number[]): string {
  const top = Math.max(0, ...weeks);
  return weeks.map(n => {
    if (n === 0) return ' ';
    const idx = top > 1 ? Math.floor(((n - 1) * (bars.length - 1)) / (top - 1)) : bars.length - 1;
    return bars[idx];
  }).join('');
}

// fixLine is the FIX column: "-" for the rows that are not a failure type, "none" without an applied fix, else the
// latest fix and how many corrections came after it (recurrence, not proof).
export function fixLine(p: { id: string; fixes: { since: number; settled?: boolean; age?: string }[] | null }): string {
  if (p.id === 'preferences' || p.id === 'untyped') return '-';
  if (!p.fixes || p.fixes.length === 0) return 'none';
  const f = p.fixes[0];
  // A fix younger than a week with nothing since has not yet shown it holds: it says how long it has had.
  if (f.since === 0 && f.settled === false) return `applied · 0 since · ${f.age ?? ''}`;
  return `applied · ${f.since} since`;
}

// ProposalDoc is an open fix as /api/evals/fixes serves it.
export interface ProposalDoc {
  fix_id: string;
  status: string;
  target: { type: string; path: string };
  text: string;
  hook?: { trigger: string; condition: string; false_positives: string } | null;
  changes?: { target: { type: string; path: string }; text: string }[] | null;
  why?: string;
}

// proposalLines is everything approving a fix covers, one entry per part, its text as written (the page keeps line
// breaks): status and id, target, text, the hook's spec, every further change, and why.
export function proposalLines(f: ProposalDoc | null | undefined): string[] {
  if (!f) return [];
  const out = [`${f.status} · ${f.fix_id}`, `${f.target.type} · ${f.target.path}`, f.text];
  if (f.hook) out.push(`trigger: ${f.hook.trigger}`, `checks: ${f.hook.condition}`, `false positives: ${f.hook.false_positives}`);
  for (const c of f.changes ?? []) out.push(`also: ${c.target.type} · ${c.target.path}`, c.text);
  if (f.why) out.push(`why: ${f.why}`);
  return out;
}

// saidText is the owner's words as a list shows them: a paste wrapper becomes "[pasted]" before its text.
export function saidText(s: string | undefined): string {
  return (s ?? '')
    .replace(/<pasted_content id="[^"]*">([\s\S]*?)<\/pasted_content(?: id="[^"]*")?>/g, ' [pasted] $1 ')
    .replace(/<pasted_content id="[^"]*">/g, ' [pasted] ')
    .split(/\s+/).filter(Boolean).join(' ');
}

// statusOf is a row's state from the standing review: new, kept or dropped.
export function statusOf(key: string, reviews: Record<string, ReviewDoc> | null | undefined): string {
  switch (reviews?.[key]?.verdict) {
    case 'keep': return 'kept';
    case 'drop': return 'dropped';
    default: return 'new';
  }
}

// lastSeen is how long ago a pattern's newest correction was; "-" for the zero time Go sends when the window holds
// none (the row is listed for its week strip).
export function lastSeen(iso: string | undefined, at: number): string {
  const t = iso ? Date.parse(iso) : NaN;
  if (!Number.isFinite(t) || new Date(t).getUTCFullYear() < 2) return '-';
  return ago(iso, at);
}

// FixPageDoc is a failure type's fix page as /api/evals/fixes serves it.
export interface FixPageDoc {
  type: string;
  kept: number;
  unreviewed: number;
  projects: number;
  past: { at: string; target_type: string; path: string; since: number }[] | null;
  notes: { note_id: string; text: string; at: string }[] | null;
  uncarried: { note_id: string }[] | null;
  open?: ProposalDoc | null;
  unreadable?: number;
}
