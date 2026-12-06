// Costs as the dashboard shows them. An agent's cost comes from the priced ledger where the ledger holds its
// session (controller.SessionSpend); CostFloor says part of it was priced at the cheap end of a guess, so the
// real cost may be higher, which ≥ says.

export function money(usd: number | undefined, floor = false): string {
  return `${floor ? '≥' : ''}$${(usd || 0).toFixed(2)}`;
}

export function totalCost(agents: { EstCostUSD?: number; CostFloor?: boolean }[]): { usd: number; floor: boolean } {
  return agents.reduce<{ usd: number; floor: boolean }>(
    (t, a) => ({ usd: t.usd + (a.EstCostUSD || 0), floor: t.floor || !!a.CostFloor }), { usd: 0, floor: false });
}
