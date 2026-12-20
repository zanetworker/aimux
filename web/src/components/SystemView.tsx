import { useEffect, useState, type CSSProperties, type ReactNode } from 'react';
import {
  actionFor, activityText, ago, applyBody, budgetLevel, buildNumber, engineWords, isCommand, meterNotes, noFindings, pageForKey, shortTokens, toolNotes, toolTime, verdictLine,
  type ActionInfo, type ActionPreview, type DoctorDoc, type EnginesDoc, type FindingsDoc, type MeterDoc, type OverviewDoc, type ServicesDoc, type SubagentDoc, type ToolDoc,
  correctionType, type CorrectionList,
} from './system';

// The System page. It opens on an overview that fits one screen (GET /api/system/overview, the same
// controller.SystemOverview the TUI shows): the verdict, what needs the owner, and a line per page. One page at a
// time opens below it: what `aimux findings`, `aimux status`, `aimux model proxy doctor`, `aimux engine list` and
// `aimux cost` print. Where something is wrong it gives the command; where aimux can act on an item that needs
// the owner (GET /api/actions), Act previews it and applies it on the owner's say-so (POST /api/actions/{id}).

// at is when data was read, by this browser's clock: ages on the page are counted from it.
interface Loaded<T> { data: T | null; error: string | null; at: number; }
interface Read<T> extends Loaded<T> { url: string; }

// useJSON reads url now and every `every` ms. A failed read keeps the last good answer beside the error. An
// answer is shown only for the url that fetched it: after the url changes, nothing until the new one is read.
function useJSON<T>(url: string, every: number): Loaded<T> {
  const [state, setState] = useState<Read<T>>({ url, data: null, error: null, at: 0 });
  useEffect(() => {
    let live = true;
    const read = () => fetch(url)
      .then(async r => {
        const doc = await r.json().catch(() => null);
        if (!r.ok) throw new Error(doc?.error || `the server answered ${r.status}`);
        return doc as T;
      })
      .then(data => { if (live) setState({ url, data, error: null, at: Date.now() }); })
      .catch(e => { if (live) setState(s => (s.url === url ? { ...s, error: e.message } : { url, data: null, error: e.message, at: 0 })); });
    read();
    const timer = setInterval(read, every);
    return () => { live = false; clearInterval(timer); };
  }, [url, every]);
  return state.url === url ? state : { data: null, error: null, at: 0 };
}

const levelColor: Record<string, string> = {
  ok: 'var(--green)', warn: 'var(--orange)', degraded: 'var(--orange)', fail: 'var(--accent)', down: 'var(--accent)',
};

function Level({ level }: { level: string }) {
  const color = levelColor[level] ?? 'var(--fg-3)';
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--fg)' }}>
      <span aria-hidden style={{ width: 7, height: 7, borderRadius: '50%', background: color, flexShrink: 0 }} />
      {level}
    </span>
  );
}

const cell: CSSProperties = { padding: '7px 16px 7px 0', textAlign: 'left', verticalAlign: 'top', fontSize: 12 };
const numeric: CSSProperties = { ...cell, textAlign: 'right', fontFamily: 'var(--mono)', fontVariantNumeric: 'tabular-nums' };
const mono: CSSProperties = { fontFamily: 'var(--mono)', fontSize: 11.5 };

