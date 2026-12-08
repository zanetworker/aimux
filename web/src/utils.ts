import type { Agent } from './types';

/**
 * Normalize an agent's location to one of 'local' | 'remote' | 'k8s'.
 * Treats missing/empty Location as 'local', and detects k8s either from
 * the Location field or a 'k8s://' working-directory prefix.
 */
export function normalizeLocation(agent: Agent): string {
  if (agent.Location === 'remote') return 'remote';
  if (agent.Location === 'k8s' || agent.WorkingDir?.startsWith('k8s://')) return 'k8s';
  return 'local';
}

/**
 * Format a date string into a human-readable age with enough precision
 * to locate a session after a restart.
 */
export function formatAge(dateStr: string): string {
  if (!dateStr) return '?';
  const date = new Date(dateStr);
  // Go's zero time (0001-01-01) is an unset time, not an age.
  if (Number.isNaN(date.getTime()) || date.getUTCFullYear() < 1970) return '?';
  const d = Date.now() - date.getTime();
  if (d < 60_000) return 'now';
  if (d < 3_600_000) return `${Math.floor(d / 60_000)}m ago`;
  if (d < 86_400_000) return `${Math.floor(d / 3_600_000)}h ago`;
  const time = date.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false });
  if (d < 7 * 86_400_000) {
    const day = date.toLocaleDateString(undefined, { weekday: 'short' });
    return `${day} ${time}`;
  }
  if (d < 365 * 86_400_000) {
    const md = date.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
    return `${md} ${time}`;
  }
  return date.toLocaleDateString(undefined, { month: 'short', day: '2-digit', year: 'numeric' });
}

/** A set time as a Date, or null for an empty, invalid or unset one (Go's zero time). */
function setTime(s?: string): Date | null {
  if (!s) return null;
  const d = new Date(s);
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() < 1970 ? null : d;
}

/** A card's age: its last activity, else when it started (a discovered sandbox has only its creation time). */
export function agentAge(a: { LastActivity?: string; StartTime?: string }): string {
  const t = setTime(a.LastActivity) || setTime(a.StartTime);
  return t ? formatAge(t.toISOString()) : '?';
}

/** The card's short age (30s ago, 4h ago, 3d ago) from the same times; '' when neither is set. */
export function cardAge(a: { LastActivity?: string; StartTime?: string }, now = Date.now()): string {
  const t = setTime(a.LastActivity) || setTime(a.StartTime);
  if (!t) return '';
  const diff = Math.floor((now - t.getTime()) / 1000);
  if (diff < 60) return `${diff}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  return `${Math.floor(diff / 86400)}d ago`;
}
