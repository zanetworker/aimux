import { useState, type CSSProperties } from 'react';
import { Note, Section, Table } from './SystemView';
import { cell, mono, row, useJSON } from './machine';
import { ago } from './system';
import { fixLine, lastSeen, proposalLines, saidText, statusOf, weekStrip, type FixPageDoc, type PatternCorrections, type PatternReport } from './evals';

const windows = ['7d', '30d', '90d', 'all'];

// EvalsView is the Evals tab: patterns first, one pattern's corrections with the selected one whole below. Read
// only: decisions are made in the TUI or with aimux evals review, until the dashboard has owner-only access.
export function EvalsView() {
  const [since, setSince] = useState('30d');
  const [pattern, setPattern] = useState<string | null>(null);
  const report = useJSON<PatternReport>(`/api/evals/patterns?since=${since}`, 60_000);
  return (
    <div style={{ flex: 1, overflowY: 'auto', padding: '20px 24px 40px' }}>
      <div style={{ maxWidth: 1080, display: 'flex', flexDirection: 'column', gap: 20 }}>
        <div style={{ display: 'flex', alignItems: 'baseline', gap: 16 }}>
          <span style={{ fontSize: 16, fontWeight: 600 }}>Evals</span>
          {report.data && <span style={{ color: 'var(--fg-2)' }}>{report.data.total} corrections · {report.data.new} to review</span>}
          <span style={{ marginLeft: 'auto', display: 'flex', gap: 4 }} role="group" aria-label="Window">
            {windows.map(w => (
              <button key={w} type="button" aria-pressed={since === w} onClick={() => setSince(w)} style={chip(since === w)}>{w}</button>
            ))}
          </span>
        </div>
        {pattern
          ? <OnePattern id={pattern} since={since} back={() => setPattern(null)} />
          : <Patterns report={report.data} error={report.error} at={report.at} open={setPattern} />}
        <Note>Read only here: keep, drop and retype in the TUI's Evals view (E) or with <code>aimux evals review</code>.</Note>
      </div>
    </div>
  );
}

function Patterns({ report, error, at, open }: { report: PatternReport | null; error: string | null; at: number; open: (id: string) => void }) {
  return (
    <Section title="Patterns" command="aimux evals patterns" error={error}>
      {report && report.patterns.length === 0 && (
        <Note>No corrections in this window. <code>aimux evals detect</code> reads your finished sessions and records where you corrected the agent.</Note>
      )}
      {report && report.patterns.length > 0 && (
        <Table head={['Pattern', 'Corrections', 'Reviewed', '13 weeks', 'Last', 'Fix']} right={[1, 2]}>
          {report.patterns.map(p => (
            <tr key={p.id} style={{ ...row, cursor: 'pointer' }} onClick={() => open(p.id)}>
              <td style={cell}><button type="button" style={rowButton} onClick={e => { e.stopPropagation(); open(p.id); }}>{p.label}</button></td>
              <td style={{ ...cell, textAlign: 'right' }}>{p.all}</td>
              <td style={{ ...cell, textAlign: 'right', color: p.new > 0 ? 'var(--orange)' : 'var(--green)' }}>{p.all - p.new}/{p.all}</td>
              <td style={{ ...cell, ...mono, whiteSpace: 'pre' }}>{weekStrip(p.weeks)}</td>
              <td style={{ ...cell, ...mono, whiteSpace: 'nowrap' }}>{lastSeen(p.newest, at)}</td>
              <td style={{ ...cell, color: p.fixes && p.fixes.length > 0 ? (p.fixes[0].since > 0 ? 'var(--accent)' : 'var(--green)') : 'var(--fg-3)' }}>{fixLine(p)}</td>
            </tr>
          ))}
        </Table>
      )}
      {(report?.unreadable ?? 0) > 0 && <Note>{report?.unreadable} lines could not be read and are not counted.</Note>}
    </Section>
  );
}

