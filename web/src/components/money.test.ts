import { test } from 'node:test';
import assert from 'node:assert/strict';
import { agentCost, money, totalCost } from './money.ts';

// A cost as the dashboard shows it, with ≥ when part of it was priced at the cheap end of a guess.
test('money', () => {
  assert.equal(money(3.256), '$3.26');
  assert.equal(money(3.256, true), '≥$3.26');
  assert.equal(money(undefined), '$0.00');
});

// The header's total: every agent's cost, a floor when any is.
test('totalCost', () => {
  assert.deepEqual(totalCost([]), { usd: 0, floor: false });
  assert.deepEqual(totalCost([{ EstCostUSD: 1 }, { EstCostUSD: 2.5 }]), { usd: 3.5, floor: false });
  assert.deepEqual(totalCost([{ EstCostUSD: 1 }, { EstCostUSD: 2, CostFloor: true }]), { usd: 3, floor: true });
});

// A cost nothing measured (a sandbox whose calls bypass the model proxy) is --, and makes the total a floor.
test('unknown cost', () => {
  assert.equal(money(0, false, true), '--');
  assert.deepEqual(totalCost([{ EstCostUSD: 1 }, { CostUnknown: true }]), { usd: 1, floor: true });
});

// The cost the agent list and the side panel show: -- when nothing measured it.
test('agentCost', () => {
  assert.equal(agentCost({ EstCostUSD: 2.5 }), '$2.50');
  assert.equal(agentCost({ EstCostUSD: 2.5, CostFloor: true }), '≥$2.50');
  assert.equal(agentCost({ CostUnknown: true }), '--');
});

// A group's subtotal is a floor when any agent in it is.
test('group subtotal', () => {
  assert.equal(money(...Object.values(totalCost([{ EstCostUSD: 1 }, { CostUnknown: true }])) as [number, boolean]), '≥$1.00');
});
