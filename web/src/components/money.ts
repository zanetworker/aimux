// Costs as the dashboard shows them. An agent's cost comes from the priced ledger where the ledger holds its
// session (controller.SessionSpend); CostFloor says part of it was priced at the cheap end of a guess, so the
// real cost may be higher, which ≥ says. CostUnknown says nothing measured it (a sandbox whose calls bypass the
// model proxy): -- for the agent, and a floor for any total it is in.

export function money(usd: number | undefined, floor = false, unknown = false): string {
  if (unknown) return '--';
  return `${floor ? '≥' : ''}$${(usd || 0).toFixed(2)}`;
}

// agentCost is one agent's cost as the list and the side panel show it.
export function agentCost(a: { EstCostUSD?: number; CostFloor?: boolean; CostUnknown?: boolean }): string {
  return money(a.EstCostUSD, a.CostFloor, a.CostUnknown);
}

export function totalCost(agents: { EstCostUSD?: number; CostFloor?: boolean; CostUnknown?: boolean }[]): { usd: number; floor: boolean } {
  return agents.reduce<{ usd: number; floor: boolean }>(
    (t, a) => ({ usd: t.usd + (a.EstCostUSD || 0), floor: t.floor || !!a.CostFloor || !!a.CostUnknown }), { usd: 0, floor: false });
}
