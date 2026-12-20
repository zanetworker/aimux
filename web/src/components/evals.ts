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
export function fixLine(p: { id: string; fixes: { since: number }[] | null }): string {
  if (p.id === 'preferences' || p.id === 'untyped') return '-';
  if (!p.fixes || p.fixes.length === 0) return 'none';
  return `applied · ${p.fixes[0].since} since`;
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
