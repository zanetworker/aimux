import { test } from 'node:test';
import assert from 'node:assert/strict';
import { money, totalCost } from './money.ts';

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
