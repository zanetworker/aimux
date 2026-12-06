import { useEffect, useRef, useState } from 'react';
import { shortTokens } from './system';
import { barStyle, failed, failureText, fewCallsLine, reasonedText, spanDetail, unavailableNote, noRecordNote, shownAgents, spanName, spanTook, stepTurn, toolTimeText, windowTitle } from './timeline';
import type { Span, TimelinePage } from './timeline';

// The Timeline tab: one session's model calls and tool calls on a clock, read from the ledger. It draws what
// GET /api/timeline?by=span answers, the data the TUI's `w` view draws, and follows a running session.

const colors = { model: '#5F87FF', tool: '#5FAF87', fail: '#EF4444', dim: '#666', text: '#cfcfcf', line: '#151515' };
const refreshMs = 2000;
const cell: React.CSSProperties = { padding: '2px 10px 2px 0', whiteSpace: 'nowrap', textAlign: 'right' };

export function TimelineView({ sessionId, sandbox = '', active, onShowInTrace }: { sessionId: string; sandbox?: string; active: boolean; onShowInTrace?: (at: string) => void }) {
  const [page, setPage] = useState<TimelinePage | null>(null);
  const [error, setError] = useState('');
  const [turn, setTurn] = useState('latest'); // 'latest' follows; a turn's name stays on it; 'all' is the session
  const [selected, setSelected] = useState('');
  const asked = useRef(0);

  useEffect(() => {
    if (!active || !sessionId) return;
    let stopped = false;
    const read = async () => {
      const mine = ++asked.current;
      try {
        const res = await fetch(`/api/timeline?session=${encodeURIComponent(sessionId)}&by=span&turn=${encodeURIComponent(turn)}`);
        const body = await res.json();
        if (stopped || mine !== asked.current) return; // an older answer never replaces a newer one
        if (!res.ok) {
          setPage(null);
          setError(res.status === 404
            ? noRecordNote(sandbox)
            : (body.error || 'The ledger could not be read.'));
          return;
        }
        setError('');
        setPage(body as TimelinePage);
      } catch {
        if (!stopped && mine === asked.current) setError('The dashboard server did not answer.');
      }
    };
    read();
    const timer = setInterval(read, refreshMs);
    return () => { stopped = true; clearInterval(timer); };
  }, [sessionId, sandbox, turn, active]);

  const unavailable = unavailableNote(sessionId, sandbox);
  if (unavailable) return <Note text={unavailable} />;
  if (error) return <Note text={error} />;
  if (!page) return <Note text="Reading the ledger..." />;

  const w = page.window;
  const chosen = w.spans.find(s => s.id === selected);
  const button = (label: string, onClick: () => void, on = false, disabled = false) => (
    <button onClick={onClick} disabled={disabled} style={{
      background: on ? '#1a1a1a' : 'transparent', border: '1px solid #222', color: disabled ? '#333' : '#aaa',
      fontSize: 11, padding: '2px 8px', borderRadius: 3, cursor: disabled ? 'default' : 'pointer', whiteSpace: 'nowrap', flexShrink: 0,
    }}>{label}</button>
  );

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: 'auto', padding: '10px 14px', fontSize: 12, color: colors.text, fontFamily: "'SF Mono', 'Fira Code', monospace" }}>
      {/* The table scrolls sideways in a narrow panel; the calls below keep the panel's width. */}
      {(() => {
        const line = fewCallsLine(w.spans, page.agents.reduce((n, a) => n + a.total.model_calls, 0));
        return line ? <div style={{ color: colors.dim, marginBottom: 8 }}>{line}</div> : null;
      })()}
      <div style={{ overflowX: 'auto', marginBottom: 12 }}>
      <table style={{ borderCollapse: 'collapse' }}>
        <thead>
          <tr style={{ color: colors.dim, fontSize: 10, textTransform: 'uppercase' }}>
            <th style={{ ...cell, textAlign: 'left' }}>Agent</th><th style={{ ...cell, textAlign: 'left' }}>Kind</th>
            <th style={cell}>Model calls</th><th style={cell}>Reasoned</th><th style={cell}>In</th><th style={cell}>Out</th>
            <th style={cell}>Tools</th><th style={cell}>Failed</th><th style={cell}>Tool time</th>
          </tr>
        </thead>
        <tbody>
          {page.agents.slice(0, shownAgents(page.agents.length)).map(a => (
            <tr key={a.id}>
              <td style={{ ...cell, textAlign: 'left', paddingLeft: a.depth * 14 }} title={a.id}>
                {a.id.length > 14 ? a.id.slice(0, 13) + '…' : a.id}{a.parent_assumed ? ' *' : ''}
              </td>
              <td style={{ ...cell, textAlign: 'left', color: colors.dim }}>{a.type || '-'}</td>
              <td style={cell}>{a.total.model_calls}</td>
              <td style={cell}>{reasonedText(a.total)}</td>
              <td style={cell}>{shortTokens(a.total.input_tokens + a.total.cached_input_tokens)}</td>
              <td style={cell}>{shortTokens(a.total.output_tokens)}</td>
              <td style={cell}>{a.total.tool_calls}</td>
              <td style={{ ...cell, color: a.total.tool_failed > 0 ? colors.fail : undefined }}>{a.total.tool_failed}</td>
              <td style={cell}>{toolTimeText(a.total)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {page.agents.length > shownAgents(page.agents.length) && (
        <div style={{ color: colors.dim, marginTop: 2 }}>... and {page.agents.length - shownAgents(page.agents.length)} more agents</div>
      )}
      </div>

      <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 6, marginBottom: 6 }}>
        {button('‹ turn', () => setTurn(stepTurn(page, -1)), false, page.turns.length < 2)}
        {button('turn ›', () => setTurn(stepTurn(page, 1)), false, page.turns.length < 2 || (w.latest && turn !== 'all'))}
        {button('whole session', () => setTurn(turn === 'all' ? 'latest' : 'all'), turn === 'all')}
        <span style={{ marginLeft: 8, whiteSpace: 'nowrap' }}>{windowTitle(w)}{turn === 'latest' ? ' · following' : ''}</span>
      </div>

      {w.spans.length === 0 && <div style={{ color: colors.dim }}>No calls in this turn.</div>}
      {w.spans.map(s => <Row key={s.id + s.start} span={s} selected={s.id === selected} onSelect={() => setSelected(s.id === selected ? '' : s.id)} />)}

      {chosen && (
        <div style={{ marginTop: 8, color: colors.dim }}>
          {chosen.id}{chosen.asked_by ? ` · asked by ${chosen.asked_by}` : ''}
          {chosen.kind === 'model_call' && !chosen.usage_unknown
            ? ` · ${shortTokens(chosen.input_tokens ?? 0)} in, ${shortTokens(chosen.cached_input_tokens ?? 0)} cached, ${shortTokens(chosen.output_tokens ?? 0)} out` : ''}
          {spanDetail(chosen).map(part => ` · ${part}`).join('')}
          {!chosen.reason && chosen.error_type ? ` · ${chosen.error_type}` : ''}{chosen.learned ? ` · ${chosen.learned}` : ''}
          {onShowInTrace && (
            <>
              {' · '}
              <button onClick={() => onShowInTrace(chosen.start)} style={{ background: 'none', border: 'none', padding: 0, color: colors.text, textDecoration: 'underline', cursor: 'pointer', font: 'inherit' }}>
                Show in Trace
              </button>
            </>
          )}
        </div>
      )}
      {page.not_returned.length > 0 && (
        <div style={{ marginTop: 8, color: colors.dim }}>
          {page.not_returned.length} tool call{page.not_returned.length === 1 ? '' : 's'} a model asked for never came back
        </div>
      )}
      {page.not_seen.length > 0 && (
        <div style={{ marginTop: 8, color: colors.dim }}>The model proxy has no record of this session's {page.not_seen.join(' or ')}.</div>
      )}
      {page.incomplete && <div style={{ marginTop: 8, color: colors.dim }}>The ledger has lines that could not be read, so this may be short.</div>}
    </div>
  );
}

