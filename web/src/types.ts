export interface Agent {
  PID: number;
  SessionID: string;
  Name: string;
  ProviderName: string;
  SessionFile: string;
  Model: string;
  WorkingDir: string;
  Status: number; // 0=Active, 1=Idle, 2=WaitingPermission, 3=Error, 4=Unknown
  Profile?: string; // the profile the session was started from (aimux spawn --profile), when it was
  ProfileNote?: string; // what that profile means, in one line
  Launcher?: string; // what of aimux started the session ("spawn"); absent when it was started by hand
  Activity?: string; // the server's session state: working, needs_you, idle, gone (stateLabel prints it)
  GitBranch: string;
  CPUPercent: number;
  MemoryMB: number;
  TokensIn: number;
  TokensOut: number;
  EstCostUSD: number;
  CostFromLedger?: boolean; // EstCostUSD is the priced ledger's, not the transcript's estimate
  CostKey?: string; // a total counts each non-empty key once: the session, or sandbox:<name> (controller.TotalCost)
  CostUnknown?: boolean;    // nothing measured its spend (a sandbox whose calls bypass the model proxy): shown as --
  CostFloor?: boolean;      // part of it was priced at the cheap end of a guess: the real cost may be higher
  LastActivity: string;
  StartTime?: string;       // when the agent started; a discovered sandbox's creation time
  LastAction: string;
  TMuxSession: string;
  TeamName: string;
  TaskSubject: string;
  Title: string;
  Location?: string;     // "local", "remote", "k8s"
  SandboxName?: string;  // OpenShell sandbox name (remote only)
  PermissionMode?: string;
  Starred?: boolean;
}

export interface ToolSpan {
  name: string;
  snippet: string;
  success: boolean;
  errorMsg: string;
  filePath?: string;
  oldString?: string;
  newString?: string;
  command?: string;
  description?: string;
  content?: string;
  pattern?: string;
  searchPath?: string;
  prompt?: string;
}

export interface Turn {
  number: number;
  timestamp: string;
  userText: string;
  outputText: string;
  actions: ToolSpan[];
  tokensIn: number;
  tokensOut: number;
  costUSD: number;
  model: string;
}

export interface Annotation {
  turn: number;
  label: string;
  note: string;
  timestamp: string;
}
