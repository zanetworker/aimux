// Run: node --test web/src/components/*.test.ts (Node 22 strips the types).
import test from 'node:test';
import assert from 'node:assert/strict';
import { actionFor, applyBody, tabFromHash, meterNotes, activityText, ago, buildNumber, engineWords, isCommand, noFindings, pageForKey, shortDuration, shortTokens, toolNotes, toolTime, verdictLine, type OverviewDoc, budgetLevel, correctionType } from './system.ts';

test('token counts are shortened to what a table can hold', () => {
  assert.equal(shortTokens(0), '0');
  assert.equal(shortTokens(950), '950');
  assert.equal(shortTokens(1000), '1.0k');
  assert.equal(shortTokens(136082), '136k');
  assert.equal(shortTokens(7917071), '7.9M');
  assert.equal(shortTokens(43491369), '43M');
  assert.equal(shortTokens(undefined), '-');
});

test('a time is said as how long ago, largest unit only', () => {
  const now = Date.parse('2026-11-27T10:00:00Z');
  assert.equal(ago('2026-11-27T09:59:55Z', now), '5s');
  assert.equal(ago('2026-11-27T09:57:00Z', now), '3m');
  assert.equal(ago('2026-11-27T08:00:00Z', now), '2h');
  assert.equal(ago('2026-11-23T10:00:00Z', now), '4d');
  // A clock a little ahead is now, not a negative age; no time or a broken one is a dash.
  assert.equal(ago('2026-11-27T10:00:02Z', now), '0s');
  assert.equal(ago(undefined, now), '-');
  assert.equal(ago('not a time', now), '-');
});

test('a build is its number, as aimux status shows it', () => {
  assert.equal(buildNumber('v0.14.0-326-g2b30bc09'), '326');
  assert.equal(buildNumber('v0.14.0'), 'v0.14.0');
  assert.equal(buildNumber('dev'), 'dev');
  assert.equal(buildNumber(undefined), '-');
});

test('an engine row says what the file states and what runs, in the words of aimux engine list', () => {
  assert.deepEqual(engineWords({ name: 'codex', on: true, type: 'codex-app-server', stated: true, running: true }), { file: 'on', running: 'yes', differs: false });
  assert.deepEqual(engineWords({ name: 'anthropic', on: false, type: 'messages', stated: true, running: true }), { file: 'off', running: 'yes', differs: true });
  assert.deepEqual(engineWords({ name: 'anthropic', on: true, type: 'messages', stated: false, running: true }), { file: 'not stated', running: 'yes', differs: false });
  // The proxy did not answer: nothing is said about running, and nothing differs.
  assert.deepEqual(engineWords({ name: 'enmaas', on: true, type: 'messages', stated: true }), { file: 'on', running: '-', differs: false });
  assert.deepEqual(engineWords({ name: 'byhand', on: false, type: 'not in the file', stated: true, running: true }), { file: '-', running: 'yes', differs: true });
});

test('the diagnosis has one line that says how many things are failing or worth a look', () => {
  const f = (level: string) => ({ id: 'x', level, detail: '' });
  assert.equal(verdictLine([f('ok'), f('ok')]), 'Nothing to fix.');
  assert.equal(verdictLine([f('warn')]), '1 thing to look at; nothing is failing.');
  assert.equal(verdictLine([f('fail'), f('fail')]), '2 things are failing.');
  assert.equal(verdictLine([f('fail'), f('warn'), f('warn')]), '1 thing is failing, 2 things to look at.');
  assert.equal(verdictLine([]), 'Nothing to fix.');
});

test('a fix that is a command is told from one that is advice', () => {
  assert.equal(isCommand('aimux upgrade model-proxy'), true);
  assert.equal(isCommand('claude auth login'), true);
  assert.equal(isCommand('codex login'), true);
  assert.equal(isCommand('in a session that stays stuck: /compact, or /model to a model with a larger window'), false);
  assert.equal(isCommand(''), false);
});

test('last activity is the age and the note, or whichever there is', () => {
  const now = Date.parse('2026-11-27T10:00:00Z');
  assert.equal(activityText({ last_activity: '2026-11-27T09:50:00Z', activity_note: 'turn' }, now), '10m ago · turn');
  assert.equal(activityText({ last_activity: '2026-11-27T09:50:00Z' }, now), '10m ago');
  assert.equal(activityText({ activity_note: '0 leases' }, now), '0 leases');
  assert.equal(activityText({}, now), '-');
});

test('the meter says what its figures leave out', () => {
  const full = { rows: [{ key: 'main', requests: 2 }], files: 2 };
  assert.deepEqual(meterNotes(full), []);
  assert.deepEqual(meterNotes({ rows: [], files: 0 }), ['No ledger has been written on this machine yet.']);
  assert.deepEqual(meterNotes({ rows: [], files: 2 }), ['No model calls passed the proxy in this time.']);
  assert.deepEqual(meterNotes({ ...full, unmatched: 1, skipped: 2, torn: 3, no_usage: 4, incomplete: true }), [
    'The ledger has lines that could not be counted, so these figures are low.',
    'Not in the table: 2 of another schema, 3 torn.',
    '1 call with no session is counted in a row of its own.',
    '4 of the calls counted carried no token figures.',
  ]);
  assert.deepEqual(meterNotes({ rows: [{ key: 'main', requests: 2, estimated: true }], files: 1 }), ['~ marks tokens that are partly estimated.']);
});

