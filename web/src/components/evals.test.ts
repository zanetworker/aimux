// Run: node --test web/src/components/*.test.ts (Node 22 strips the types).
import test from 'node:test';
import assert from 'node:assert/strict';
import { weekStrip, fixLine, saidText, statusOf, lastSeen, proposalLines } from './evals.ts';

test('the week strip scales to the busiest week, a quiet week is a space', () => {
  assert.equal(weekStrip([0, 1, 8]), ' ▁█');
  assert.equal(weekStrip([0, 0]), '  ');
  assert.equal(weekStrip([3]), '█');
});

test('the fix line: "-" for preferences and untyped, "none" without a fix, else the latest and what came since', () => {
  assert.equal(fixLine({ id: 'preferences', fixes: [] }), '-');
  assert.equal(fixLine({ id: 'untyped', fixes: [] }), '-');
  assert.equal(fixLine({ id: 'x', fixes: [] }), 'none');
  assert.equal(fixLine({ id: 'x', fixes: null }), 'none');
  assert.equal(fixLine({ id: 'x', fixes: [{ since: 0 }, { since: 5 }] }), 'applied · 0 since');
});

test('saidText shows the paste wrapper as [pasted] and keeps the words', () => {
  assert.equal(saidText('look: <pasted_content id="8955">error: schema 6</pasted_content id="8955"> fix it'), 'look: [pasted] error: schema 6 fix it');
  assert.equal(saidText('what about here: <pasted_content id="0ee2"> Meeting Title: Sync'), 'what about here: [pasted] Meeting Title: Sync');
  assert.equal(saidText('plain words'), 'plain words');
  assert.equal(saidText(undefined), '');
});

test('a row says new, kept or dropped from the standing review', () => {
  assert.equal(statusOf('k1', {}), 'new');
  assert.equal(statusOf('k1', { k1: { verdict: 'keep' } }), 'kept');
  assert.equal(statusOf('k1', { k1: { verdict: 'drop' } }), 'dropped');
  assert.equal(statusOf('k1', { k1: { verdict: '' } }), 'new');
});

test('lastSeen: the zero time (nothing in the window) is "-", a real time an age', () => {
  const at = Date.parse('2026-12-20T12:00:00Z');
  assert.equal(lastSeen('0001-01-01T00:00:00Z', at), '-');
  assert.equal(lastSeen(undefined, at), '-');
  assert.notEqual(lastSeen('2026-12-20T10:00:00Z', at), '-');
});

test('a new fix with nothing since says its age, a settled one does not', () => {
  assert.equal(fixLine({ id: 't', fixes: [{ since: 0, settled: false, age: '2h' }] }), 'applied · 0 since · 2h');
  assert.equal(fixLine({ id: 't', fixes: [{ since: 0, settled: true, age: '9d' }] }), 'applied · 0 since');
  assert.equal(fixLine({ id: 't', fixes: [{ since: 3, settled: false, age: '2h' }] }), 'applied · 3 since');
});

test('the proposal lines: target, text as written, the hook spec, further changes and why', () => {
  const lines = proposalLines({
    fix_id: 'f-1', status: 'approved', target: { type: 'hook', path: '/h/claims.py' }, text: 'line one\n  indented',
    hook: { trigger: 'Stop', condition: 'a claim', false_positives: 'quotes' },
    changes: [{ target: { type: 'rule', path: '/h/settings.json' }, text: 'register' }], why: 'spans projects',
  });
  assert.deepEqual(lines, ['approved · f-1', 'hook · /h/claims.py', 'line one\n  indented', 'trigger: Stop', 'checks: a claim',
    'false positives: quotes', 'also: rule · /h/settings.json', 'register', 'why: spans projects']);
  assert.deepEqual(proposalLines(null), []);
});
