import {
  GatewayRPCError,
  REMOTE_METHODS,
  RPC_ERROR_CODES,
  type ACPAgentInfo,
  type GenUISnapshot,
  type GatewayEvent,
  type HealthResult,
  type NotificationBadgeState,
  type PairingResult,
  type PingResult,
  type Project,
  type RPCErrorShape,
  type Session,
  type SessionMessage,
  type SessionState,
  type SteerDeliveryMode,
  type ThemeState,
  type UIActionAck,
  type UIActionEvent,
  type WorkDetail,
  type WorkItem,
} from './types';

interface RPCEnvelope<T> {
  jsonrpc: string;
  result?: T;
  error?: RPCErrorShape;
  id?: string | number | null;
}

let rpcSeq = 0;

export class GatewayClient {
  private token: string | null;

  constructor(token: string | null = null) {
    this.token = token;
  }

  setToken(token: string | null): void {
    this.token = token;
  }

  getToken(): string | null {
    return this.token;
  }

  async healthz(signal?: AbortSignal): Promise<PingResult> {
    const res = await fetch('/healthz', {
      method: 'GET',
      cache: 'no-store',
      signal,
    });
    if (!res.ok) {
      throw new Error(`Health check failed (${res.status})`);
    }
    return (await res.json()) as PingResult;
  }

  async call<T>(
    method: string,
    params?: unknown,
    options?: { skipAuth?: boolean; signal?: AbortSignal },
  ): Promise<T> {
    const id = ++rpcSeq;
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
    };
    if (!options?.skipAuth && this.token) {
      headers['Authorization'] = `Bearer ${this.token}`;
    }

    const body: Record<string, unknown> = {
      jsonrpc: '2.0',
      method,
      id,
    };
    if (params !== undefined) {
      body.params = params;
    }

