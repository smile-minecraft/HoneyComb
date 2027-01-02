// Wire types mirroring honeycombd's remote JSON-RPC gateway and pkg/protocol.

export const RPC_ERROR_CODES = {
  PARSE_ERROR: -32700,
  INVALID_REQUEST: -32600,
  METHOD_NOT_FOUND: -32601,
  INVALID_PARAMS: -32602,
  INTERNAL_ERROR: -32603,
  UNAUTHORIZED: -32001,
  NOT_FOUND: -32004,
  REFUSED: -32010,
} as const;

export const REMOTE_METHODS = {
  PING: 'gateway.ping',
  PAIRING_EXCHANGE: 'pairing.exchange',
  SYSTEM_HEALTH: 'system.health',
  SYSTEM_CAPABILITIES: 'system.capabilities',
  PROJECT_LIST: 'project.list',
  WORK_LIST: 'work.list',
  WORK_GET: 'work.get',
  SESSION_LIST: 'session.list',
  SESSION_CREATE: 'session.create',
  SESSION_MESSAGES: 'session.messages',
  SESSION_STATE: 'session.state',
  SESSION_SEND: 'session.send',
  SESSION_STEER: 'session.steer',
  SESSION_CANCEL: 'session.cancel',
  SESSION_PERMISSION_RESPOND: 'session.permission.respond',
  GENUI_SNAPSHOT: 'genui.snapshot',
  GENUI_DISPATCH_ACTION: 'genui.dispatchAction',
  NOTIFICATIONS_LIST: 'notifications.list',
  NOTIFICATIONS_BADGE_STATE: 'notifications.badge_state',
  NOTIFICATIONS_MARK_READ: 'notifications.mark_read',
  THEME_GET: 'theme.get',
} as const;

export interface RPCErrorShape {
  code: number;
  message: string;
}

export class GatewayRPCError extends Error {
  readonly code: number;
  readonly method: string;

  constructor(method: string, code: number, message: string) {
    super(message);
    this.name = 'GatewayRPCError';
    this.method = method;
    this.code = code;
  }

  get isUnauthorized(): boolean {
    return this.code === RPC_ERROR_CODES.UNAUTHORIZED;
  }

  get isMethodNotFound(): boolean {
    return this.code === RPC_ERROR_CODES.METHOD_NOT_FOUND;
  }

  get isNotFound(): boolean {
    return this.code === RPC_ERROR_CODES.NOT_FOUND;
  }

  get isRefused(): boolean {
    return this.code === RPC_ERROR_CODES.REFUSED;
  }
}

export interface PingResult {
  ok: boolean;
  bootId?: string;
}

export interface HealthResult {
  status: string;
  ok: boolean;
  protocolVersion?: string;
  rpcVersion?: string;
  version?: string;
  uptimeSeconds?: number;
  startedAt?: string;
  listenAddr?: string;
  bootId?: string;
  managed?: boolean;
}

export interface PairingResult {
  token: string;
  deviceId: string;
  deviceName: string;
}

export interface StoredDeviceAuth {
  token: string;
  deviceId: string;
  deviceName: string;
  pairedAt: string;
}

export interface Project {
  id: string;
  domainId?: string;
  rootPath?: string;
  name: string;
  createdAt?: string;
  updatedAt?: string;
}

export type WorkStatus =
  | 'open'
  | 'in_progress'
  | 'review'
  | 'blocked'
  | 'done'
  | 'cancelled'
  | string;

export interface WorkItem {
  workId: string;
  projectId: string;
  kind?: string;
  workType?: string;
  title: string;
  status: WorkStatus;
  owner?: string;
  workerSessionId?: string;
  priority?: string;
  parentId?: string;
  objective?: string;
  acceptance?: string[];
  scopePaths?: string[];
  risk?: string;
  worktreePath?: string;
  branchName?: string;
  dependsOn?: string[];
  version?: number;
  createdAt?: string;
  updatedAt?: string;
}

