import { test } from 'node:test';
import assert from 'node:assert/strict';
import { agentAge, cardAge, formatAge } from '../utils.ts';

// An unset time (Go's zero time, as a row with no known activity sends it) is no age at all.
test('formatAge unknown', () => {
  assert.equal(formatAge(''), '?');
  assert.equal(formatAge('0001-01-01T00:00:00Z'), '?');
  assert.equal(formatAge(new Date(Date.now() - 5 * 60_000).toISOString()), '5m ago');
});

// A card's age: its last activity, else when it started (a sandbox has no last activity, only a creation time).
test('agentAge', () => {
  const tenMin = new Date(Date.now() - 10 * 60_000).toISOString();
  const twoMin = new Date(Date.now() - 2 * 60_000).toISOString();
  assert.equal(agentAge({ LastActivity: twoMin, StartTime: tenMin }), '2m ago');
  assert.equal(agentAge({ LastActivity: '0001-01-01T00:00:00Z', StartTime: tenMin }), '10m ago');
  assert.equal(agentAge({ LastActivity: '0001-01-01T00:00:00Z', StartTime: '0001-01-01T00:00:00Z' }), '?');
});

// The card's short age reads the same times: last activity, else the start, else nothing.
test('cardAge', () => {
  const now = Date.now();
  assert.equal(cardAge({ LastActivity: new Date(now - 30_000).toISOString() }, now), '30s ago');
  assert.equal(cardAge({ LastActivity: '0001-01-01T00:00:00Z', StartTime: new Date(now - 3 * 86_400_000).toISOString() }, now), '3d ago');
  assert.equal(cardAge({ LastActivity: '0001-01-01T00:00:00Z' }, now), '');
});
