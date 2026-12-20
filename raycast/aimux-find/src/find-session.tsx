import { Action, ActionPanel, Clipboard, Color, Icon, List, Toast, popToRoot, showToast } from "@raycast/api";
import { execFile } from "node:child_process";
import { homedir } from "node:os";
import { promisify } from "node:util";
import { useEffect, useState } from "react";
import { Item, canResume, mergeItems, parseAgents, parseSessions, resumeFromDryRun } from "./sessions";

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
    // The process, not the session: two processes can hold one session.
    await aimux("jump", String(item.pid));
    await popToRoot();
  } catch (e) {
    const msg = e instanceof Error ? e.message : String(e);
    await showToast({ title: "Could not jump to the session", message: msg.slice(0, 200), style: Toast.Style.Failure });
  }
}

async function copyResume(item: Item) {
  try {
    // aimux checks the resume first (it refuses one that would break a profile's limits) and
    // picks the provider's command and the session's folder; only its answer is copied.
    const command = resumeFromDryRun(await aimux("resume", "--dry-run", "--json", item.sessionId));
    await Clipboard.copy(command);
    await showToast({ title: "Copied the resume command", style: Toast.Style.Success });
  } catch (e) {
    const err = e as { stderr?: string; message?: string };
    const msg = (err.stderr || err.message || String(e)).trim();
    await showToast({ title: "No resume command copied", message: msg.slice(0, 200), style: Toast.Style.Failure });
  }
}

function failure(what: string, reason: unknown) {
  const msg = reason instanceof Error ? reason.message : String(reason);
  return showToast({ title: `Could not read ${what} from aimux`, message: msg.slice(0, 200), style: Toast.Style.Failure });
}

export default function Command() {
  const [items, setItems] = useState<Item[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    (async () => {
      // Each list loads on its own, so a failure in one never hides the other.
      const [agents, sessions] = await Promise.allSettled([
        aimux("agents", "--json").then(parseAgents),
        aimux("sessions", "--all", "--list", "--json", "--limit", "200").then(parseSessions),
      ]);
      if (agents.status === "rejected") await failure("running agents", agents.reason);
      if (sessions.status === "rejected") await failure("past sessions", sessions.reason);
      setItems(
        mergeItems(agents.status === "fulfilled" ? agents.value : [], sessions.status === "fulfilled" ? sessions.value : []),
      );
      setLoading(false);
    })();
  }, []);

  const running = items.filter((i) => i.running);
  const past = items.filter((i) => !i.running);

  const row = (item: Item) => (
    <List.Item
      key={item.pid ? `pid-${item.pid}` : `session-${item.sessionId}`}
      title={item.title}
      subtitle={subtitle(item)}
      icon={item.running ? { source: Icon.CircleFilled, tintColor: statusColor(item) } : Icon.Clock}
      accessories={[{ text: item.model || "default" }, { tag: item.provider }]}
      keywords={[item.project, item.cwd, item.branch ?? "", item.lastAction ?? "", item.model, item.provider, item.sessionId]}
      actions={
        <ActionPanel>
          {item.running && <Action title="Jump to Session" icon={Icon.ArrowRight} onAction={() => jump(item)} />}
          {canResume(item) && <Action title="Copy Resume Command" icon={Icon.Clipboard} onAction={() => copyResume(item)} />}
          {item.sessionId && <Action.CopyToClipboard title="Copy Session ID" content={item.sessionId} />}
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