function Table({ head, right = [], children }: { head: string[]; right?: number[]; children: ReactNode }) {
  return (
    <div style={{ overflowX: 'auto' }}>
      <table style={{ borderCollapse: 'collapse', width: '100%' }}>
        <thead>
          <tr>
            {head.map((h, i) => (
              <th key={h} scope="col" style={{ ...cell, textAlign: right.includes(i) ? 'right' : 'left', color: 'var(--fg-3)', fontWeight: 500, borderBottom: '1px solid var(--border-hover)' }}>{h}</th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

const row: CSSProperties = { borderBottom: '1px solid var(--border)' };

function Section({ title, command, error, children }: { title: string; command: string; error?: string | null; children: ReactNode }) {
  return (
    <section style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
      <header style={{ display: 'flex', alignItems: 'baseline', justifyContent: 'space-between', gap: 12 }}>
        <h2 style={{ margin: 0, fontSize: 14, fontWeight: 600, color: 'var(--fg)' }}>{title}</h2>
        <code style={{ ...mono, color: 'var(--fg-3)' }}>{command}</code>
      </header>
      {error && <p role="alert" style={{ margin: 0, fontSize: 12, color: 'var(--accent)' }}>Could not be read: {error}</p>}
      {children}
    </section>
  );
}

const Note = ({ children }: { children: ReactNode }) => (
  <p style={{ margin: 0, fontSize: 12, color: 'var(--fg-2)', lineHeight: 1.5 }}>{children}</p>
);

// A fix: a command is set as one, to be selected whole; advice in words stays words.
const Fix = ({ children }: { children: string }) => (isCommand(children)
  ? <code style={{ ...mono, color: 'var(--fg)', background: 'var(--bg-2)', padding: '1px 6px', borderRadius: 3, userSelect: 'all' }}>{children}</code>
  : <span style={{ color: 'var(--fg)' }}>{children}</span>);

function Services() {
  const { data, error, at: now } = useJSON<ServicesDoc>('/api/services', 15_000);
  return (
    <Section title="Services" command="aimux status" error={error}>
      {data && (
        <>
          <Table head={['Service', 'State', 'Build', 'Up', 'Address', 'Last activity']}>
            {data.services.map(s => (
              <tr key={s.name} style={row}>
                <td style={cell}>{s.name}</td>
                <td style={cell}><Level level={s.state} />{s.reason && <span style={{ color: 'var(--fg-2)' }}> · {s.reason}</span>}</td>
                <td style={{ ...cell, ...mono }}>{buildNumber(s.build)}{s.build_note && <span style={{ color: 'var(--orange)' }}> ({s.build_note})</span>}</td>
                <td style={{ ...cell, ...mono }}>{ago(s.started_at, now)}</td>
                <td style={{ ...cell, ...mono, color: 'var(--fg-2)' }}>{s.address ?? '-'}</td>
                <td style={{ ...cell, ...mono, color: 'var(--fg-2)' }}>{activityText(s, now)}</td>
              </tr>
            ))}
          </Table>
          {data.attention.length === 0
            ? <Note>Nothing needs attention. This aimux is build {buildNumber(data.cli_build)}.</Note>
            : (
              <ul style={{ margin: 0, padding: 0, listStyle: 'none', display: 'flex', flexDirection: 'column', gap: 6 }}>
                {data.attention.map(a => (
                  <li key={a.problem} style={{ fontSize: 12, color: 'var(--fg)', lineHeight: 1.6 }}>
                    {a.problem}{a.fix && <> To fix it: <Fix>{a.fix}</Fix></>}
                  </li>
                ))}
              </ul>
            )}
        </>
      )}
    </Section>
  );
}

function Doctor() {
  const { data, error } = useJSON<DoctorDoc>('/api/proxy/doctor', 60_000);
  const open = data?.findings.filter(f => f.level !== 'ok') ?? [];
  const fine = data?.findings.filter(f => f.level === 'ok') ?? [];
  return (
    <Section title="Model proxy" command="aimux model proxy doctor" error={error}>
      {data && (
        <>
          <Note><span style={{ color: 'var(--fg)' }}>{verdictLine(data.findings)}</span> Checked on port {data.port}.</Note>
          {data.allowance?.map(line => (
            <p key={line} style={{ margin: 0, fontSize: 12, color: 'var(--fg)', lineHeight: 1.5 }}>{line}</p>
          ))}
          {open.length > 0 && (
            <ul style={{ margin: 0, padding: 0, listStyle: 'none', display: 'flex', flexDirection: 'column', gap: 10 }}>
              {open.map(f => (
                <li key={f.id} style={{ display: 'grid', gridTemplateColumns: '64px 1fr', gap: 8, alignItems: 'start', fontSize: 12, lineHeight: 1.6 }}>
                  <Level level={f.level} />
                  <div>
                    <div style={{ color: 'var(--fg)' }}>{f.detail}</div>
                    {f.fix && <div style={{ color: 'var(--fg-2)', marginTop: 2 }}>What to do: <Fix>{f.fix}</Fix></div>}
                  </div>
                </li>
              ))}
            </ul>
          )}
          {fine.length > 0 && (
            <details>
              <summary style={{ fontSize: 12, color: 'var(--fg-2)', cursor: 'pointer' }}>{fine.length} {fine.length === 1 ? 'check passes' : 'checks pass'}</summary>
              <ul style={{ margin: '8px 0 0', padding: 0, listStyle: 'none', display: 'flex', flexDirection: 'column', gap: 4 }}>
                {fine.map(f => (
                  <li key={f.id} style={{ display: 'grid', gridTemplateColumns: '64px 1fr', gap: 8, fontSize: 12, color: 'var(--fg-2)', lineHeight: 1.6 }}>
                    <Level level="ok" /><span>{f.detail}</span>
                  </li>
                ))}
              </ul>
            </details>
          )}
        </>
      )}
    </Section>
  );
}

function Engines() {
  const { data, error } = useJSON<EnginesDoc>('/api/engines', 60_000);
  const words = data?.engines.map(engineWords) ?? [];
  const silent = words.length > 0 && words.every(w => w.running === '-');
  return (
    <Section title="Engines and roles" command="aimux engine list" error={error}>
      {data && (
        <>
          <Table head={['Engine', 'In the file', 'Running', 'Type', 'Key']}>
            {data.engines.map((e, i) => (
              <tr key={e.name} style={row}>
                <td style={cell}>{e.name}</td>
                <td style={cell}>{words[i].file}</td>
                <td style={{ ...cell, color: words[i].differs ? 'var(--orange)' : undefined }}>{words[i].running}</td>
                <td style={{ ...cell, ...mono, color: 'var(--fg-2)' }}>{e.type}</td>
                <td style={{ ...cell, color: 'var(--fg-2)' }}>{e.key_at ?? '-'}</td>
              </tr>
            ))}
          </Table>
          {silent && <Note>The inference proxy on port {data.port} did not say which engines it runs: it does not answer, or it is a build from before it said. Only the file is shown.</Note>}
          {words.some(w => w.differs) && <Note>The running proxy and the file differ. To make them match: <Fix>aimux setup --apply</Fix></Note>}

          <Table head={['Role', 'Uses', 'Model', 'Answered by']}>
            {data.roles.map(r => (
              <tr key={r.role} style={row}>
                <td style={cell}>{r.role}</td>
                <td style={{ ...cell, ...mono }}>{r.entry ?? '-'}</td>
                <td style={{ ...cell, ...mono }}>{r.model ?? (r.role === 'main' ? 'chosen in the session' : '-')}</td>
                <td style={cell}>{r.engine ?? '-'}{r.note && <span style={{ color: 'var(--orange)' }}> · {r.note}</span>}</td>
              </tr>
            ))}
          </Table>

          {data.subagents.length > 0 && (
            <details>
              <summary style={{ fontSize: 12, color: 'var(--fg-2)', cursor: 'pointer' }}>
                {data.subagents.length} subagent {data.subagents.length === 1 ? 'definition' : 'definitions'}
              </summary>
              <div style={{ marginTop: 8 }}>
                <Table head={['Subagent', 'Defined in', 'Names the model', 'Runs on']}>
                  {data.subagents.map(s => (
                    <tr key={`${s.defined_in}/${s.name}`} style={row}>
                      <td style={cell}>{s.name}</td>
                      <td style={{ ...cell, ...mono, color: 'var(--fg-2)' }}>{s.defined_in}</td>
                      <td style={{ ...cell, ...mono }}>{s.model ?? '-'}</td>
                      <td style={cell}>{s.runs_on ? `${s.runs_on}${s.from_role ? ' (the subagent role)' : ''}` : "the session's model"}</td>
                    </tr>
                  ))}
                </Table>
                <div style={{ marginTop: 8 }}>
                  <Note>What each would run on going by the config file. A definition that names a model keeps it; the others follow the subagent role when one is set.</Note>
                </div>
              </div>
            </details>
          )}

          {((data.budgets ?? []).length > 0 || data.budgets_error) && (
            <div style={{ marginTop: 12 }}>
              <div style={{ fontSize: 12, color: 'var(--fg-2)', marginBottom: 4 }}>Budgets (aimux engine budget)</div>
              {data.budgets_error && (
                <div style={{ ...mono, fontSize: 12, color: levelColor.warn }}>could not be read: {data.budgets_error}</div>
              )}
              {(data.budgets ?? []).map(b => {
                const level = budgetLevel(b.state);
                return (
                  <div key={b.engine} style={{ ...mono, fontSize: 12, color: level === 'ok' ? 'var(--fg-1)' : levelColor[level] }}>{b.line}</div>
                );
              })}
            </div>
          )}
        </>
      )}
    </Section>
  );
}

const SINCE = ['24h', '7d', '30d', 'all'] as const;
const BY = ['role', 'model', 'session', 'day'] as const;

function Choice<T extends string>({ label, options, value, onChange }: { label: string; options: readonly T[]; value: T; onChange: (v: T) => void }) {
  return (
    <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 12, color: 'var(--fg-2)' }}>
      {label}
      <select value={value} onChange={e => onChange(e.target.value as T)} style={{
        background: 'var(--bg-1)', color: 'var(--fg)', border: '1px solid var(--border-hover)', borderRadius: 4, padding: '3px 6px', fontSize: 12,
      }}>
        {options.map(o => <option key={o} value={o}>{o}</option>)}
      </select>
    </label>
  );
}

function Spend() {
  const [since, setSince] = useState<typeof SINCE[number]>('24h');
  const [by, setBy] = useState<typeof BY[number]>('role');
  const { data, error } = useJSON<MeterDoc>(`/api/meter?since=${since}&by=${by}`, 60_000);
  const rows = data?.rows ?? [];
  const approx = (r: { estimated?: boolean }, n: number | undefined) => (r.estimated ? '~' : '') + shortTokens(n ?? 0);
  return (
    <Section title="Model calls" command={`aimux cost --since ${since} --by ${by}`} error={error}>
      <div style={{ display: 'flex', gap: 16 }}>
        <Choice label="Since" options={SINCE} value={since} onChange={setSince} />
        <Choice label="By" options={BY} value={by} onChange={setBy} />
      </div>
      {rows.length > 0 && (
        <Table head={[by[0].toUpperCase() + by.slice(1), 'Calls', 'Failed', 'Input', 'Cached', 'Output', 'Engines']} right={[1, 2, 3, 4, 5]}>
          {rows.map(r => (
            <tr key={r.key} style={row}>
              <td style={{ ...cell, ...mono }} title={r.key}>{by === 'session' ? r.key.slice(0, 8) : r.key || <span style={{ color: 'var(--fg-3)' }}>none named</span>}</td>
              <td style={numeric}>{r.requests}</td>
              <td style={{ ...numeric, color: r.failed ? 'var(--orange)' : 'var(--fg-3)' }}>{r.failed ?? 0}</td>
              <td style={numeric}>{approx(r, r.input_tokens)}</td>
              <td style={numeric}>{approx(r, r.cached_input_tokens)}</td>
              <td style={numeric}>{approx(r, r.output_tokens)}</td>
              <td style={{ ...cell, color: 'var(--fg-2)' }}>{r.engines?.join(', ') ?? '-'}</td>
            </tr>
          ))}
        </Table>
      )}
      {data && (
        <Note>
          Counted from the ledger: calls and tokens, not money.
          {meterNotes(data).map(n => <span key={n}> {n}</span>)}
        </Note>
      )}
    </Section>
  );
}

// What is worth a look, each finding with what to do about it: what `aimux findings` prints, and the first
// section of the TUI's System view. A warning can break or cost now; a note is good to know.
function Findings() {
  const [since, setSince] = useState<typeof SINCE[number]>('7d');
  const { data, error } = useJSON<FindingsDoc>(`/api/findings?since=${since}`, 30000);
  const findings = data?.findings ?? [];
  return (
    <Section title="Worth a look" command={`aimux findings --since ${since}`} error={error}>
      <div style={{ display: 'flex', gap: 16 }}>
        <Choice label="Since" options={SINCE} value={since} onChange={setSince} />
      </div>
      {data && findings.length === 0 && <Note>{noFindings(data, since)}</Note>}
      {findings.map(f => (
        <div key={f.id} style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5, color: 'var(--fg)' }}>
            <span aria-hidden style={{ width: 7, height: 7, borderRadius: '50%', flexShrink: 0, background: f.level === 'warn' ? 'var(--orange)' : 'var(--fg-3)' }} />
            <span style={{ fontWeight: 600 }}>{f.title}</span>
            {f.level === 'warn' && <span style={{ fontSize: 10, letterSpacing: '0.04em', textTransform: 'uppercase', color: 'var(--orange)' }}>warning</span>}
          </div>
          <table style={{ borderCollapse: 'collapse', marginLeft: 15, width: 'max-content', maxWidth: '100%' }}>
            <tbody>
              {f.rows.map(r => (
                <tr key={r.name + r.value}>
                  <td style={{ ...cell, ...mono, padding: '2px 16px 2px 0' }}>{r.name}</td>
                  <td style={{ ...cell, padding: '2px 0', color: 'var(--fg-2)' }}>{f.id === 'services' ? <Fix>{r.value}</Fix> : r.value}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {f.fix && <div style={{ marginLeft: 15, fontSize: 12, color: 'var(--fg-2)' }}>Do: <Fix>{f.fix}</Fix></div>}
        </div>
      ))}
      {data?.incomplete && <Note>The ledger has lines that could not be read, so this may be short.</Note>}
    </Section>
  );
}

// The ledger's tool calls per tool, and its subagent runs by what they did: what `aimux cost --by tool` and
// `--by subagent` print.
function Tools() {
  const [since, setSince] = useState<typeof SINCE[number]>('7d');
  const tools = useJSON<ToolDoc>(`/api/meter?since=${since}&by=tool`, 30000);
  const subagents = useJSON<SubagentDoc>(`/api/meter?since=${since}&by=subagent`, 30000);
  const rows = tools.data?.rows ?? [];
  const runs = subagents.data?.rows ?? [];
  return (
    <Section title="Tool calls and subagents" command={`aimux cost --since ${since} --by tool`} error={tools.error ?? subagents.error}>
      <div style={{ display: 'flex', gap: 16 }}>
        <Choice label="Since" options={SINCE} value={since} onChange={setSince} />
      </div>
      {rows.length > 0 && (
        <Table head={['Tool', 'Server', 'Calls', 'Failed', 'Time']} right={[2, 3, 4]}>
          {rows.map(r => (
            <tr key={(r.server ?? '') + '/' + r.tool} style={row}>
              <td style={{ ...cell, ...mono }}>{r.tool || <span style={{ color: 'var(--fg-3)' }}>not named</span>}</td>
              <td style={{ ...cell, color: 'var(--fg-2)' }}>{r.server || '-'}</td>
              <td style={numeric}>{r.calls}</td>
              <td style={{ ...numeric, color: r.failed ? 'var(--orange)' : 'var(--fg-3)' }}>{r.failed}</td>
              <td style={numeric}>{toolTime(r)}</td>
            </tr>
          ))}
        </Table>
      )}
      {tools.data && toolNotes(tools.data).length > 0 && <Note>{toolNotes(tools.data).join(' ')}</Note>}
      {runs.length > 0 && (
        <Table head={['Subagent kind', 'Did', 'Runs', 'Model calls', 'Tool calls', 'Tokens']} right={[2, 3, 4, 5]}>
          {runs.map(r => (
            <tr key={r.type + '/' + r.did} style={row}>
              <td style={{ ...cell, ...mono }}>{r.type}</td>
              <td style={{ ...cell, color: 'var(--fg-2)' }}>{r.did}</td>
              <td style={numeric}>{r.runs}</td>
              <td style={numeric}>{r.model_calls}</td>
              <td style={numeric}>{r.tool_calls}</td>
              <td style={numeric}>{shortTokens(r.tokens)}</td>
            </tr>
          ))}
        </Table>
      )}
      {runs.length > 0 && <Note>"Did" is read from the tools a run used: what it used, not what it achieved. Tokens are input, cached included, and output.</Note>}
    </Section>
  );
}

// The harnesses installed here and the state of the sandboxes: the TUI's sixth page.
function Machine() {
  const providers = useJSON<{ providers: { name: string; enabled: boolean; installed: boolean }[] }>('/api/health/providers', 60_000);
  const findings = useJSON<FindingsDoc>('/api/findings?since=7d', 30_000);
  const sandboxes = findings.data?.findings.find(f => f.id === 'sandboxes');
  return (
    <Section title="Harnesses and sandboxes" command="aimux findings" error={providers.error ?? findings.error}>
      {providers.data && (
        <Table head={['Harness', 'Installed', 'Enabled']}>
          {providers.data.providers.map(p => (
            <tr key={p.name} style={row}>
              <td style={cell}>{p.name}</td>
              <td style={cell}><Level level={p.installed ? 'ok' : 'down'} /></td>
              <td style={{ ...cell, color: 'var(--fg-2)' }}>{p.enabled ? 'yes' : 'no'}</td>
            </tr>
          ))}
        </Table>
      )}
      {sandboxes
        ? (
          <>
            <Note><span style={{ color: 'var(--fg)' }}>{sandboxes.title}</span></Note>
            <Table head={['Sandbox', 'State']}>
              {sandboxes.rows.map(r => <tr key={r.name} style={row}><td style={{ ...cell, ...mono }}>{r.name}</td><td style={cell}>{r.value}</td></tr>)}
            </Table>
            {sandboxes.fix && <Note>Do: <Fix>{sandboxes.fix}</Fix></Note>}
          </>
        )
        : findings.data && <Note>No sandbox is in trouble.</Note>}
    </Section>
  );
}

// Evals is the corrections detection recorded in the last 7 days: aimux evals corrections.
function Evals() {
  const list = useJSON<CorrectionList>('/api/evals/corrections?since=7d', 60_000);
  const items = list.data?.items ?? [];
  return (
    <Section title="Corrections" command="aimux evals corrections" error={list.error}>
      {list.data && items.length === 0 && list.data.unreadable > 0 && (
        <Note>No readable corrections in the last 7 days; the list may be incomplete.</Note>
      )}
      {list.data && items.length === 0 && list.data.unreadable === 0 && (
        <Note>No corrections recorded in the last 7 days. <Fix>aimux evals detect</Fix> reads your finished sessions and records where you corrected the agent.</Note>
      )}
      {items.length > 0 && (
        <Table head={['When', 'Project', 'Type', 'What you said']}>
          {items.map(c => (
            <tr key={c.case_key} style={row}>
              <td style={{ ...cell, ...mono, whiteSpace: 'nowrap' }}>{ago(c.captured_at, list.at)}</td>
              <td style={cell}>{c.project || '-'}</td>
              <td style={{ ...cell, ...mono }}>{correctionType(c)}</td>
              <td style={{ ...cell, color: 'var(--fg-2)' }}>{c.correction.text ?? "-"}</td>
            </tr>
          ))}
        </Table>
      )}
      {(list.data?.unreadable ?? 0) > 0 && <Note>{list.data?.unreadable} lines of the corrections file could not be read.</Note>}
    </Section>
  );
}

const pages: Record<string, () => ReactNode> = {
  findings: () => <><Findings /><Tools /></>,
  services: () => <Services />,
  proxy: () => <Doctor />,
  engines: () => <Engines />,
  calls: () => <Spend />,
  machine: () => <Machine />,
  evals: () => <Evals />,
};

const chip: CSSProperties = {
  display: 'grid', gridTemplateColumns: '18px 120px 1fr auto', gap: 10, alignItems: 'baseline', width: '100%', textAlign: 'left',
  background: 'transparent', border: 0, borderBottom: '1px solid var(--border)', padding: '8px 4px', color: 'var(--fg)', fontSize: 12.5, cursor: 'pointer',
};

// postAction asks the server to preview an action (empty body) or apply it against a preview (digest).
// A request that never reached the server comes back as an error too, so the panel never waits forever.
async function postAction(id: string, body: object): Promise<{ action?: ActionInfo; preview?: ActionPreview; result?: string; error?: string }> {
  try {
    const res = await fetch('/api/actions/' + id, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    return await res.json().catch(() => ({ error: `the server answered ${res.status}` }));
  } catch (e) {
    return { error: `the server could not be reached (${e instanceof Error ? e.message : String(e)}); refresh to see whether it was done` };
  }
}

// ActionPanel previews an action, applies it on Apply against that preview, asks a second time for one that
// cannot be undone (naming what stays), and shows what was done: the same steps as aimux findings --fix.
function ActionPanel({ action, onClose, onDone }: { action: ActionInfo; onClose: () => void; onDone: () => void }) {
  const [preview, setPreview] = useState<ActionPreview | null>(null);
  const [stage, setStage] = useState<'loading' | 'ask' | 'second' | 'busy' | 'done'>('loading');
  const [result, setResult] = useState('');
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let live = true;
    postAction(action.id, {}).then(r => {
      if (!live) return;
      if (r.preview) setPreview(r.preview);
      if (r.error) { setResult(r.error); setFailed(true); setStage('done'); } else setStage('ask');
    });
    return () => { live = false; };
  }, [action.id]);
  const apply = (undoConfirmed: boolean) => {
    if (!preview) return;
    const body = applyBody(action, preview, undoConfirmed);
    if (!body) { setStage('second'); return; }
    setStage('busy');
    postAction(action.id, body).then(r => {
      // A failure shows its reason with what the command said, which is often why.
      setResult(r.error ? r.error + (r.result ? ` (${r.result})` : '') : r.result || ''); setFailed(!!r.error); setStage('done'); onDone();
    });
  };
  const button: CSSProperties = { fontSize: 12, padding: '4px 10px', borderRadius: 4, border: '1px solid var(--border)', background: 'var(--bg-2)', color: 'var(--fg)', cursor: 'pointer' };
  return (
    <section aria-label="Action" style={{ border: '1px solid var(--border)', borderRadius: 6, padding: 12, display: 'flex', flexDirection: 'column', gap: 8 }}>
      <strong style={{ fontSize: 13 }}>{action.label}</strong>
      {preview?.text && <pre style={{ ...mono, margin: 0, fontSize: 12, whiteSpace: 'pre-wrap', color: 'var(--fg-2)' }}>{preview.text}</pre>}
      {stage === 'loading' && <Note>Working out what it would do...</Note>}
      {stage === 'ask' && <div style={{ display: 'flex', gap: 8 }}><button type="button" style={button} onClick={() => apply(false)}>Apply</button><button type="button" style={button} onClick={onClose}>Cancel</button></div>}
      {stage === 'second' && (
        <div style={{ display: 'flex', gap: 8, alignItems: 'baseline', flexWrap: 'wrap' }}>
          <span style={{ color: 'var(--orange)', fontSize: 12.5 }}>This cannot be undone: {action.undo}.</span>
          <button type="button" style={button} onClick={() => apply(true)}>Go ahead</button><button type="button" style={button} onClick={onClose}>Cancel</button>
        </div>
      )}
      {stage === 'busy' && <Note>Doing it...</Note>}
      {stage === 'done' && (
        <div style={{ display: 'flex', gap: 8, alignItems: 'baseline' }}>
          <span role="status" style={{ fontSize: 12.5, color: failed ? 'var(--accent)' : 'var(--green)' }}>{failed ? 'Not done: ' : 'Done: '}{result}</span>
          <button type="button" style={button} onClick={onClose}>Close</button>
        </div>
      )}
    </section>
  );
}

// The overview: the verdict, what needs the owner (each opens the page its details are on, and Act offers what
// aimux can do about it), and a line per page.
function Overview({ doc, error, page, open, actions, act }: {
  doc: OverviewDoc | null; error: string | null; page: string; open: (id: string) => void;
  actions: ActionInfo[] | null; act: (a: ActionInfo) => void;
}) {
  if (!doc) {
    return <Note>{error ? `Could not be read: ${error}` : 'Reading this machine...'}</Note>;
  }
  return (
    <section style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      {error && <p role="alert" style={{ margin: 0, fontSize: 12, color: 'var(--accent)' }}>The last reading failed ({error}); showing the one before.</p>}
      <h2 style={{ margin: 0, fontSize: 15, fontWeight: 600, display: 'flex', alignItems: 'center', gap: 8 }}>
        <span aria-hidden style={{ width: 9, height: 9, borderRadius: '50%', background: levelColor[doc.level] ?? 'var(--fg-3)' }} />
        {doc.verdict.join(' · ')}
      </h2>
      {doc.needs_you.length > 0 && (
        <ul aria-label="Needs you" style={{ margin: 0, padding: 0, listStyle: 'none', display: 'flex', flexDirection: 'column', gap: 6 }}>
          {doc.needs_you.map(n => (
            <li key={n.id || n.page + n.text} style={{ display: 'flex', gap: 10, alignItems: 'baseline', fontSize: 12.5 }}>
              <span style={{ color: levelColor[n.level] }}>!</span>
              <button type="button" onClick={() => open(n.page)} style={{ ...chip, display: 'inline', width: 'auto', border: 0, padding: 0, textDecoration: 'underline', textDecorationColor: 'var(--border-hover)' }}>{n.text}</button>
              {n.fix && <span style={{ color: 'var(--fg-2)' }}><Fix>{n.fix}</Fix></span>}
              {(() => { const a = actionFor(actions, n.id); return a && <button type="button" onClick={() => act(a)} title={a.label}
                style={{ fontSize: 11.5, padding: '2px 8px', borderRadius: 4, border: '1px solid var(--border)', background: 'var(--bg-2)', color: 'var(--fg)', cursor: 'pointer' }}>Act</button>; })()}
            </li>
          ))}
        </ul>
      )}
      <nav aria-label="Pages" style={{ display: 'flex', flexDirection: 'column' }}>
        {doc.pages.map(p => (
          <button key={p.id} type="button" aria-current={page === p.id ? 'page' : undefined} onClick={() => open(page === p.id ? '' : p.id)}
            style={{ ...chip, background: page === p.id ? 'var(--bg-2)' : 'transparent' }}>
            <span style={{ ...mono, color: 'var(--fg-3)' }}>{p.key}</span>
            <span style={{ fontWeight: 600 }}>{p.name}</span>
            <span style={{ color: p.level === 'warn' || p.level === 'fail' ? levelColor[p.level] : 'var(--fg-2)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{p.line}</span>
            <span style={{ ...mono, color: 'var(--fg-3)' }}>{p.window}</span>
          </button>
        ))}
      </nav>
    </section>
  );
}

export function SystemView() {
  const [reads, setReads] = useState(0); // bumped after an action, so the overview and the actions are read again
  const { data, error } = useJSON<OverviewDoc>('/api/system/overview' + (reads ? `?after=${reads}` : ''), 15_000);
  const actions = useJSON<ActionInfo[]>('/api/actions' + (reads ? `?after=${reads}` : ''), 15_000).data;
  const [acting, setActing] = useState<ActionInfo | null>(null);
  const [page, setPage] = useState('');
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const typing = e.target instanceof HTMLElement && ['INPUT', 'SELECT', 'TEXTAREA'].includes(e.target.tagName);
      if (e.key === 'Escape' && !typing) { setPage(''); return; }
      const id = pageForKey(data, e.key, typing || e.metaKey || e.ctrlKey || e.altKey);
      if (id) setPage(id);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [data]);
  const body = pages[page];
  return (
    <div style={{ flex: 1, overflowY: 'auto', padding: '20px 24px 40px' }}>
      <div style={{ maxWidth: 1080, display: 'flex', flexDirection: 'column', gap: 28 }}>
        {acting && <ActionPanel key={acting.id} action={acting} onClose={() => setActing(null)} onDone={() => setReads(n => n + 1)} />}
        <Overview doc={data} error={error} page={page} open={setPage} actions={actions} act={setActing} />
        {body && body()}
      </div>
    </div>
  );
}