export interface WorkDetail {
  work?: WorkItem;
  edges?: Array<{
    fromId?: string;
    toId?: string;
    relation?: string;
  }>;
  // Some daemons return the WorkItem fields at top-level or nested under `work`.
  workId?: string;
  projectId?: string;
  title?: string;
  status?: WorkStatus;
  priority?: string;
  owner?: string;
  objective?: string;
  acceptance?: string[];
  scopePaths?: string[];
  risk?: string;
  branchName?: string;
  dependsOn?: string[];
  createdAt?: string;
  updatedAt?: string;
}

export interface Session {
  id: string;
  projectId: string;
  title: string;
  tier?: string;
  running: boolean;
  kind?: string;
  botId?: string;
  agent?: string;
  account?: string;
  parentId?: string;
  messageCount: number;
  createdAt?: string;
  updatedAt?: string;
}

export interface SessionAttachment {
  id: string;
  name?: string;
  mimeType: string;
  bytes: number;
  width?: number;
  height?: number;
}

export interface SessionMessage {
  id: string;
  sessionId: string;
  role: 'user' | 'agent' | 'system' | 'bot' | string;
  author: string;
  text: string;
  attachments?: SessionAttachment[];
  createdAt: string;
}

export interface SessionPermissionChoice {
  id: string;
  name: string;
  kind?: string;
}

export interface SessionPermission {
  id: string;
  title: string;
  detail?: string;
  choices: SessionPermissionChoice[];
}

export type SessionAgentStatus =
  | 'idle'
  | 'starting'
  | 'running'
  | 'awaiting_permission'
  | 'failed'
  | string;

export interface TurnWorkGroup {
  id?: string;
  summary?: string;
  status?: string;
}

export interface SessionState {
  sessionId: string;
  agent?: string;
  agentName?: string;
  status: SessionAgentStatus;
  error?: string;
  turn?: TurnWorkGroup;
  draft?: string;
  permissions?: SessionPermission[];
}

export interface UIResolvedAction {
  actionId: string;
  target: 'agent_reply' | 'approval_decision' | 'ui_navigate' | string;
  label?: string;
  requiresConfirmation?: boolean;
}

export interface DeclarativeUINode {
  id?: string;
  type: string;
  text?: string;
  actionId?: string;
  props?: Record<string, unknown>;
  children?: DeclarativeUINode[];
}

export interface UIArtifact {
  id: string;
  surfaceKind: string;
  projectId: string;
  sessionId: string;
  turnId?: string;
  workId?: string;
  ownerActor: string;
  ownerTier: string;
  title: string;
  revision: number;
  tree: DeclarativeUINode;
  resolvedActions?: UIResolvedAction[];
  ttlSeconds?: number;
  createdAt: string;
  updatedAt: string;
}

export interface GenUISnapshot {
  bootId?: string;
  lastSeq?: number;
  artifacts?: UIArtifact[];
}

export interface UIActionEvent {
  requestId: string;
  artifactId: string;
  artifactVersion: number;
  nodeId: string;
  actionId: string;
  target: 'agent_reply' | 'approval_decision' | 'ui_navigate';
  values?: Record<string, string>;
  actor: string;
  timestamp: string;
}

export type UIActionAckStatus =
  | 'delivered'
  | 'queued'
  | 'already_resolved'
  | 'denied'
  | 'session_inactive'
  | 'error';

export interface UIActionAck {
  requestId: string;
  status: UIActionAckStatus | string;
  message?: string;
  updatedRevision?: number;
}

export interface GatewayEvent<T = unknown> {
  seq: number;
  bootId?: string;
  type: string;
  payload?: T;
  timestamp: string;
}

export interface ThemeState {
  id: string;
  available?: string[];
}

export interface NotificationBadgeState {
  totalUnread?: number;
  unreadCount?: number;
}

export type ConnectionState =
  | 'unpaired'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'unauthorized';
