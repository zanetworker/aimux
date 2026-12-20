// Shared by the System and Evals tabs: reading a machine endpoint on a timer, and the table styles.
import { useEffect, useState, type CSSProperties } from 'react';

// at is when data was read, by this browser's clock: ages on the page are counted from it.
export interface Loaded<T> { data: T | null; error: string | null; at: number; }
interface Read<T> extends Loaded<T> { url: string; }

// useJSON reads url now and every `every` ms. A failed read keeps the last good answer beside the error. An
// answer is shown only for the url that fetched it: after the url changes, nothing until the new one is read.
export function useJSON<T>(url: string, every: number): Loaded<T> {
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

export const cell: CSSProperties = { padding: '7px 16px 7px 0', textAlign: 'left', verticalAlign: 'top', fontSize: 12 };
export const mono: CSSProperties = { fontFamily: 'var(--mono)', fontSize: 11.5 };
export const row: CSSProperties = { borderBottom: '1px solid var(--border)' };
