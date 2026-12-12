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

type Costed = { EstCostUSD?: number; CostFloor?: boolean; CostUnknown?: boolean; CostKey?: string };

// totalCost sums the agents' costs, counting each CostKey once: the server keys a ledger-priced cost by its session,
// or by its sandbox for a sandbox row (controller.TotalCost's rule), so a sandbox listed twice counts once. A cost
// without a key (a transcript's estimate) always counts.
export function totalCost(agents: Costed[]): { usd: number; floor: boolean } {
  const counted = new Set<string>();
  return agents.reduce<{ usd: number; floor: boolean }>((t, a) => {
    if (a.CostKey) {
      if (counted.has(a.CostKey)) return t;
      counted.add(a.CostKey);
    }
    return { usd: t.usd + (a.EstCostUSD || 0), floor: t.floor || !!a.CostFloor || !!a.CostUnknown };
  }, { usd: 0, floor: false });
}

// costLabel names the figure beside an agent's cost: a sandbox row's ledger cost (agent.Agent.SandboxTotal) is every
// session recorded in the sandbox, not the one session its trace shows.
export function costLabel(a: { SandboxName?: string; SessionID?: string; CostFromLedger?: boolean }): string {
  return a.SandboxName && !a.SessionID && a.CostFromLedger ? 'Sandbox total' : 'Cost';
}
