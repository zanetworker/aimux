// Run: node --test web/src/components/*.test.ts (Node 22 strips the types).
import test from 'node:test';
import assert from 'node:assert/strict';
import { barStyle, failed, failureText, fewCallsLine, spanDetail, reasonedText, unavailableNote, noRecordNote, turnAt, shownAgents, spanName, spanTook, stepTurn, took, toolTimeText, windowTitle } from './timeline.ts';
import type { Sums, TimelineWindow } from './timeline.ts';

const sums = (over: Partial<Sums>): Sums => ({
  model_calls: 0, model_failed: 0, reasoned: 0, not_reasoned: 0, reasoned_unknown: 0,
  input_tokens: 0, cached_input_tokens: 0, output_tokens: 0, tool_calls: 0, tool_failed: 0, tool_timed: 0, tool_ms: 0, ...over,
});

test('a duration is said in the largest unit that fits', () => {
  assert.equal(took(29), '29ms');
  assert.equal(took(4212), '4.2s');
  assert.equal(took(120_000), '2.0m');
  assert.equal(took(5_400_000), '1.5h');
  assert.equal(took(NaN), '?');
  assert.equal(took(-5), '?');
});

test('a span says how long it ran, and nothing it was not told', () => {
  assert.equal(spanTook({ start: '2026-11-28T09:00:00Z', end: '2026-11-28T09:00:04.200Z', timed: true }), '4.2s');
  assert.equal(spanTook({ start: '2026-11-28T09:00:07Z', end: '2026-11-28T09:00:07Z', timed: false }), '?');
});

test('a row is named after its model or its tool', () => {
  assert.equal(spanName({ kind: 'model_call', name: 'claude-sonnet-5-5', reasoned: true }), 'claude-sonnet-5-5 · reasoned');
  assert.equal(spanName({ kind: 'model_call', name: 'codex:gpt-6.2-sol' }), 'codex:gpt-6.2-sol');
  assert.equal(spanName({ kind: 'model_call', name: '', reasoned: false }), '(model not named)');
  assert.equal(spanName({ kind: 'tool_call', name: 'list_sessions', server: 'aimux' }), 'aimux: list_sessions');
  assert.equal(spanName({ kind: 'tool_call', name: 'Bash' }), 'Bash');
  assert.equal(spanName({ kind: 'tool_call', name: '' }), '(tool not named)');
  assert.equal(failed({ outcome: 'error' }), true);
  assert.equal(failed({ outcome: 'ok' }), false);
  assert.equal(failed({}), false);
});

test("a bar is the server's fractions as percentages, kept inside the axis", () => {
  assert.deepEqual(barStyle({ left: 0.25, width: 0.5, timed: true }), { left: '25.000%', width: '50.000%', minWidth: '2px' });
  // Too short to see is still drawn; one that would run past the edge is cut at it.
  assert.deepEqual(barStyle({ left: 0.5, width: 0.00001, timed: true }), { left: '50.000%', width: '0.001%', minWidth: '2px' });
  assert.deepEqual(barStyle({ left: 0.9, width: 0.5, timed: true }), { left: '90.000%', width: '10.000%', minWidth: '2px' });
  assert.deepEqual(barStyle({ left: -1, width: 2, timed: true }), { left: '0.000%', width: '100.000%', minWidth: '2px' });
  // Not timed: a mark, never a stretch.
  assert.deepEqual(barStyle({ left: 0.7, width: 0, timed: false }), { left: '70.000%', width: '0%', minWidth: '4px' });
});

test('an agent says how many answers reasoned and how long its tools took, or that it is not known', () => {
  assert.equal(reasonedText(sums({ model_calls: 8, reasoned: 3, not_reasoned: 3, reasoned_unknown: 2 })), '3 of 6');
  assert.equal(reasonedText(sums({ model_calls: 4, reasoned_unknown: 4 })), 'not known');
  assert.equal(reasonedText(sums({})), '-');
  assert.equal(toolTimeText(sums({ tool_calls: 7, tool_timed: 7, tool_ms: 4200 })), '4.2s');
  assert.equal(toolTimeText(sums({ tool_calls: 38, tool_timed: 36, tool_ms: 504000 })), '8.4m (36 of 38)');
  assert.equal(toolTimeText(sums({ tool_calls: 2 })), 'not known');
  assert.equal(toolTimeText(sums({})), '-');
});

const win = (over: Partial<TimelineWindow>): TimelineWindow => ({
  turn: '2', index: 2, of: 3, latest: false, start: '2026-11-28T09:00:00Z', end: '2026-11-28T09:00:16Z',
  spans: [{ id: 'm', kind: 'model_call', agent: 'root', depth: 0, name: 'm', start: '', end: '', timed: true, left: 0, width: 1 }], ...over,
});

test('the window is titled by its turn and its length', () => {
  assert.equal(windowTitle(win({})), 'Turn 2 of 3 · 16.0s');
  assert.equal(windowTitle(win({ turn: '', index: 0 })), 'Whole session · 16.0s');
  assert.equal(windowTitle(win({ spans: [] })), 'Turn 2 of 3');
});