    let response: Response;
    try {
      response = await fetch('/rpc', {
        method: 'POST',
        headers,
        body: JSON.stringify(body),
        cache: 'no-store',
        signal: options?.signal,
      });
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        throw err;
      }
      throw new Error('Cannot reach honeycombd gateway');
    }

    let envelope: RPCEnvelope<T>;
    try {
      envelope = (await response.json()) as RPCEnvelope<T>;
    } catch {
      if (response.status === 401) {
        throw new GatewayRPCError(
          method,
          RPC_ERROR_CODES.UNAUTHORIZED,
          'Device token rejected or expired',
        );
      }
      throw new Error(`Gateway returned HTTP ${response.status}`);
    }

    if (envelope.error) {
      throw new GatewayRPCError(
        method,
        envelope.error.code,
        envelope.error.message || 'RPC request failed',
      );
    }

    return envelope.result as T;
  }

  async pair(code: string, deviceName: string): Promise<PairingResult> {
    return this.call<PairingResult>(
      REMOTE_METHODS.PAIRING_EXCHANGE,
      {
        code: code.trim(),
        deviceName: deviceName.trim() || 'Web Companion',
      },
      { skipAuth: true },
    );
  }

  async ping(): Promise<PingResult> {
    return this.call<PingResult>(REMOTE_METHODS.PING);
  }

  async systemHealth(): Promise<HealthResult> {
    return this.call<HealthResult>(REMOTE_METHODS.SYSTEM_HEALTH);
  }

  async listProjects(): Promise<Project[]> {
    const res = await this.call<Project[] | null>(REMOTE_METHODS.PROJECT_LIST);
    return Array.isArray(res) ? res : [];
  }

  async listSessions(projectId?: string): Promise<Session[]> {
    const params = projectId ? { projectId } : {};
    const res = await this.call<Session[] | null>(
      REMOTE_METHODS.SESSION_LIST,
      params,
    );
    return Array.isArray(res) ? res : [];
  }

  async createSession(
    projectId: string,
    title?: string,
    agent?: string,
  ): Promise<Session> {
    const payload: Record<string, string> = { projectId };
    if (title && title.trim()) {
      payload.title = title.trim();
    }
    // An empty agent leaves the pick to the host, which is what a session
    // opened without a catalog answer does.
    if (agent && agent.trim()) {
      payload.agent = agent.trim();
    }
    return this.call<Session>(REMOTE_METHODS.SESSION_CREATE, payload);
  }

  async listMessages(sessionId: string, limit = 0): Promise<SessionMessage[]> {
    const res = await this.call<SessionMessage[] | null>(
      REMOTE_METHODS.SESSION_MESSAGES,
      { sessionId, limit },
    );
    return Array.isArray(res) ? res : [];
  }

  async getSessionState(sessionId: string): Promise<SessionState | null> {
    try {
      return await this.call<SessionState>(REMOTE_METHODS.SESSION_STATE, {
        sessionId,
      });
    } catch (err) {
      if (
        err instanceof GatewayRPCError &&
        (err.isRefused || err.isNotFound || err.isMethodNotFound)
      ) {
        return null;
      }
      throw err;
    }
  }

  async sendMessage(sessionId: string, text: string): Promise<SessionMessage> {
    return this.call<SessionMessage>(REMOTE_METHODS.SESSION_SEND, {
      sessionId,
      role: 'user',
      text,
    });
  }

  async steerSession(
    sessionId: string,
    text: string,
    runId?: string,
    mode?: SteerDeliveryMode,
  ): Promise<unknown> {
    const params: Record<string, string> = { sessionId, text };
    if (runId) params.runId = runId;
    if (mode) params.mode = mode;
    return this.call<unknown>(REMOTE_METHODS.SESSION_STEER, params);
  }

  async cancelSession(sessionId: string): Promise<{ ok: boolean }> {
    return this.call<{ ok: boolean }>(REMOTE_METHODS.SESSION_CANCEL, {
      sessionId,
    });
  }

  async respondPermission(
    sessionId: string,
    permissionId: string,
    choiceId: string,
  ): Promise<{ ok: boolean }> {
    return this.call<{ ok: boolean }>(
      REMOTE_METHODS.SESSION_PERMISSION_RESPOND,
      {
        sessionId,
        permissionId,
        choiceId,
      },
    );
  }

  // listAgents reads the agent catalog of the host (acp.list, in the paired
  // device allow-list). A gateway that does not serve it answers with an empty
  // catalog, so a new session simply falls back to the default agent.
  async listAgents(): Promise<ACPAgentInfo[]> {
    try {
      const res = await this.call<ACPAgentInfo[] | null>(REMOTE_METHODS.ACP_LIST);
      return Array.isArray(res) ? res : [];
    } catch (err) {
      if (
        err instanceof GatewayRPCError &&
        (err.isRefused || err.isNotFound || err.isMethodNotFound)
      ) {
        return [];
      }
      throw err;
    }
  }

  async listWork(projectId?: string, limit = 10000): Promise<WorkItem[]> {
    const params: Record<string, unknown> = { limit };
    if (projectId) params.projectId = projectId;
    const res = await this.call<WorkItem[] | null>(
      REMOTE_METHODS.WORK_LIST,
      params,
    );
    return Array.isArray(res) ? res : [];
  }

  async getWork(workId: string): Promise<WorkDetail | null> {
    try {
      return await this.call<WorkDetail>(REMOTE_METHODS.WORK_GET, { workId });
    } catch (err) {
      if (
        err instanceof GatewayRPCError &&
        (err.isNotFound || err.isMethodNotFound)
      ) {
        return null;
      }
      throw err;
    }
  }

  async getGenUISnapshot(params?: {
    projectId?: string;
    sessionId?: string;
  }): Promise<GenUISnapshot | null> {
    try {
      return await this.call<GenUISnapshot>(
        REMOTE_METHODS.GENUI_SNAPSHOT,
        params ?? {},
      );
    } catch (err) {
      if (
        err instanceof GatewayRPCError &&
        (err.isNotFound || err.isMethodNotFound || err.isRefused)
      ) {
        return null;
      }
      throw err;
    }
  }

  async dispatchGenUIAction(event: UIActionEvent): Promise<UIActionAck> {
    return this.call<UIActionAck>(REMOTE_METHODS.GENUI_DISPATCH_ACTION, event);
  }

  async getTheme(): Promise<ThemeState | null> {
    try {
      return await this.call<ThemeState>(REMOTE_METHODS.THEME_GET);
    } catch {
      return null;
    }
  }

  async getBadgeState(): Promise<NotificationBadgeState | null> {
    try {
      return await this.call<NotificationBadgeState>(
        REMOTE_METHODS.NOTIFICATIONS_BADGE_STATE,
      );
    } catch {
      return null;
    }
  }

  async listEventsHTTP(afterSeq: number): Promise<GatewayEvent[]> {
    const headers: Record<string, string> = {};
    if (this.token) {
      headers['Authorization'] = `Bearer ${this.token}`;
    }
    const res = await fetch(`/events?last_seq=${encodeURIComponent(afterSeq)}`, {
      method: 'GET',
      headers,
      cache: 'no-store',
    });
    if (res.status === 401) {
      throw new GatewayRPCError(
        'events',
        RPC_ERROR_CODES.UNAUTHORIZED,
        'Unauthorized event stream',
      );
    }
    if (!res.ok) {
      throw new Error(`Event poll failed (${res.status})`);
    }
    const data = (await res.json()) as GatewayEvent[] | null;
    return Array.isArray(data) ? data : [];
  }
}

export function isSessionBusy(state: SessionState | null | undefined): boolean {
  if (!state) return false;
  return (
    state.status === 'starting' ||
    state.status === 'running' ||
    state.status === 'awaiting_permission'
  );
}
