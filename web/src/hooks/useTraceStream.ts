import { useEffect, useState } from 'react';
import type { Turn } from '../types';
import { traceURL } from '../components/traceURL';

export function useTraceStream(sessionId: string | null, sessionFile?: string, provider?: string): Turn[] {
  const [turns, setTurns] = useState<Turn[]>([]);

  useEffect(() => {
    if (!sessionId && !sessionFile) {
      setTurns([]);
      return;
    }

    let cancelled = false;

    async function fetchTrace() {
      try {
        const url = traceURL(sessionId ?? '', sessionFile, provider);
        const resp = await fetch(url);
        if (!resp.ok) return;
        const data = await resp.json();
        if (!cancelled && data.turns) {
          setTurns(data.turns.map((t: any) => ({
            number: t.number,
            timestamp: t.timestamp,
            userText: t.userText || '',
            outputText: t.outputText || '',
            actions: t.actions || [],
            tokensIn: t.tokensIn || 0,
            tokensOut: t.tokensOut || 0,
            costUSD: t.costUSD || 0,
            model: t.model || '',
          })));
        }
      } catch {
        // ignore
      }
    }

    fetchTrace();
    const interval = setInterval(fetchTrace, 5000);

    return () => {
      cancelled = true;
      clearInterval(interval);
    };
  }, [sessionId, sessionFile, provider]);

  return turns;
}
