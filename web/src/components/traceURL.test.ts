import { test } from 'node:test';
import assert from 'node:assert/strict';
import { traceURL } from './traceURL.ts';

test('a session file is read with its own harness parser, not always Claude Code', () => {
  assert.equal(traceURL('s1', '/x/a b.jsonl', 'codex'), '/api/trace?file=%2Fx%2Fa%20b.jsonl&provider=codex');
  assert.equal(traceURL('s1', '/x/a.jsonl', 'claude'), '/api/trace?file=%2Fx%2Fa.jsonl&provider=claude');
});

test('with no provider known the server picks its default', () => {
  assert.equal(traceURL('s1', '/x/a.jsonl', ''), '/api/trace?file=%2Fx%2Fa.jsonl');
  assert.equal(traceURL('s1', '/x/a.jsonl'), '/api/trace?file=%2Fx%2Fa.jsonl');
});

test('without a file the live agent trace is read', () => {
  assert.equal(traceURL('s1', '', 'codex'), '/api/agents/s1/trace');
});