test('a tool says how long its timed calls took, and how many those are', () => {
  assert.equal(shortDuration(29), '29ms');
  assert.equal(shortDuration(3_246_000), '54.1m');
  assert.equal(shortDuration(NaN), '-');
  assert.equal(toolTime({ calls: 228, timed: 228, duration_ms: 3_246_000 }), '54.1m');
  assert.equal(toolTime({ calls: 155, timed: 153, duration_ms: 2_412_000 }), '40.2m (153 of 155)');
  assert.equal(toolTime({ calls: 7, timed: 0, duration_ms: 0 }), '-');
});

test('no findings is said, with why there may be little to find', () => {
  assert.equal(noFindings({ findings: [], files: 3 }, '7d'), 'Nothing worth a look in the last 7d.');
  assert.match(noFindings({ findings: [], files: 0 }, '7d'), /No ledger has been written/);
  assert.equal(noFindings({ findings: [], files: 1 }, 'all'), 'Nothing worth a look in everything recorded.');
});

test('the tool table says what it leaves out', () => {
  assert.deepEqual(toolNotes({ rows: [{ tool: 'Bash', calls: 1, failed: 0, timed: 0, duration_ms: 0 }], files: 2 }), []);
  assert.deepEqual(toolNotes({ rows: [], files: 0 }), ['No ledger has been written on this machine yet.']);
  assert.deepEqual(toolNotes({ rows: null, files: 2, not_returned: 1, reported: 2, incomplete: true }), [
    'No tool calls were recorded in this time.', '1 call a model asked for never came back.',
    '2 reported by a harness with no record of the call.', 'The ledger has lines that could not be counted, so these figures are low.',
  ]);
});

test('pageForKey opens a page by its key, and never while typing', () => {
  const doc: OverviewDoc = { verdict: [], level: 'ok', needs_you: [], pages: [
    { id: 'findings', key: '1', name: 'Worth a look', line: '', level: 'ok', window: 'last 7 days' },
    { id: 'engines', key: '4', name: 'Engines', line: '', level: 'ok', window: 'now' },
  ] };
  assert.equal(pageForKey(doc, '4', false), 'engines');
  assert.equal(pageForKey(doc, '9', false), null);
  assert.equal(pageForKey(doc, '4', true), null);
  assert.equal(pageForKey(null, '1', false), null);
});

test('an item offers the action named for it, or none', () => {
  const actions = [
    { id: 'service:model-proxy:older-build/upgrade', item: 'service:model-proxy:older-build', label: 'Upgrade model-proxy to this build', reversible: false, undo: 'it stays' },
    { id: 'sandboxes:dev-1/delete', item: 'sandboxes:dev-1', label: 'Delete sandbox dev-1', reversible: false, undo: 'gone' },
  ];
  assert.equal(actionFor(actions, 'sandboxes:dev-1')?.id, 'sandboxes:dev-1/delete');
  assert.equal(actionFor(actions, 'failing-tools'), null);
  assert.equal(actionFor(null, 'sandboxes:dev-1'), null);
});

test('an apply carries the preview it was shown, and an irreversible one only after its second confirmation', () => {
  const p = { text: 'would', digest: 'd'.repeat(64) };
  const once = { id: 'x/y', item: 'x', label: 'L', reversible: true };
  const twice = { id: 'x/z', item: 'x', label: 'L', reversible: false, undo: 'it stays' };
  assert.deepEqual(applyBody(once, p, false), { digest: p.digest, confirm_undo: false });
  assert.equal(applyBody(twice, p, false), null);
  assert.deepEqual(applyBody(twice, p, true), { digest: p.digest, confirm_undo: true });
});

test('a link that names the System tab opens it; anything else opens the default', () => {
  assert.equal(tabFromHash('#system', 'agents'), 'system');
  assert.equal(tabFromHash('', 'agents'), 'agents');
  assert.equal(tabFromHash('#nonsense', 'agents'), 'agents');
});

// A budget's state, in the page's levels: past its warning is warn, at its limit fail.
test('budgetLevel', () => {
  assert.equal(budgetLevel('ok'), 'ok');
  assert.equal(budgetLevel('warn'), 'warn');
  assert.equal(budgetLevel('reached'), 'fail');
  assert.equal(budgetLevel('something new'), 'ok');
});

test('a correction shows its failure type, "-" for an error without one, and "(preference)" for a preference', () => {
  assert.equal(correctionType({ kind: 'error', failure_type: 'invisible_output' }), 'invisible_output');
  assert.equal(correctionType({ kind: 'error', failure_type: null }), '-');
  assert.equal(correctionType({ kind: 'error' }), '-');
  assert.equal(correctionType({ kind: 'preference', failure_type: 'ignored' }), '(preference)');
});
