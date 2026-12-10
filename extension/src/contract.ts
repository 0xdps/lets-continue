// Shapes returned by "letscontinue api". They mirror agent/cmd/lc/apicmd.go; change both together.
// The version of these shapes is API_VERSION in compat.ts.

export interface RestoreRequest {
  id: string;
  createdAt: string;
  expiresAt: string;
  editor: "cursor" | "vscode";
  product: string;
  title: string;
  folder: string;
  nativeId: string;
  status: "queued" | "done" | "failed" | "cancelled" | "expired";
  message?: string;
  restoreId?: string;
  newNativeId?: string;
  finishedAt?: string;
}

export interface State {
  api: number;
  version: string;
  home: string;
  /** version is the lc version the background agent last ran ("" before it reports one). */
  agent: { installed: boolean; running: boolean; seenAt: string | null; version: string };
  hooks: { cursor: boolean; vscode: boolean };
  linked: boolean;
  account: { userId: string; deviceId: string; server: string; hasKey: boolean } | null;
  sync: {
    lastSyncAt: string | null;
    lastError: string;
    pendingEvents: number;
    /** Chats changed here and not uploaded yet: the ↑ count. */
    pendingChats: number;
    /** Conversations another machine has newer copies of: the ↓ count. */
    incoming: number;
    /** The first few of them. */
    incomingChats: Incoming[];
    /**
     * Items another computer saved with a newer LetsContinue. This one holds them back until it is
     * updated. Absent from helpers older than this field.
     */
    heldForUpdate?: number;
  };
  chats: { captured: number; blockedSecret: number; localOnly: number; unsupported: number };
  restores: RestoreRequest[];
}

export interface Chat {
  id: string;
  editor: "cursor" | "vscode";
  title: string;
  project: string;
  projectId: string;
  workspace: string;
  updatedAt: string | null;
  size: number;
  /** "local": only on this machine. "both": here and in the cloud. "cloud": not downloaded yet. */
  location: "local" | "both" | "cloud";
  /** Name of the machine that uploaded the cloud copy. */
  origin: string;
  originIsMe: boolean;
  supported: boolean;
  uploadState: string;
}

export interface Device {
  id: string;
  label: string;
  createdAt: string;
  lastSeenAt: string | null;
  revokedAt: string | null;
  current: boolean;
}

export interface Project {
  id: string;
  name: string;
  repo: string;
  source: "git" | "folder";
  chats: number;
  rule: "" | "exclude" | "local-only";
  pattern: string;
}

export interface Policy {
  excludeProjects: string[];
  localOnlyProjects: string[];
  excludePaths: string[];
  localOnlyPaths: string[];
  projects: Project[];
}

export interface ContinueResult {
  request: RestoreRequest;
  editorRunning: boolean;
  folder: string;
  folderReason: string;
}

export interface SyncResult {
  eventsUploaded: number;
  eventsDownloaded: number;
  chatsUploaded: number;
  chatsWaiting: number;
  chatsInCloud: number;
  tooLarge: string[];
  unreadable: number;
}

export type LinkEvent =
  | { event: "code"; url: string; userCode: string; expiresAt: string | null }
  | { event: "approved" }
  | { event: "needs_recovery_key"; error?: string }
  | { event: "linked"; userId: string; deviceId: string; server: string; alreadyLinked: boolean; recoveryKey?: string }
  | { event: "error"; error: { code: string; message: string } };

/** A conversation another machine has a copy of that this machine should take. */
export interface Incoming {
  id: string;
  /** "new": not here yet. "update": replaces this machine's older copy. "conflict": both changed, so both are kept. */
  kind: "new" | "update" | "conflict";
  editor: "cursor" | "vscode";
  title: string;
  project: string;
  /** Name of the machine it comes from. */
  from: string;
  at: string | null;
}

export interface PullResult {
  queued: (Incoming & { request: string; product: string })[];
  skipped: PullSkip[];
  /** Per editor product, whether it is running and so must restart to take its chats. */
  editorsRunning: Record<string, boolean>;
}

export interface PullSkip {
  title: string;
  reason: string;
  id?: string;
  kind?: Incoming["kind"];
  code?: string;
  folder?: string;
  product?: string;
}
