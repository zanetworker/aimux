// traceURL is where a session's trace is read: its file with its own harness's parser, or the live agent's.
export function traceURL(sessionId: string, sessionFile?: string, provider?: string): string {
  if (!sessionFile) return `/api/agents/${sessionId}/trace`;
  const url = `/api/trace?file=${encodeURIComponent(sessionFile)}`;
  return provider ? `${url}&provider=${encodeURIComponent(provider)}` : url;
}
