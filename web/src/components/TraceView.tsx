import { useState, useEffect } from 'react';
import type { Turn, ToolSpan, Annotation } from '../types';
import { turnAt } from './timeline';
import { Markdown } from './Markdown';

interface TraceViewProps {
  turns: Turn[];
  // focusAt, when set, opens the turn that moment falls in (a call chosen on the Timeline); n changes on each ask.
  focusAt?: { at: string; n: number };
  sessionId: string;
  sessionFile?: string;
  provider?: string;
}

const labels = [
  { key: 'good', text: 'Good', color: 'var(--green)', dim: 'var(--green-dim)' },
  { key: 'bad', text: 'Bad', color: 'var(--accent)', dim: 'var(--accent-dim)' },
  { key: 'waste', text: 'Waste', color: 'var(--orange)', dim: 'var(--orange-dim)' },
  { key: 'error', text: 'Error', color: 'var(--purple)', dim: 'var(--purple-dim)' },
];

export function TraceView({ turns, sessionId, sessionFile, provider, focusAt }: TraceViewProps) {
  const [expandedTurns, setExpandedTurns] = useState<Set<number>>(new Set());
  // A new ask to show a moment opens its turn: state adjusted while rendering, as React does for a changed prop.
  const [seenFocus, setSeenFocus] = useState(0);
  // It waits for the trace to arrive, so a jump made while it loads is not lost.
  if (focusAt && focusAt.n !== seenFocus && turns.length > 0) {
    setSeenFocus(focusAt.n);
    const i = turnAt(turns, focusAt.at);
    if (i >= 0) setExpandedTurns(prev => new Set(prev).add(turns[i].number));
  }
  // Then the view moves to it, once the tab is shown and the turn is open.
  useEffect(() => {
    if (!focusAt || seenFocus === 0) return;
    const i = turnAt(turns, focusAt.at);
    if (i < 0) return;
    const number = turns[i].number;
    requestAnimationFrame(() => document.getElementById(`trace-turn-${number}`)?.scrollIntoView({ block: 'start', behavior: 'smooth' }));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only a handled ask moves the view, not new turns arriving
  }, [seenFocus]);
  const [annotations, setAnnotations] = useState<Map<number, Annotation>>(new Map());
  const [notePopover, setNotePopover] = useState<{ turn: number; text: string } | null>(null);
  const [exportStatus, setExportStatus] = useState<string | null>(null);

  useEffect(() => {
    if (!sessionId) return;
    fetch(`/api/sessions/${sessionId}/annotations`)
      .then(r => r.ok ? r.json() : null)
      .then(d => {
        if (!d?.annotations) return;
        const m = new Map<number, Annotation>();
        for (const a of d.annotations) m.set(a.turn, a);
        setAnnotations(m);
      })
      .catch(() => {});
  }, [sessionId, turns.length]);

  const toggleTurn = (turnNumber: number) => {
    setExpandedTurns(prev => {
      const next = new Set(prev);
      if (next.has(turnNumber)) next.delete(turnNumber); else next.add(turnNumber);
      return next;
    });
  };

  const expandAll = () => setExpandedTurns(new Set(turns.map(t => t.number)));
  const collapseAll = () => setExpandedTurns(new Set());

  const handleAnnotate = async (turnNumber: number, label: string) => {
    const current = annotations.get(turnNumber);
    const newLabel = current?.label === label ? '' : label;
    const note = current?.note || '';
    await fetch(`/api/sessions/${sessionId}/annotate`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ turn: turnNumber, label: newLabel, note }),
    });
    setAnnotations(prev => {
      const next = new Map(prev);
      if (newLabel) {
        next.set(turnNumber, { turn: turnNumber, label: newLabel, note, timestamp: new Date().toISOString() });
      } else {
        next.delete(turnNumber);
      }
      return next;
    });
  };

  const handleSaveNote = async (turnNumber: number, note: string) => {
    const current = annotations.get(turnNumber);
    const label = current?.label || 'good';
    await fetch(`/api/sessions/${sessionId}/annotate`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ turn: turnNumber, label, note }),
    });
    setAnnotations(prev => {
      const next = new Map(prev);
      next.set(turnNumber, { turn: turnNumber, label, note, timestamp: new Date().toISOString() });
      return next;
    });
    setNotePopover(null);
  };

  const handleExport = async (format: 'jsonl' | 'otel') => {
    if (!sessionId || !sessionFile) return;
    setExportStatus('Exporting...');
    try {
      const params = new URLSearchParams();
      params.set('file', sessionFile);
      if (provider) params.set('provider', provider);
      const resp = await fetch(`/api/sessions/${sessionId}/export/${format}?${params}`, { method: 'POST' });
      if (!resp.ok) {
        const text = await resp.text();
        setExportStatus(`Failed: ${text}`);
      } else {
        const data = await resp.json();
        setExportStatus(format === 'jsonl'
          ? `Exported ${data.count} turns to ${data.path}`
          : `Exported ${data.count} turns to ${data.endpoint}`
        );
      }
    } catch (e: any) {
      setExportStatus(`Error: ${e.message}`);
    }
    setTimeout(() => setExportStatus(null), 5000);
  };

  const labelColor = (label: string): string => {
    switch (label) {
      case 'good': return 'var(--green)';
      case 'bad': return 'var(--accent)';
      case 'waste': return 'var(--orange)';
      case 'error': return 'var(--purple)';
      default: return 'var(--fg-3)';
    }
  };

  const formatTokens = (tokensIn: number, tokensOut: number): string => {
    const fk = (n: number) => n < 1000 ? String(n) : (n / 1000).toFixed(1) + 'k';
    return `${fk(tokensIn)}/${fk(tokensOut)}`;
  };

  const formatCost = (cost: number): string => {
    if (cost < 0.01) return '<$0.01';
    return `$${cost.toFixed(2)}`;
  };

  const shorten = (s: string): string => {
    return s
      .replace(/\/Users\/[^/]+\/go\/src\/github\.com\/[^/]+\/[^/]+\//g, '')
      .replace(/\/Users\/[^/]+\//g, '~/');
  };

  const renderToolPill = (tool: ToolSpan, idx: number) => {
    const icon = tool.success ? '✓' : '✗';
    const raw = tool.filePath || tool.snippet || '';
    let label = tool.name;
    if (raw) {
      const s = shorten(raw);
      label = `${tool.name} ${s.length > 35 ? s.substring(0, 32) + '...' : s}`;
    }

    return (
      <span key={idx} style={{
        fontSize: 9, fontFamily: 'var(--mono)', background: 'var(--bg-1)',
        border: '1px solid var(--border)', padding: '2px 6px', borderRadius: 3,
        marginRight: 3, marginBottom: 3, display: 'inline-block',
      }} title={tool.errorMsg || tool.snippet}>
        <span style={{ color: tool.success ? 'var(--green)' : 'var(--accent)', fontWeight: 700 }}>{icon}</span>{' '}
        <span style={{ color: 'var(--fg-2)' }}>{label}</span>
      </span>
    );
  };

  const renderToolDetail = (tool: ToolSpan, idx: number) => {
    const hasBody = tool.oldString || tool.newString || tool.command || tool.content || tool.pattern || tool.prompt;
    const fp = tool.filePath ? shorten(tool.filePath) : '';

    return (
      <div key={idx} style={{
        padding: '8px 10px', background: 'var(--bg-0)',
        border: `1px solid ${tool.success ? 'var(--green-dim)' : 'var(--accent-dim)'}`,
        borderRadius: 4, marginBottom: 4,
      }}>
        {/* Tool header */}
        <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginBottom: hasBody || tool.errorMsg ? 6 : 0 }}>
          <span style={{ color: tool.success ? 'var(--green)' : 'var(--accent)', fontSize: 10, fontWeight: 700 }}>
            {tool.success ? '✓' : '✗'}
          </span>
          <span style={{ fontFamily: 'var(--mono)', fontSize: 11, color: 'var(--fg)', fontWeight: 600 }}>
            {tool.name}
          </span>
          {fp && <span style={{ fontFamily: 'var(--mono)', fontSize: 10, color: 'var(--fg-3)' }}>{fp}</span>}
          {tool.description && <span style={{ fontSize: 10, color: 'var(--fg-3)', fontStyle: 'italic' }}>{tool.description}</span>}
        </div>

        {/* Edit diff */}
        {tool.name === 'Edit' && (tool.oldString || tool.newString) && (
          <div style={{
            fontFamily: 'var(--mono)', fontSize: 10, lineHeight: '1.5',
            borderRadius: 4, background: 'var(--bg-0)', border: '1px solid var(--border)',
            overflow: 'auto', maxHeight: 300, marginBottom: 4,
          }}>
            {renderUnifiedDiff(tool.oldString || '', tool.newString || '')}
          </div>
        )}

        {/* Bash */}
        {tool.name === 'Bash' && tool.command && (
          <pre style={{ ...codeBlock, marginBottom: 4, color: 'var(--teal)' }}><span style={{ color: 'var(--fg-4)' }}>$ </span>{tool.command}</pre>
        )}

        {/* Write (new file) */}
        {tool.name === 'Write' && tool.content && (
          <div style={{
            fontFamily: 'var(--mono)', fontSize: 10, lineHeight: '1.5',
            borderRadius: 4, background: 'var(--bg-0)', border: '1px solid var(--border)',
            overflow: 'auto', maxHeight: 300, marginBottom: 4,
          }}>
            <div style={{ padding: '2px 8px', borderBottom: '1px solid var(--border)', color: 'var(--green)', fontSize: 9, fontWeight: 600 }}>
              new file
            </div>
            {tool.content.split('\n').map((line, i) => (
              <div key={i} style={{
                padding: '0 8px', background: 'rgba(105,223,115,0.08)',
                whiteSpace: 'pre-wrap', wordBreak: 'break-all', minHeight: '1.5em',
              }}>
                <span style={{ color: 'var(--fg-4)', display: 'inline-block', width: 14, userSelect: 'none' }}>+</span>
                <span style={{ color: 'var(--green)' }}>{line}</span>
              </div>
            ))}
          </div>
        )}

        {/* Grep/Glob */}
        {(tool.name === 'Grep' || tool.name === 'Glob') && tool.pattern && (
          <div style={{ fontFamily: 'var(--mono)', fontSize: 10, color: 'var(--teal)', paddingLeft: 16, marginBottom: 4 }}>
            /{tool.pattern}/
            {tool.searchPath && <span style={{ color: 'var(--fg-4)' }}> in {shorten(tool.searchPath)}</span>}
          </div>
        )}

        {/* Agent */}
        {tool.name === 'Agent' && tool.prompt && (
          <pre style={{ ...codeBlock, marginBottom: 4 }}>{tool.prompt}</pre>
        )}

        {/* Error */}
        {tool.errorMsg && (
          <div style={{ fontFamily: 'var(--mono)', fontSize: 10, color: 'var(--accent)', paddingLeft: 16, lineHeight: '1.4' }}>
            {tool.errorMsg}
          </div>
        )}
      </div>
    );
  };

  if (turns.length === 0) {
    return (
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'center',
        height: '100%', color: 'var(--fg-3)', fontSize: 13,
        background: 'var(--bg-0)', fontFamily: 'var(--font)',
      }}>
        No conversation history.
      </div>
    );
  }

  return (
    <div style={{
      height: '100%', overflowY: 'auto', background: 'var(--bg-0)',
      display: 'flex', flexDirection: 'column', flex: 1, fontFamily: 'var(--font)',
    }}>
      {/* Toolbar */}
      <div style={{
        padding: '6px 12px', borderBottom: '1px solid var(--border)',
        display: 'flex', justifyContent: 'space-between', alignItems: 'center',
        background: 'var(--bg-0)', flexShrink: 0,
      }}>
        <span style={{ fontSize: 10, color: 'var(--fg-3)', fontWeight: 600, textTransform: 'uppercase', letterSpacing: '0.06em' }}>
          {turns.length} turn{turns.length !== 1 ? 's' : ''}
        </span>
        <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
          {exportStatus && (
            <span style={{ fontSize: 9, color: exportStatus.startsWith('Failed') || exportStatus.startsWith('Error') ? 'var(--accent)' : 'var(--green)', fontFamily: 'var(--mono)' }}>
              {exportStatus}
            </span>
          )}
          {sessionFile && (
            <>
              <button onClick={() => handleExport('jsonl')} title="Export annotated trace as JSONL to ~/.aimux/exports/" style={{
                background: 'transparent', border: '1px solid var(--teal)', color: 'var(--teal)',
                fontSize: 9, fontWeight: 600, padding: '2px 8px', borderRadius: 3,
                cursor: 'pointer',
              }}>
                Export JSONL
              </button>
              <button onClick={() => handleExport('otel')} title="Export trace as OTEL spans to configured MLflow endpoint" style={{
                background: 'transparent', border: '1px solid var(--purple)', color: 'var(--purple)',
                fontSize: 9, fontWeight: 600, padding: '2px 8px', borderRadius: 3,
                cursor: 'pointer',
              }}>
                Export OTEL
              </button>
            </>
          )}
          <div style={{ width: 1, height: 14, background: 'var(--border)' }} />
          {[{ label: 'Expand all', fn: expandAll }, { label: 'Collapse all', fn: collapseAll }].map(btn => (
            <button key={btn.label} onClick={btn.fn} style={{
              background: 'transparent', border: '1px solid var(--border)', color: 'var(--fg-3)',
              fontSize: 9, fontWeight: 600, padding: '2px 8px', borderRadius: 3,
              cursor: 'pointer', textTransform: 'uppercase', letterSpacing: '0.04em',
            }}>
              {btn.label}
            </button>
          ))}
        </div>
      </div>

      {/* Turns */}
      <div style={{ padding: '6px 8px', display: 'flex', flexDirection: 'column', gap: 1 }}>
        {turns.map((turn) => {
          const isExpanded = expandedTurns.has(turn.number);
          const hasContent = (turn.outputText || '').trim().length > 0 || turn.actions.length > 0;
          const errorCount = turn.actions.filter(a => !a.success).length;

          const ann = annotations.get(turn.number);

          return (
            <div key={turn.number} id={`trace-turn-${turn.number}`} className="trace-turn" style={{ position: 'relative' }}>
              {/* Summary row */}
              <div
                onClick={() => toggleTurn(turn.number)}
                className="trace-row"
                style={{
                  display: 'flex', alignItems: 'center', gap: 8,
                  padding: '7px 8px',
                  background: isExpanded ? 'var(--bg-1)' : 'var(--bg-0)',
                  borderRadius: isExpanded ? '6px 6px 0 0' : 6,
                  cursor: 'pointer',
                  borderLeft: `2px solid ${errorCount > 0 ? 'var(--accent)' : 'var(--border)'}`,
                }}
              >
                <span style={{
                  fontSize: 8, color: isExpanded ? 'var(--fg-3)' : 'var(--fg-4)',
                  width: 10, textAlign: 'center',
                  transition: 'transform 0.15s',
                  transform: isExpanded ? 'rotate(90deg)' : 'rotate(0deg)',
                  display: 'inline-block',
                }}>▶</span>

                <span style={{ fontSize: 10, fontFamily: 'var(--mono)', color: 'var(--fg-4)', fontWeight: 700, minWidth: 20 }}>
                  {turn.number}
                </span>

                {/* Active annotation badge (always visible) */}
                {ann && (
                  <span
                    onClick={(e) => { e.stopPropagation(); setNotePopover(notePopover?.turn === turn.number ? null : { turn: turn.number, text: ann.note || '' }); }}
                    title={ann.note ? `${ann.label}: "${ann.note}" (click to edit)` : `${ann.label} (click to add note)`}
                    style={{
                      fontSize: 8, fontWeight: 700, padding: '1px 5px', borderRadius: 2,
                      background: ann.label === 'good' ? 'var(--green-dim)' : ann.label === 'bad' ? 'var(--accent-dim)' : ann.label === 'waste' ? 'var(--orange-dim)' : 'var(--purple-dim)',
                      color: labelColor(ann.label),
                      textTransform: 'uppercase', cursor: 'pointer',
                    }}
                  >
                    {ann.label}{ann.note ? ' *' : ''}
                  </span>
                )}

                <span style={{
                  fontSize: 12, color: 'var(--fg)', flex: 1,
                  overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', fontWeight: 500,
                }}>
                  {turn.userText ? (turn.userText.length > 80 ? turn.userText.substring(0, 77) + '...' : turn.userText) : '(system)'}
                </span>

                {turn.actions.length > 0 && (
                  <span style={{
                    fontSize: 9, fontFamily: 'var(--mono)',
                    background: errorCount > 0 ? 'var(--accent-dim)' : 'var(--bg-2)',
                    color: errorCount > 0 ? 'var(--accent)' : 'var(--fg-3)',
                    padding: '1px 5px', borderRadius: 3, fontWeight: 600,
                  }}>
                    {turn.actions.length} tool{turn.actions.length !== 1 ? 's' : ''}
                  </span>
                )}

                <span style={{ fontSize: 9, fontFamily: 'var(--mono)', color: 'var(--fg-4)' }}>
                  {formatTokens(turn.tokensIn, turn.tokensOut)}
                </span>
                <span style={{ fontSize: 9, fontFamily: 'var(--mono)', color: 'var(--green)', fontWeight: 600 }}>
                  {formatCost(turn.costUSD)}
                </span>
                <span style={{ fontSize: 9, fontFamily: 'var(--mono)', color: 'var(--fg-4)' }}>
                  {new Date(turn.timestamp).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}
                </span>

                {/* Hover annotation buttons */}
                <div className="annot-btns" onClick={e => e.stopPropagation()} style={{
                  display: 'none', gap: 2, alignItems: 'center', marginLeft: 4,
                }}>
                  {labels.map(l => (
                    <button key={l.key}
                      onClick={() => handleAnnotate(turn.number, l.key)}
                      title={l.text}
                      style={{
                        background: ann?.label === l.key ? l.dim : 'transparent',
                        border: `1px solid ${ann?.label === l.key ? l.color : 'var(--border)'}`,
                        borderRadius: 3, padding: '1px 5px', fontSize: 9, fontWeight: 600,
                        color: l.color, cursor: 'pointer', whiteSpace: 'nowrap',
                      }}
                    >{l.text}</button>
                  ))}
                  <button
                    onClick={() => setNotePopover(notePopover?.turn === turn.number ? null : { turn: turn.number, text: ann?.note || '' })}
                    title="Add a note to this turn"
                    style={{
                      background: ann?.note ? 'var(--teal-dim)' : 'var(--bg-2)',
                      border: `1px solid ${ann?.note ? 'var(--teal)' : 'var(--fg-4)'}`,
                      borderRadius: 3, padding: '1px 6px', fontSize: 9, fontWeight: 600,
                      color: ann?.note ? 'var(--teal)' : 'var(--fg-2)', cursor: 'pointer', whiteSpace: 'nowrap',
                    }}
                  >{ann?.note ? '\u270e Note' : '\u270e'}</button>
                </div>
              </div>

              {/* Note popover */}
              {notePopover?.turn === turn.number && (
                <div style={{
                  position: 'absolute', right: 8, top: 32, zIndex: 10,
                  background: 'var(--bg-1)', border: '1px solid var(--border)',
                  borderRadius: 6, padding: '8px 10px', width: 260,
                  display: 'flex', flexDirection: 'column', gap: 6,
                }}>
                  <div style={{ fontSize: 9, fontWeight: 600, color: 'var(--fg-3)', textTransform: 'uppercase', letterSpacing: '0.06em' }}>
                    Note for turn {turn.number}
                  </div>
                  <input
                    type="text"
                    value={notePopover.text}
                    onChange={e => setNotePopover({ ...notePopover, text: e.target.value })}
                    onKeyDown={e => {
                      if (e.key === 'Enter') handleSaveNote(turn.number, notePopover.text);
                      if (e.key === 'Escape') setNotePopover(null);
                    }}
                    placeholder="Add note..."
                    autoFocus
                    style={{
                      padding: '5px 8px', fontSize: 11, fontFamily: 'var(--mono)',
                      background: 'var(--bg-0)', border: '1px solid var(--border)',
                      borderRadius: 3, color: 'var(--fg)', outline: 'none', width: '100%',
                    }}
                  />
                  <div style={{ display: 'flex', gap: 4, justifyContent: 'flex-end' }}>
                    <button onClick={() => setNotePopover(null)} style={{
                      background: 'transparent', border: '1px solid var(--border)', borderRadius: 3,
                      padding: '2px 8px', fontSize: 9, color: 'var(--fg-3)', cursor: 'pointer',
                    }}>Cancel</button>
                    <button onClick={() => handleSaveNote(turn.number, notePopover.text)} style={{
                      background: 'var(--teal-dim)', border: '1px solid var(--teal)', borderRadius: 3,
                      padding: '2px 8px', fontSize: 9, color: 'var(--teal)', cursor: 'pointer', fontWeight: 600,
                    }}>Save</button>
                  </div>
                </div>
              )}

              {/* Expanded detail */}
              {isExpanded && hasContent && (
                <div style={{
                  background: 'var(--bg-1)', borderRadius: '0 0 6px 6px',
                  borderLeft: `2px solid ${errorCount > 0 ? 'var(--accent)' : 'var(--border)'}`,
                  padding: '12px 16px 12px 24px',
                  display: 'flex', flexDirection: 'column', gap: 14,
                }}>
                  {/* Prompt */}
                  {turn.userText && (
                    <div>
                      <SectionLabel>Prompt</SectionLabel>
                      <div style={{
                        fontSize: 12, color: 'var(--fg)', lineHeight: '1.6',
                        whiteSpace: 'pre-wrap', wordBreak: 'break-word',
                        padding: '8px 10px', background: 'var(--bg-0)',
                        borderRadius: 4, border: '1px solid var(--border)',
                      }}>
                        {turn.userText}
                      </div>
                    </div>
                  )}

                  {/* Tools */}
                  {turn.actions.length > 0 && (
                    <div>
                      <SectionLabel>Tools ({turn.actions.length})</SectionLabel>
                      {turn.actions.map((tool, idx) => renderToolDetail(tool, idx))}
                    </div>
                  )}

                  {/* Response (rendered as markdown) */}
                  {turn.outputText && turn.outputText.trim() && (
                    <div>
                      <SectionLabel>Response</SectionLabel>
                      <div style={{
                        padding: '8px 10px', background: 'var(--bg-0)',
                        borderRadius: 4, border: '1px solid var(--border)',
                      }}>
                        <Markdown text={turn.outputText} color="var(--fg-2)" />
                      </div>
                    </div>
                  )}

                  {/* Footer stats */}
                  <div style={{
                    display: 'flex', gap: 12, alignItems: 'center',
                    fontSize: 10, borderTop: '1px solid var(--border)', paddingTop: 8,
                  }}>
                    <span style={{ fontFamily: 'var(--mono)', color: 'var(--fg-3)' }}>
                      {formatTokens(turn.tokensIn, turn.tokensOut)} tokens
                    </span>
                    <span style={{ fontFamily: 'var(--mono)', color: 'var(--green)' }}>
                      {formatCost(turn.costUSD)}
                    </span>
                    {turn.model && (
                      <span style={{ fontFamily: 'var(--mono)', color: 'var(--fg-4)' }}>{turn.model}</span>
                    )}
                  </div>
                </div>
              )}

              {/* Collapsed tool pills */}
              {!isExpanded && turn.actions.length > 0 && (
                <div style={{ padding: '2px 8px 4px 28px', background: 'var(--bg-0)' }}>
                  {turn.actions.slice(0, 6).map((tool, idx) => renderToolPill(tool, idx))}
                  {turn.actions.length > 6 && (
                    <span style={{ fontSize: 9, color: 'var(--fg-4)', fontFamily: 'var(--mono)' }}>
                      +{turn.actions.length - 6} more
                    </span>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </div>

      <style>{`
        .trace-row:hover {
          background: var(--bg-1) !important;
        }
        .trace-turn:hover .annot-btns {
          display: flex !important;
        }
      `}</style>
    </div>
  );
}

function renderUnifiedDiff(oldStr: string, newStr: string): React.ReactNode {
  const oldLines = oldStr.split('\n');
  const newLines = newStr.split('\n');
  const diffLines: { type: 'ctx' | 'del' | 'add'; text: string }[] = [];

  // Simple LCS-based diff
  const oldSet = new Set(oldLines);
  const newSet = new Set(newLines);

  let oi = 0, ni = 0;
  while (oi < oldLines.length || ni < newLines.length) {
    if (oi < oldLines.length && ni < newLines.length && oldLines[oi] === newLines[ni]) {
      diffLines.push({ type: 'ctx', text: oldLines[oi] });
      oi++; ni++;
    } else if (oi < oldLines.length && !newSet.has(oldLines[oi])) {
      diffLines.push({ type: 'del', text: oldLines[oi] });
      oi++;
    } else if (ni < newLines.length && !oldSet.has(newLines[ni])) {
      diffLines.push({ type: 'add', text: newLines[ni] });
      ni++;
    } else if (oi < oldLines.length) {
      diffLines.push({ type: 'del', text: oldLines[oi] });
      oi++;
    } else {
      diffLines.push({ type: 'add', text: newLines[ni] });
      ni++;
    }
  }

  return (
    <div>
      {diffLines.map((line, i) => {
        const bg = line.type === 'del' ? 'rgba(255,49,49,0.08)' :
                   line.type === 'add' ? 'rgba(105,223,115,0.08)' : 'transparent';
        const color = line.type === 'del' ? 'var(--accent)' :
                      line.type === 'add' ? 'var(--green)' : 'var(--fg-3)';
        const prefix = line.type === 'del' ? '-' : line.type === 'add' ? '+' : ' ';
        return (
          <div key={i} style={{
            padding: '0 8px', background: bg, whiteSpace: 'pre-wrap',
            wordBreak: 'break-all', minHeight: '1.5em',
          }}>
            <span style={{ color: 'var(--fg-4)', display: 'inline-block', width: 14, userSelect: 'none' }}>{prefix}</span>
            <span style={{ color }}>{line.text}</span>
          </div>
        );
      })}
    </div>
  );
}

function SectionLabel({ children }: { children: React.ReactNode }) {
  return (
    <div style={{
      fontSize: 10, fontWeight: 600, color: 'var(--fg-3)',
      textTransform: 'uppercase', letterSpacing: '0.06em', marginBottom: 6,
    }}>
      {children}
    </div>
  );
}

const codeBlock: React.CSSProperties = {
  fontFamily: 'var(--mono)', fontSize: 10, lineHeight: '1.5',
  padding: '6px 8px', borderRadius: 4, background: 'var(--bg-0)',
  border: '1px solid var(--border)', whiteSpace: 'pre-wrap',
  wordBreak: 'break-all', maxHeight: 200, overflowY: 'auto', color: 'var(--fg-2)',
};