function OnePattern({ id, since, back }: { id: string; since: string; back: () => void }) {
  const list = useJSON<PatternCorrections>(`/api/evals/corrections?type=${encodeURIComponent(id)}&since=${since}`, 60_000);
  const [selected, setSelected] = useState<string | null>(null);
  const items = list.data?.items ?? [];
  const chosen = items.find(c => c.case_key === selected) ?? items[0];
  return (
    <Section title={id === 'untyped' ? '(no type yet)' : id === 'preferences' ? '(preferences)' : id} command="aimux evals patterns" error={list.error}>
      <button type="button" onClick={back} style={chip(false)}>← Patterns</button>
      {(list.data?.unreadable ?? 0) > 0 && <Note>{list.data?.unreadable} lines could not be read and are not shown.</Note>}
      {list.data && items.length === 0 && <Note>Nothing in this window.</Note>}
      {items.length > 0 && (
        <Table head={['When', 'Project', 'What you said', '']}>
          {items.map(c => (
            <tr key={c.case_key} style={{ ...row, cursor: 'pointer', background: c === chosen ? 'var(--bg-2)' : undefined }} onClick={() => setSelected(c.case_key)}>
              <td style={{ ...cell, ...mono, whiteSpace: 'nowrap' }}>
                <button type="button" aria-pressed={c === chosen} style={rowButton} onClick={e => { e.stopPropagation(); setSelected(c.case_key); }}>{ago(c.captured_at, list.at)}</button>
              </td>
              <td style={cell}>{c.project || '-'}</td>
              <td style={{ ...cell, maxWidth: 560, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{saidText(c.correction.text)}</td>
              <td style={{ ...cell, color: 'var(--fg-3)' }}>{statusOf(c.case_key, list.data?.reviews)}</td>
            </tr>
          ))}
        </Table>
      )}
      {chosen && (
        <dl style={{ display: 'grid', gridTemplateColumns: '110px 1fr', gap: '6px 12px', fontSize: 12.5, margin: 0 }}>
          <dt style={label}>When</dt><dd style={value}>{new Date(chosen.captured_at).toLocaleString()} · session <code>{chosen.session_id}</code></dd>
          <dt style={label}>You asked</dt><dd style={value}>{saidText(chosen.request)}</dd>
          <dt style={label}>Agent said</dt><dd style={value}>{chosen.wrong_response?.excerpt || '-'}</dd>
          <dt style={label}>You said</dt><dd style={value}>{saidText(chosen.correction.text)}</dd>
        </dl>
      )}
      {id !== 'untyped' && id !== 'preferences' && <FixPanel id={id} />}
    </Section>
  );
}

// FixPanel is the failure type's fixes, read only: the counts, the latest applied fix, the notes (those no draft has
// seen marked new) and the open proposal with everything approving it covers. Proposing, notes and approval are in
// the TUI (f) and the CLI (aimux evals propose, note, fix).
function FixPanel({ id }: { id: string }) {
  const page = useJSON<FixPageDoc>(`/api/evals/fixes?type=${encodeURIComponent(id)}`, 60_000);
  const p = page.data;
  if (page.error) return <Note>Could not read the fixes: {page.error}</Note>;
  if (!p) return null;
  const fresh = new Set((p.uncarried ?? []).map(n => n.note_id));
  const last = p.past?.[0];
  return (
    <div style={{ marginTop: 16 }}>
      {(p.unreadable ?? 0) > 0 && <Note>{p.unreadable} lines could not be read and are not counted.</Note>}
      <h4 style={{ margin: '0 0 6px', fontSize: 13 }}>Fixes · {p.kept} kept · {p.unreviewed} not reviewed · {p.projects} {p.projects === 1 ? 'project' : 'projects'}</h4>
      <dl style={{ display: 'grid', gridTemplateColumns: '110px 1fr', gap: '6px 12px', fontSize: 12.5, margin: 0 }}>
        <dt style={label}>Latest fix</dt>
        <dd style={value}>{last ? `${new Date(last.at).toLocaleDateString()} · ${last.target_type} · ${last.path} · ${last.since} since` : 'none applied'}
          {(p.past?.length ?? 0) > 1 && ` (and ${(p.past?.length ?? 0) - 1} more)`}</dd>
        <dt style={label}>Notes</dt>
        <dd style={value}>{(p.notes ?? []).length === 0 ? 'none yet' : (p.notes ?? []).map(n => `${fresh.has(n.note_id) ? '(new) ' : ''}${n.text}`).join('\n')}</dd>
        <dt style={label}>Proposal</dt>
        <dd style={{ ...value, ...mono }}>{p.open ? proposalLines(p.open).join('\n') : 'No open proposal. Press f on this type in the TUI, or run aimux evals propose.'}</dd>
      </dl>
    </div>
  );
}

const label: CSSProperties = { color: 'var(--fg-3)', margin: 0 };
const value: CSSProperties = { margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-word' };
const chip = (on: boolean): CSSProperties => ({
  background: on ? 'var(--bg-2)' : 'transparent', border: '1px solid var(--border)', borderRadius: 4, padding: '3px 10px',
  color: 'var(--fg)', fontSize: 12, cursor: 'pointer',
});
// rowButton makes a row's first cell reachable with the keyboard (Tab, Enter) while looking like the cell's text;
// the browser's focus ring shows which row has focus.
const rowButton: CSSProperties = { background: 'none', border: 0, padding: 0, color: 'inherit', font: 'inherit', cursor: 'pointer', textAlign: 'left' };