function Row({ span, selected, onSelect }: { span: Span; selected: boolean; onSelect: () => void }) {
  const bad = failed(span);
  const color = bad ? colors.fail : span.kind === 'tool_call' ? colors.tool : colors.model;
  const bar = barStyle(span);
  return (
    <div onClick={onSelect} role="button" tabIndex={0} aria-pressed={selected}
      onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onSelect(); } }}
      title={`${spanName(span)} · ${spanTook(span)}`} style={{
      display: 'flex', alignItems: 'center', height: 20, cursor: 'pointer', borderBottom: `1px solid ${colors.line}`,
      background: selected ? '#101826' : 'transparent',
    }}>
      <div style={{ width: 64, flexShrink: 0, color: colors.dim, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{span.agent}</div>
      <div style={{ width: '34%', minWidth: 120, flexShrink: 0, paddingLeft: Math.min(span.depth, 4) * 12, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', color: bad ? colors.fail : undefined }}>
        {spanName(span)}{bad ? `  ${failureText(span)}` : ''}
      </div>
      <div style={{ width: 62, flexShrink: 0, textAlign: 'right', paddingRight: 10, color: colors.dim }}>{spanTook(span)}</div>
      <div style={{ flex: 1, position: 'relative', height: 10, background: '#0a0a0a' }}>
        <div style={{
          position: 'absolute', top: 0, bottom: 0, left: bar.left, width: bar.width, minWidth: bar.minWidth,
          background: color, borderRadius: span.timed ? 2 : 4, opacity: span.timed ? 1 : 0.7,
        }} />
      </div>
    </div>
  );
}

function Note({ text }: { text: string }) {
  return <div style={{ padding: 16, fontSize: 12, color: colors.dim }}>{text}</div>;
}
