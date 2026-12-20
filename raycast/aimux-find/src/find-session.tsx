import { Action, ActionPanel, Color, Icon, List, Toast, popToRoot, showToast } from "@raycast/api";
import { execFile } from "node:child_process";
import { homedir } from "node:os";
import { promisify } from "node:util";
import { useEffect, useState } from "react";
import { Item, mergeItems, parseAgents, parseSessions, resumeCommand } from "./sessions";

const run = promisify(execFile);

// Raycast starts commands with a minimal PATH; add the places aimux is installed.
const env = {
  ...process.env,
  PATH: [`${homedir()}/go/bin`, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", process.env.PATH ?? ""].join(":"),
};

async function aimux(...args: string[]): Promise<string> {
  const { stdout } = await run("aimux", args, { env, timeout: 15000, maxBuffer: 32 * 1024 * 1024 });
  return stdout;
}

function statusColor(item: Item): Color {
  switch (item.status) {
    case "Active":
      return Color.Green;
    case "Waiting":
      return Color.Yellow;
    case "Error":
      return Color.Red;
    default:
      return Color.SecondaryText;
  }
}

function subtitle(item: Item): string {
  const parts = [item.project.split("/").pop() || item.project];
  if (item.branch) parts.push(item.branch);
  if (item.cost && item.cost > 0) parts.push(`$${item.cost.toFixed(2)}`);
  return parts.join("  ·  ");
}

async function jump(item: Item) {
  try {
    await aimux("jump", item.id);
    await popToRoot();
  } catch (e) {
    const msg = e instanceof Error ? e.message : String(e);
    await showToast({ title: "Could not jump to the session", message: msg.slice(0, 200), style: Toast.Style.Failure });
  }
}

export default function Command() {
  const [items, setItems] = useState<Item[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    (async () => {
      try {
        const [agents, sessions] = await Promise.all([
          aimux("agents", "--json"),
          aimux("sessions", "--all", "--list", "--json", "--limit", "200"),
        ]);
        setItems(mergeItems(parseAgents(agents), parseSessions(sessions)));
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e);
        await showToast({ title: "Could not read sessions from aimux", message: msg.slice(0, 200), style: Toast.Style.Failure });
      } finally {
        setLoading(false);
      }
    })();
  }, []);

  const running = items.filter((i) => i.running);
  const past = items.filter((i) => !i.running);

  const row = (item: Item) => (
    <List.Item
      key={`${item.id}-${item.pid ?? ""}`}
      title={item.title}
      subtitle={subtitle(item)}
      icon={item.running ? { source: Icon.CircleFilled, tintColor: statusColor(item) } : Icon.Clock}
      accessories={[{ text: item.model || "default" }, { tag: item.provider }]}
      keywords={[item.project, item.cwd, item.branch ?? "", item.lastAction ?? "", item.model, item.provider, item.id]}
      actions={
        <ActionPanel>
          {item.running && <Action title="Jump to Session" icon={Icon.ArrowRight} onAction={() => jump(item)} />}
          <Action.CopyToClipboard title="Copy Resume Command" content={resumeCommand(item)} />
          <Action.CopyToClipboard title="Copy Session ID" content={item.id} />
        </ActionPanel>
      }
    />
  );

  return (
    <List isLoading={loading} searchBarPlaceholder="Find a session by title, project, branch or model...">
      <List.Section title="Running" subtitle={String(running.length)}>
        {running.map(row)}
      </List.Section>
      <List.Section title="Recent" subtitle={String(past.length)}>
        {past.map(row)}
      </List.Section>
    </List>
  );
}