test('stepping moves one turn, stays inside, and follows again on the last', () => {
  const turns = ['1', '2', '10'].map(turn => ({ turn, start: '', end: '', spans: 1 }));
  assert.equal(stepTurn({ turns, window: win({ index: 2 }) }, -1), '1');
  assert.equal(stepTurn({ turns, window: win({ index: 1 }) }, -1), '1');
  assert.equal(stepTurn({ turns, window: win({ index: 2 }) }, 1), 'latest');
  assert.equal(stepTurn({ turns, window: win({ index: 3 }) }, 1), 'latest');
  assert.equal(stepTurn({ turns, window: win({ index: 3 }) }, -1), '2');
  // From the whole session, a step back lands on the turn before the last.
  assert.equal(stepTurn({ turns, window: win({ turn: '', index: 0 }) }, -1), '2');
  assert.equal(stepTurn({ turns: [], window: win({}) }, -1), 'latest');
});

test('the agents table stays short', () => {
  assert.equal(shownAgents(1), 1);
  assert.equal(shownAgents(7), 7);
  assert.equal(shownAgents(8), 6);
  assert.equal(shownAgents(40), 6);
});

test('a row the Timeline cannot open says why, as the TUI says it (controller.TimelineUnavailable)', () => {
  assert.equal(unavailableNote('0fd19e22-3d75-4a7e-9c1f-111111111111', ''), '');
  assert.equal(unavailableNote('0fd19e22-3d75-4a7e-9c1f-111111111111', 'eng-coding'), '');
  assert.match(unavailableNote('', 'eng-coding'), /sandbox eng-coding, whose model calls do not go through the model proxy yet/);
  assert.match(unavailableNote('', ''), /no session id yet/);
});

test('a session the ledger has no record of names its sandbox (controller.TimelineNoRecord)', () => {
  assert.equal(noRecordNote(''), 'The ledger has no record of this session: its calls did not go through the model proxy.');
  assert.match(noRecordNote('eng-coding'), /sandbox eng-coding/);
});

test('a moment opens the turn the TUI opens: the last one that started at or before it (controller.TurnAt)', () => {
  const turns = [
    { timestamp: '2026-12-05T10:00:00Z' },
    { timestamp: '' }, // a turn with no time is never chosen
    { timestamp: '2026-12-05T10:05:00Z' },
    { timestamp: '2026-12-05T10:09:00Z' },
  ];
  assert.equal(turnAt(turns, '2026-12-05T10:06:30Z'), 2);
  assert.equal(turnAt(turns, '2026-12-05T10:05:00Z'), 2);
  assert.equal(turnAt(turns, '2026-12-05T12:00:00Z'), 3);
  assert.equal(turnAt(turns, '2026-12-05T09:00:00Z'), 0); // before every turn: the first, as the TUI does
  assert.equal(turnAt([], '2026-12-05T10:00:00Z'), -1);
});

test('a turn the server sent with the zero time is untimed, never chosen', () => {
  const turns = [{ timestamp: '2026-12-05T10:00:00Z' }, { timestamp: '0001-01-01T00:00:00Z' }];
  assert.equal(turnAt(turns, '2026-12-05T10:30:00Z'), 0);
});

// A failed call says why, the way the TUI does: the reason the controller wrote, else the tool's class of
// failure, else the raw outcome.
test('failureText', () => {
  assert.equal(failureText({ outcome: 'upstream_error', reason: '429 rate limited (short-term limit)' }), '429 rate limited (short-term limit)');
  assert.equal(failureText({ outcome: 'error', error_type: 'ShellError' }), 'ShellError');
  assert.equal(failureText({ outcome: 'upstream_error' }), 'upstream_error');
  assert.equal(failureText({ outcome: 'ok' }), '');
});

// A model that did not answer is named by what was asked for.
test('spanName uses the model asked for when none answered', () => {
  assert.equal(spanName({ kind: 'model_call', name: '', asked: 'claude-opus-5-5' }), 'claude-opus-5-5');
});

test('spanDetail', () => {
  assert.deepEqual(spanDetail({ engine: 'anthropic', name: '', asked: 'claude-opus-5-5', reason: '429 rate limited', ttfb_ms: 163, request_id: 'req_1' }),
    ['anthropic', '429 rate limited', 'first byte 163ms', 'req_1']);
  // The model asked for is named only when another one answered.
  assert.deepEqual(spanDetail({ engine: 'codex', name: 'codex:gpt-6.2-sol', asked: 'claude-sonnet-5-5' }), ['codex', 'asked for claude-sonnet-5-5']);
  assert.deepEqual(spanDetail({ name: 'Bash' }), []);
  // A slow upload sits beside the first byte, so the two can be told apart.
  assert.deepEqual(spanDetail({ engine: 'anthropic', name: 'claude-opus-5-5', ttfb_ms: 31000, request: 'request 50.1 MB, 178 images, uploaded in 27.4s' }),
    ['anthropic', 'first byte 31.0s', 'request 50.1 MB, 178 images, uploaded in 27.4s']);
});

// One or two bars tell nothing alone: a line says what the session is.
test('fewCallsLine', () => {
  const bad = { kind: 'model_call', outcome: 'upstream_error', reason: '429 rate limited (short-term limit)' };
  const good = { kind: 'model_call', outcome: 'ok' };
  assert.equal(fewCallsLine([bad], 1), '1 model call, failed: 429 rate limited (short-term limit)');
  assert.equal(fewCallsLine([good, { kind: 'tool_call', outcome: 'ok' }, bad], 2), '2 model calls; the last, failed: 429 rate limited (short-term limit)');
  assert.equal(fewCallsLine([good], 1), '1 model call, answered');
  assert.equal(fewCallsLine([good, good, good], 3), '');
  assert.equal(fewCallsLine([], 0), '');
});
