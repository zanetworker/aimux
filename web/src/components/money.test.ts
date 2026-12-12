import { test } from 'node:test';
import assert from 'node:assert/strict';
import { agentCost, costLabel, money, totalCost } from './money.ts';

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

// A ledger cost is counted once by the key the server sends (CostKey, the Go totals' rule): a sandbox listed twice
// is one sandbox's spend; costs without a key (a transcript's estimate) each count.
test('totalCost counts each cost key once', () => {
  assert.deepEqual(totalCost([
    { EstCostUSD: 2, CostKey: 'sandbox:box' },
    { EstCostUSD: 2, CostKey: 'sandbox:box' },
    { EstCostUSD: 1, CostKey: 'q1' },
    { EstCostUSD: 0.5 },
    { EstCostUSD: 0.5 },
  ]), { usd: 4, floor: false });
  assert.deepEqual(totalCost([{ EstCostUSD: 2, CostKey: 'sandbox:a' }, { EstCostUSD: 3, CostKey: 'sandbox:b' }]), { usd: 5, floor: false });
});

// The label beside an agent's cost: a sandbox row's ledger cost is the sandbox's total, not the shown session's.
test('costLabel', () => {
  assert.equal(costLabel({ SandboxName: 'box', CostFromLedger: true }), 'Sandbox total');
  assert.equal(costLabel({ SandboxName: 'box', CostUnknown: true }), 'Cost');
  assert.equal(costLabel({ SandboxName: 'box', SessionID: 'q1', CostFromLedger: true }), 'Cost');
  assert.equal(costLabel({ SessionID: 'q1', CostFromLedger: true }), 'Cost');
});
