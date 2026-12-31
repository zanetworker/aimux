import { test } from 'node:test';
import assert from 'node:assert/strict';
import { NowModel } from './nowModel.mjs';
import { renderNow } from './nowView.mjs';
import { fakeDocument, one, cls, fire } from './fakeDocument.test.mjs';

const tick = () => new Promise((r) => setTimeout(r, 0));
const NOW = Date.parse('2026-10-31T12:00:00Z');
const iso = (s) => new Date(NOW - s * 1000).toISOString();

test('answering on a Now card notes the session as answered, so the Next bar skips it', async () => {
  globalThis.document = fakeDocument();
  const events = [
    { seq: 1, turn: 't', kind: 'turn_started', time: iso(60), data: { text: 'go' } },
    { seq: 2, turn: 't', kind: 'approval', time: iso(50), data: { approvalId: 'ap', title: 'Run it?', options: [{ optionId: 'ok', name: 'Allow', kind: 'allow_once' }] } },
  ];
  const api = async (method, path) => {
    if (path.startsWith('/v1/sessions?')) return { sessions: [{ id: 'a', provider: 'claude', title: 'A', project: '/src/a', state: 'busy', lastActive: iso(50) }] };
    if (path.includes('/events')) return { events };
    return {};
  };
  const model = new NowModel({ api, storage: { getItem: () => null, setItem: () => {} }, now: () => NOW });
  await model.refresh();
  const ui = { openCards: new Set(), menuFor: null, storage: {}, rerender() {}, refresh() {}, open() {}, announce() {}, conversations: () => [] };
  const root = document.createElement('div');
  root.append(...renderNow(model, ui).body);
  const allow = one(root, cls('primary'));
  assert.equal(allow.textContent, 'Allow');
  fire(allow, 'click');
  await tick();
  await tick();
  assert.deepEqual([...model.answeredSessions], ['a']);
});
