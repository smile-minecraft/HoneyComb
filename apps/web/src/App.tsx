import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ChatView } from './components/ChatView';
import { ConnectionPanel } from './components/ConnectionPanel';
import {
  IconChat,
  IconClose,
  IconFolder,
  IconHoneycomb,
  IconKanban,
  IconLink,
  IconMenu,
  IconMoon,
  IconPlus,
  IconSun,
} from './components/Icons';
import { KanbanView } from './components/KanbanView';
import { PairingScreen } from './components/PairingScreen';
import { clearDeviceAuth, loadDeviceAuth, saveDeviceAuth } from './lib/auth';
import { GatewayEventStream } from './lib/events';
import { GatewayClient, isSessionBusy } from './lib/gateway';
import { applyTheme, loadStoredTheme, type ThemeId } from './lib/theme';
import {
  GatewayRPCError,
  type ACPAgentInfo,
  type ConnectionState,
  type GatewayEvent,
  type HealthResult,
  type PairingResult,
  type Project,
  type Session,
  type SessionMessage,
  type SessionState,
  type SteerDeliveryMode,
  type StoredDeviceAuth,
  type UIArtifact,
  type UIResolvedAction,
  type WorkItem,
} from './lib/types';

type ActiveTab = 'chat' | 'board' | 'connection';

function randomRequestId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `req_${crypto.randomUUID()}`;
  }
  return `req_${Date.now()}_${Math.random().toString(36).slice(2, 10)}`;
}

export function App() {
  const [theme, setTheme] = useState<ThemeId>(() => {
    const initial = loadStoredTheme();
    applyTheme(initial);
    return initial;
  });
  const [auth, setAuth] = useState<StoredDeviceAuth | null>(() => loadDeviceAuth());
  const [authNotice, setAuthNotice] = useState<string | null>(null);
  const [connectionState, setConnectionState] = useState<ConnectionState>(() =>
    loadDeviceAuth() ? 'connecting' : 'unpaired',
  );
  const [activeTab, setActiveTab] = useState<ActiveTab>('chat');
  const [drawerOpen, setDrawerOpen] = useState(false);

  const [health, setHealth] = useState<HealthResult | null>(null);
  const [projects, setProjects] = useState<Project[]>([]);
  const [activeProjectId, setActiveProjectId] = useState<string | null>(null);
  const [sessions, setSessions] = useState<Session[]>([]);
  const [activeSessionId, setActiveSessionId] = useState<string | null>(null);

  const [messagesBySession, setMessagesBySession] = useState<
    Record<string, SessionMessage[]>
  >({});
  const [loadingMessages, setLoadingMessages] = useState(false);
  const [sessionState, setSessionState] = useState<SessionState | null>(null);
  const [artifacts, setArtifacts] = useState<UIArtifact[]>([]);
  const [draftsBySession, setDraftsBySession] = useState<Record<string, string>>(
    {},
  );

  const [workItems, setWorkItems] = useState<WorkItem[]>([]);
  const [loadingWork, setLoadingWork] = useState(false);
  const [workError, setWorkError] = useState<string | null>(null);

  const [newSessionOpen, setNewSessionOpen] = useState(false);
  const [newSessionTitle, setNewSessionTitle] = useState('');
  const [newSessionProjectId, setNewSessionProjectId] = useState('');
  const [newSessionAgent, setNewSessionAgent] = useState('');
  const [agents, setAgents] = useState<ACPAgentInfo[]>([]);
  const [creatingSession, setCreatingSession] = useState(false);
  const [createSessionError, setCreateSessionError] = useState<string | null>(
    null,
  );

  const gateway = useMemo(() => new GatewayClient(auth?.token ?? null), [auth?.token]);
  const streamRef = useRef<GatewayEventStream | null>(null);
  const activeSessionIdRef = useRef<string | null>(activeSessionId);
  activeSessionIdRef.current = activeSessionId;
  const activeProjectIdRef = useRef<string | null>(activeProjectId);
  activeProjectIdRef.current = activeProjectId;

  // Coalesce bursty incoming session.message events via requestAnimationFrame.
  const queuedMessagesRef = useRef<SessionMessage[]>([]);
  const msgFlushRafRef = useRef<number | null>(null);
  const stateRefreshRafRef = useRef<number | null>(null);
  const stateRequestGenRef = useRef(0);
  const stateFetchInFlightRef = useRef(false);
  const stateFetchPendingSessionRef = useRef<string | null>(null);

  const handleSelectTheme = useCallback((next: ThemeId) => {
    setTheme(next);
    applyTheme(next);
  }, []);

  const handleToggleTheme = useCallback(() => {
    setTheme((prev) => {
      const next: ThemeId =
        prev === 'midnight-plum-dark'
          ? 'daylight-honeycomb'
          : 'midnight-plum-dark';
      applyTheme(next);
      return next;
    });
  }, []);

  const handleUnauthorized = useCallback((message?: string) => {
    clearDeviceAuth();
    setAuth(null);
    setConnectionState('unpaired');
    setAuthNotice(
      message || 'Device authorization expired or was revoked. Pair again to continue.',
    );
  }, []);

  const handleRPCError = useCallback(
    (err: unknown) => {
      if (err instanceof GatewayRPCError && err.isUnauthorized) {
        handleUnauthorized(err.message);
        return true;
      }
      return false;
    },
    [handleUnauthorized],
  );

  const refreshProjectsAndSessions = useCallback(async () => {
    if (!auth) return;
    try {
      const [healthRes, projectList, sessionList] = await Promise.all([
        gateway.systemHealth().catch(() => null),
        gateway.listProjects(),
        gateway.listSessions(),
      ]);
      if (healthRes) {
        setHealth(healthRes);
        streamRef.current?.observeBootId(healthRes.bootId);
      }
      setProjects(projectList);
      setSessions(sessionList);
      setActiveSessionId((prev) => {
        if (prev && sessionList.some((s) => s.id === prev)) return prev;
        return sessionList[0]?.id ?? null;
      });
    } catch (err) {
      handleRPCError(err);
    }
  }, [auth, gateway, handleRPCError]);

  const refreshWork = useCallback(async () => {
    if (!auth) return;
    setLoadingWork(true);
    setWorkError(null);
    try {
      const list = await gateway.listWork(
        activeProjectIdRef.current ?? undefined,
      );
      setWorkItems(list);
    } catch (err) {
      if (!handleRPCError(err)) {
        setWorkError(
          err instanceof Error ? err.message : 'Unable to load task board',
        );
      }
    } finally {
      setLoadingWork(false);
    }
  }, [auth, gateway, handleRPCError]);

  const refreshArtifacts = useCallback(
    async (sessionId?: string | null) => {
      if (!auth) return;
      try {
        const snap = await gateway.getGenUISnapshot(
          sessionId ? { sessionId } : {},
        );
        setArtifacts(snap?.artifacts ?? []);
      } catch (err) {
        handleRPCError(err);
      }
    },
    [auth, gateway, handleRPCError],
  );

  // The agent catalog of the host (acp.list). A gateway that serves no catalog
  // leaves the picker empty and a session falls back to the host default.
  const refreshAgents = useCallback(async () => {
    if (!auth) return;
    try {
      const list = await gateway.listAgents();
      setAgents(list.filter((agent) => agent.installed !== false));
    } catch (err) {
      if (!handleRPCError(err)) {
        setAgents([]);
      }
    }
  }, [auth, gateway, handleRPCError]);

  const refreshActiveSessionData = useCallback(
    async (sessionId: string) => {
      if (!auth) return;
      const stateGen = ++stateRequestGenRef.current;
      setLoadingMessages(true);
      try {
        const [msgs, state, snap] = await Promise.all([
          gateway.listMessages(sessionId),
          gateway.getSessionState(sessionId),
          gateway.getGenUISnapshot({ sessionId }),
        ]);
        if (activeSessionIdRef.current !== sessionId) return;
        setMessagesBySession((prev) => ({ ...prev, [sessionId]: msgs }));
        if (stateRequestGenRef.current === stateGen) {
          setSessionState(state);
        }
        setArtifacts(snap?.artifacts ?? []);
      } catch (err) {
        handleRPCError(err);
      } finally {
        if (activeSessionIdRef.current === sessionId) {
          setLoadingMessages(false);
        }
      }
    },
    [auth, gateway, handleRPCError],
  );

  const flushQueuedMessages = useCallback(() => {
    msgFlushRafRef.current = null;
    const batch = queuedMessagesRef.current;
    if (batch.length === 0) return;
    queuedMessagesRef.current = [];
    setMessagesBySession((prev) => {
      const next = { ...prev };
      for (const msg of batch) {
        const list = next[msg.sessionId] ?? [];
        if (list.some((m) => m.id === msg.id)) continue;
        next[msg.sessionId] = [...list, msg];
      }
      return next;
    });
  }, []);

  const enqueueIncomingMessage = useCallback(
    (msg: SessionMessage) => {
      queuedMessagesRef.current.push(msg);
      if (msgFlushRafRef.current === null) {
        msgFlushRafRef.current = window.requestAnimationFrame(flushQueuedMessages);
      }
    },
    [flushQueuedMessages],
  );

  const scheduleSessionStateRefresh = useCallback(
    (sessionId: string) => {
      if (stateFetchInFlightRef.current) {
        stateFetchPendingSessionRef.current = sessionId;
        return;
      }
      if (stateRefreshRafRef.current !== null) return;
      stateRefreshRafRef.current = window.requestAnimationFrame(() => {
        stateRefreshRafRef.current = null;
        if (activeSessionIdRef.current !== sessionId) return;
        stateFetchInFlightRef.current = true;
        const gen = ++stateRequestGenRef.current;
        void gateway
          .getSessionState(sessionId)
          .then((state) => {
            if (
              activeSessionIdRef.current === sessionId &&
              stateRequestGenRef.current === gen
            ) {
              setSessionState(state);
            }
          })
          .catch(() => {
            // Keep last known state on transient poll failure.
          })
          .finally(() => {
            stateFetchInFlightRef.current = false;
            const pendingSession = stateFetchPendingSessionRef.current;
            stateFetchPendingSessionRef.current = null;
            if (pendingSession && pendingSession === activeSessionIdRef.current) {
              scheduleSessionStateRefresh(pendingSession);
            }
          });
      });
    },
    [gateway],
  );

  const handleGatewayEvent = useCallback(
    (ev: GatewayEvent) => {
      switch (ev.type) {
        case 'session.message': {
          const msg = ev.payload as SessionMessage | undefined;
          if (msg && msg.id && msg.sessionId) {
            enqueueIncomingMessage(msg);
          }
          break;
        }
        case 'session.state':
        case 'session.updated': {
          const p = ev.payload as { sessionId?: string } | undefined;
          if (p?.sessionId && p.sessionId === activeSessionIdRef.current) {
            scheduleSessionStateRefresh(p.sessionId);
          }
          break;
        }
        case 'session.created':
        case 'session.renamed':
        case 'session.deleted':
        case 'project.registered':
          void refreshProjectsAndSessions();
          break;
        case 'work.changed':
        case 'work.updated':
          void refreshWork();
          break;
        case 'genui.artifact.upserted':
        case 'genui.artifact.patched':
        case 'genui.artifact.closed':
        case 'genui.action.resolved':
          void refreshArtifacts(activeSessionIdRef.current);
          break;
        default:
          break;
      }
    },
    [
      enqueueIncomingMessage,
      refreshArtifacts,
      refreshProjectsAndSessions,
      refreshWork,
      scheduleSessionStateRefresh,
    ],
  );

  // Initial load + WebSocket subscription when authenticated.
  useEffect(() => {
    if (!auth) {
      streamRef.current?.stop();
      streamRef.current = null;
      return;
    }

    void refreshProjectsAndSessions();
    void refreshWork();

    const stream = new GatewayEventStream(auth.token, {
      onEvent: handleGatewayEvent,
      onStateChange: setConnectionState,
      onCursorReset: () => {
        void refreshProjectsAndSessions();
        void refreshWork();
        if (activeSessionIdRef.current) {
          void refreshActiveSessionData(activeSessionIdRef.current);
        }
      },
      onUnauthorized: () => {
        handleUnauthorized('Device token was revoked or is no longer valid.');
      },
      probeBootId: async () => {
        try {
          const h = await gateway.systemHealth();
          if (h?.bootId) return h.bootId;
        } catch {
          // Fall back to HTTP event log bootId probe.
        }
        try {
          const events = await gateway.listEventsHTTP(0);
          return events.find((e) => Boolean(e.bootId))?.bootId ?? null;
        } catch {
          return null;
        }
      },
    });
    streamRef.current = stream;
    stream.start();

    return () => {
      stream.stop();
      if (streamRef.current === stream) {
        streamRef.current = null;
      }
      if (msgFlushRafRef.current !== null) {
        window.cancelAnimationFrame(msgFlushRafRef.current);
        msgFlushRafRef.current = null;
      }
      if (stateRefreshRafRef.current !== null) {
        window.cancelAnimationFrame(stateRefreshRafRef.current);
        stateRefreshRafRef.current = null;
      }
    };
  }, [
    auth,
    handleGatewayEvent,
    handleUnauthorized,
    refreshActiveSessionData,
    refreshProjectsAndSessions,
    refreshWork,
  ]);

  // Refresh work list when project filter changes.
  useEffect(() => {
    if (!auth) return;
    void refreshWork();
  }, [auth, activeProjectId, refreshWork]);

  // Load messages and live state when switching active session.
  useEffect(() => {
    stateRequestGenRef.current += 1;
    stateFetchPendingSessionRef.current = null;
    setSessionState(null);
    setArtifacts([]);
    if (!auth || !activeSessionId) {
      return;
    }
    void refreshActiveSessionData(activeSessionId);
  }, [auth, activeSessionId, refreshActiveSessionData]);

  function handlePaired(result: PairingResult) {
    const stored: StoredDeviceAuth = {
      token: result.token,
      deviceId: result.deviceId,
      deviceName: result.deviceName || 'Web Companion',
      pairedAt: new Date().toISOString(),
    };
    saveDeviceAuth(stored);
    setAuthNotice(null);
    setAuth(stored);
  }

  function handleUnpair() {
    streamRef.current?.stop();
    streamRef.current = null;
    clearDeviceAuth();
    setAuth(null);
    setHealth(null);
    setProjects([]);
    setSessions([]);
    setWorkItems([]);
    setMessagesBySession({});
    setSessionState(null);
    setActiveSessionId(null);
    setConnectionState('unpaired');
    setAuthNotice(null);
  }

  const filteredSessions = useMemo(() => {
    if (!activeProjectId) return sessions;
    return sessions.filter((s) => s.projectId === activeProjectId);
  }, [sessions, activeProjectId]);

  const activeSession = useMemo(
    () => sessions.find((s) => s.id === activeSessionId) ?? null,
    [sessions, activeSessionId],
  );

  const activeMessages = activeSessionId
    ? messagesBySession[activeSessionId] ?? []
    : [];

  const activeDraft = activeSessionId
    ? draftsBySession[activeSessionId] ?? ''
    : '';

  async function handleSendMessage(text: string, delivery?: SteerDeliveryMode) {
    if (!activeSessionId) return;
    if (isSessionBusy(sessionState)) {
      const runningTurnId = sessionState?.turn?.id;
      // A delivery that touches the running turn has to name it, so a session
      // whose state names no turn keeps the queued delivery instead of failing.
      const mode: SteerDeliveryMode =
        delivery === 'in_flight' && !runningTurnId
          ? 'queued'
          : delivery ?? 'queued';
      try {
        await gateway.steerSession(activeSessionId, text, runningTurnId, mode);
      } catch (err) {
        if (err instanceof GatewayRPCError && err.isMethodNotFound) {
          try {
            const msg = await gateway.sendMessage(activeSessionId, text);
            enqueueIncomingMessage(msg);
          } catch (fallbackErr) {
            handleRPCError(fallbackErr);
            throw fallbackErr;
          }
        } else {
          handleRPCError(err);
          throw err;
        }
      }
      scheduleSessionStateRefresh(activeSessionId);
      return;
    }

    try {
      const msg = await gateway.sendMessage(activeSessionId, text);
      enqueueIncomingMessage(msg);
      scheduleSessionStateRefresh(activeSessionId);
    } catch (err) {
      handleRPCError(err);
      throw err;
    }
  }

  async function handleStopTurn() {
    if (!activeSessionId) return;
    try {
      await gateway.cancelSession(activeSessionId);
      scheduleSessionStateRefresh(activeSessionId);
    } catch (err) {
      if (!handleRPCError(err)) throw err;
    }
  }

  async function handleRespondPermission(permissionId: string, choiceId: string) {
    const targetSessionId = sessionState?.sessionId ?? activeSessionId;
    if (!targetSessionId || targetSessionId !== activeSessionId) return;
    await gateway.respondPermission(targetSessionId, permissionId, choiceId);
    scheduleSessionStateRefresh(targetSessionId);
  }

  async function handleDispatchArtifactAction(
    artifact: UIArtifact,
    nodeId: string,
    action: UIResolvedAction,
  ) {
    if (!auth) return;
    const ack = await gateway.dispatchGenUIAction({
      requestId: randomRequestId(),
      artifactId: artifact.id,
      artifactVersion: artifact.revision,
      nodeId,
      actionId: action.actionId,
      target:
        action.target === 'agent_reply' ||
        action.target === 'approval_decision' ||
        action.target === 'ui_navigate'
          ? action.target
          : 'approval_decision',
      actor: `device:${auth.deviceId}`,
      timestamp: new Date().toISOString(),
    });
    await refreshArtifacts(activeSessionId);
    if (
      ack &&
      (ack.status === 'denied' ||
        ack.status === 'session_inactive' ||
        ack.status === 'error')
    ) {
      throw new Error(
        ack.message || `Action was rejected by gateway (${ack.status})`,
      );
    }
  }

  function openNewSessionDialog() {
    setCreateSessionError(null);
    setNewSessionTitle('');
    setNewSessionAgent('');
    setNewSessionProjectId(activeProjectId || projects[0]?.id || '');
    setNewSessionOpen(true);
    void refreshAgents();
  }

  async function handleCreateSession() {
    const projectId = newSessionProjectId || projects[0]?.id;
    if (!projectId) {
      setCreateSessionError('Register a project on the host first.');
      return;
    }
    setCreatingSession(true);
    setCreateSessionError(null);
    try {
      const created = await gateway.createSession(
        projectId,
        newSessionTitle,
        newSessionAgent || undefined,
      );
      setSessions((prev) => [created, ...prev.filter((s) => s.id !== created.id)]);
      setActiveSessionId(created.id);
      setActiveTab('chat');
      setNewSessionOpen(false);
      setDrawerOpen(false);
    } catch (err) {
      if (!handleRPCError(err)) {
        setCreateSessionError(
          err instanceof Error ? err.message : 'Unable to create session',
        );
      }
    } finally {
      setCreatingSession(false);
    }
  }

  if (!auth) {
    return (
      <PairingScreen
        gateway={gateway}
        theme={theme}
        onToggleTheme={handleToggleTheme}
        onPaired={handlePaired}
        initialNotice={authNotice}
      />
    );
  }

  const connectionColor =
    connectionState === 'connected'
      ? 'var(--status-success)'
      : connectionState === 'connecting' || connectionState === 'reconnecting'
        ? 'var(--accent-honey)'
        : 'var(--signal-red)';

  const connectionLabel =
    connectionState === 'connected'
      ? 'Live'
      : connectionState === 'connecting'
        ? 'Connecting'
        : connectionState === 'reconnecting'
          ? 'Reconnecting'
          : 'Offline';

  const sidebarContent = (
    <div className="flex h-full flex-col">
      <div
        className="border-b p-3"
        style={{ borderColor: 'var(--border-hairline)' }}
      >
        <div className="mb-1.5 flex items-center justify-between">
          <span
            className="text-[10px] font-semibold uppercase tracking-wider"
            style={{ color: 'var(--text-muted)' }}
          >
            Project
          </span>
          <span
            className="font-mono text-[10px]"
            style={{ color: 'var(--text-muted)' }}
          >
            {projects.length}
          </span>
        </div>
        <select
          aria-label="Filter by project"
          data-testid="project-switcher"
          value={activeProjectId ?? ''}
          onChange={(e) => setActiveProjectId(e.target.value || null)}
          className="w-full rounded-xl border px-2.5 py-2 text-xs font-medium outline-none cursor-pointer"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-default)',
            color: 'var(--text-primary)',
          }}
        >
          <option value="">All Projects</option>
          {projects.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </select>
      </div>

      <div className="flex items-center justify-between px-3 pt-3 pb-1.5">
        <span
          className="text-[10px] font-semibold uppercase tracking-wider"
          style={{ color: 'var(--text-muted)' }}
        >
          Sessions
        </span>
        {projects.length > 0 && (
          <button
            type="button"
            onClick={openNewSessionDialog}
            data-testid="new-session-btn"
            className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-medium cursor-pointer"
            style={{
              backgroundColor: 'var(--accent-honey-soft)',
              color: 'var(--accent-honey)',
            }}
          >
            <IconPlus size={12} />
            <span>New</span>
          </button>
        )}
      </div>

      <div className="flex-1 overflow-y-auto px-2 pb-3 space-y-1">
        {filteredSessions.length === 0 ? (
          <div
            className="px-2 py-6 text-center text-xs"
            style={{ color: 'var(--text-muted)' }}
          >
            No sessions yet
          </div>
        ) : (
          filteredSessions.map((sess) => {
            const selected = sess.id === activeSessionId;
            const projName = projects.find((p) => p.id === sess.projectId)?.name;
            return (
              <button
                key={sess.id}
                type="button"
                data-testid={`session-item-${sess.id}`}
                onClick={() => {
                  setActiveSessionId(sess.id);
                  setActiveTab('chat');
                  setDrawerOpen(false);
                }}
                className="flex w-full items-start gap-2.5 rounded-xl px-2.5 py-2 text-left transition-colors cursor-pointer"
                style={{
                  backgroundColor: selected ? 'var(--bg-active)' : 'transparent',
                  color: 'var(--text-primary)',
                }}
              >
                <span
                  className="mt-1.5 h-2 w-2 shrink-0 rounded-full"
                  style={{
                    backgroundColor: sess.running
                      ? 'var(--accent-honey)'
                      : selected
                        ? 'var(--status-success)'
                        : 'var(--border-default)',
                  }}
                />
                <div className="min-w-0 flex-1">
                  <div className="truncate text-xs font-medium">
                    {sess.title || 'Untitled Session'}
                  </div>
                  <div
                    className="mt-0.5 flex items-center gap-1.5 text-[10px]"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    {projName && (
                      <span className="inline-flex items-center gap-1 truncate">
                        <IconFolder size={10} />
                        <span className="truncate">{projName}</span>
                      </span>
                    )}
                    <span className="shrink-0 font-mono">
                      {sess.messageCount} msg
                    </span>
                  </div>
                </div>
              </button>
            );
          })
        )}
      </div>
    </div>
  );

  return (
    <div
      className="flex h-full w-full overflow-hidden"
      style={{ backgroundColor: 'var(--bg-canvas)' }}
    >
      {/* Desktop Left Icon Rail */}
      <aside
        className="hidden md:flex w-14 shrink-0 flex-col items-center justify-between border-r py-3"
        style={{
          backgroundColor: 'var(--bg-rail)',
          borderColor: 'var(--border-hairline)',
        }}
      >
        <div className="flex flex-col items-center gap-2">
          <div
            className="mb-2 flex h-9 w-9 items-center justify-center rounded-xl border"
            style={{
              backgroundColor: 'var(--accent-honey-soft)',
              borderColor: 'var(--accent-honey-border)',
              color: 'var(--accent-honey)',
            }}
            title="HoneyComb Companion"
          >
            <IconHoneycomb size={19} />
          </div>

          {(
            [
              { id: 'chat', label: 'Agent Chat', Icon: IconChat },
              { id: 'board', label: 'Task Board', Icon: IconKanban },
              { id: 'connection', label: 'Connection', Icon: IconLink },
            ] as const
          ).map(({ id, label, Icon }) => {
            const active = activeTab === id;
            return (
              <button
                key={id}
                type="button"
                onClick={() => setActiveTab(id)}
                data-testid={`nav-desktop-${id}`}
                title={label}
                aria-label={label}
                className="flex h-10 w-10 items-center justify-center rounded-xl transition-colors cursor-pointer"
                style={{
                  backgroundColor: active
                    ? 'var(--accent-honey-soft)'
                    : 'transparent',
                  color: active ? 'var(--accent-honey)' : 'var(--text-muted)',
                }}
              >
                <Icon size={18} />
              </button>
            );
          })}
        </div>

        <button
          type="button"
          onClick={handleToggleTheme}
          data-testid="theme-toggle-desktop"
          title="Switch theme"
          aria-label="Switch color theme"
          className="flex h-10 w-10 items-center justify-center rounded-xl transition-colors cursor-pointer"
          style={{ color: 'var(--text-secondary)' }}
        >
          {theme === 'midnight-plum-dark' ? (
            <IconSun size={18} />
          ) : (
            <IconMoon size={18} />
          )}
        </button>
      </aside>

      {/* Desktop Sidebar */}
      <aside
        className="hidden md:flex w-64 shrink-0 flex-col border-r"
        style={{
          backgroundColor: 'var(--bg-sidebar)',
          borderColor: 'var(--border-hairline)',
        }}
      >
        {sidebarContent}
      </aside>

      {/* Mobile Slide-Over Drawer */}
      {drawerOpen && (
        <div
          className="fixed inset-0 z-40 flex bg-black/55 md:hidden"
          onClick={() => setDrawerOpen(false)}
        >
          <div
            className="flex h-full w-72 max-w-[85vw] flex-col border-r"
            style={{
              backgroundColor: 'var(--bg-sidebar)',
              borderColor: 'var(--border-default)',
            }}
            onClick={(e) => e.stopPropagation()}
          >
            <div
              className="flex items-center justify-between border-b px-3.5 py-3"
              style={{ borderColor: 'var(--border-hairline)' }}
            >
              <div className="flex items-center gap-2">
                <IconHoneycomb
                  size={18}
                  style={{ color: 'var(--accent-honey)' }}
                />
                <span className="text-sm font-semibold">Workspace</span>
              </div>
              <button
                type="button"
                onClick={() => setDrawerOpen(false)}
                className="rounded-lg p-1 cursor-pointer"
                style={{ color: 'var(--text-secondary)' }}
                aria-label="Close workspace drawer"
              >
                <IconClose size={17} />
              </button>
            </div>
            <div className="min-h-0 flex-1">{sidebarContent}</div>
          </div>
        </div>
      )}

      {/* Main Stage */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top Bar */}
        <header
          className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3 sm:px-5"
          style={{
            backgroundColor: 'var(--bg-sidebar)',
            borderColor: 'var(--border-hairline)',
          }}
        >
          <div className="flex min-w-0 items-center gap-2.5">
            <button
              type="button"
              onClick={() => setDrawerOpen(true)}
              data-testid="mobile-drawer-btn"
              className="flex h-8 w-8 items-center justify-center rounded-lg md:hidden cursor-pointer"
              style={{ color: 'var(--text-secondary)' }}
              aria-label="Open workspace menu"
            >
              <IconMenu size={18} />
            </button>

            <span className="truncate text-sm font-semibold">
              HoneyComb Companion
            </span>
            {activeProjectId && (
              <span
                className="hidden sm:inline-flex truncate rounded-md border px-2 py-0.5 text-[11px]"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-hairline)',
                  color: 'var(--text-secondary)',
                }}
              >
                {projects.find((p) => p.id === activeProjectId)?.name}
              </span>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              onClick={() => setActiveTab('connection')}
              data-testid="connection-status-pill"
              className="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium cursor-pointer"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-hairline)',
                color: 'var(--text-secondary)',
              }}
            >
              <span
                className="h-2 w-2 rounded-full"
                style={{ backgroundColor: connectionColor }}
              />
              <span>{connectionLabel}</span>
            </button>

            <button
              type="button"
              onClick={handleToggleTheme}
              data-testid="theme-toggle-mobile"
              className="flex h-8 w-8 items-center justify-center rounded-lg border md:hidden cursor-pointer"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-hairline)',
                color: 'var(--text-secondary)',
              }}
              aria-label="Switch color theme"
            >
              {theme === 'midnight-plum-dark' ? (
                <IconSun size={15} />
              ) : (
                <IconMoon size={15} />
              )}
            </button>
          </div>
        </header>

        {/* Active View */}
        <main className="flex min-h-0 flex-1 flex-col">
          {activeTab === 'chat' && (
            <ChatView
              session={activeSession}
              messages={activeMessages}
              loadingMessages={loadingMessages}
              sessionState={sessionState}
              artifacts={artifacts}
              draftText={activeDraft}
              onDraftChange={(text) => {
                if (!activeSessionId) return;
                setDraftsBySession((prev) => ({
                  ...prev,
                  [activeSessionId]: text,
                }));
              }}
              onSendMessage={handleSendMessage}
              onStopTurn={handleStopTurn}
              onRespondPermission={handleRespondPermission}
              onDispatchArtifactAction={handleDispatchArtifactAction}
              onCreateSession={openNewSessionDialog}
              canCreateSession={projects.length > 0}
            />
          )}

          {activeTab === 'board' && (
            <KanbanView
              gateway={gateway}
              projects={projects}
              activeProjectId={activeProjectId}
              workItems={workItems}
              loading={loadingWork}
              error={workError}
              onRefresh={() => void refreshWork()}
            />
          )}

          {activeTab === 'connection' && (
            <ConnectionPanel
              auth={auth}
              connectionState={connectionState}
              health={health}
              theme={theme}
              onSelectTheme={handleSelectTheme}
              onReconnect={() => streamRef.current?.retryNow()}
              onRefreshAll={() => {
                void refreshProjectsAndSessions();
                void refreshWork();
                if (activeSessionId) {
                  void refreshActiveSessionData(activeSessionId);
                }
              }}
              onUnpair={handleUnpair}
            />
          )}
        </main>

        {/* Mobile Bottom Navigation */}
        <nav
          aria-label="Primary navigation"
          className="grid h-14 shrink-0 grid-cols-3 border-t md:hidden"
          style={{
            backgroundColor: 'var(--bg-rail)',
            borderColor: 'var(--border-hairline)',
          }}
        >
          {(
            [
              { id: 'chat', label: 'Chat', Icon: IconChat },
              { id: 'board', label: 'Board', Icon: IconKanban },
              { id: 'connection', label: 'Connect', Icon: IconLink },
            ] as const
          ).map(({ id, label, Icon }) => {
            const active = activeTab === id;
            return (
              <button
                key={id}
                type="button"
                onClick={() => setActiveTab(id)}
                data-testid={`nav-mobile-${id}`}
                className="flex flex-col items-center justify-center gap-0.5 text-[11px] font-medium cursor-pointer"
                style={{
                  color: active ? 'var(--accent-honey)' : 'var(--text-muted)',
                }}
              >
                <Icon size={17} />
                <span>{label}</span>
              </button>
            );
          })}
        </nav>
      </div>

      {/* New Session Modal */}
      {newSessionOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4"
          onClick={() => setNewSessionOpen(false)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label="Create new session"
            data-testid="new-session-dialog"
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-sm rounded-2xl border p-5 space-y-4"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-default)',
              boxShadow: 'var(--shadow-elevated)',
            }}
          >
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold m-0">New Session</h3>
              <button
                type="button"
                onClick={() => setNewSessionOpen(false)}
                className="rounded-lg p-1 cursor-pointer"
                style={{ color: 'var(--text-secondary)' }}
                aria-label="Close new session dialog"
              >
                <IconClose size={16} />
              </button>
            </div>

            <div className="space-y-3">
              <div>
                <label
                  htmlFor="new-session-project"
                  className="mb-1 block text-xs font-medium"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  Project
                </label>
                <select
                  id="new-session-project"
                  value={newSessionProjectId}
                  onChange={(e) => setNewSessionProjectId(e.target.value)}
                  className="w-full rounded-xl border px-3 py-2 text-xs outline-none"
                  style={{
                    backgroundColor: 'var(--bg-canvas)',
                    borderColor: 'var(--border-default)',
                    color: 'var(--text-primary)',
                  }}
                >
                  {projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              </div>

              <div>
                <label
                  htmlFor="new-session-agent"
                  className="mb-1 block text-xs font-medium"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  Agent
                </label>
                <select
                  id="new-session-agent"
                  data-testid="new-session-agent-select"
                  value={newSessionAgent}
                  onChange={(e) => setNewSessionAgent(e.target.value)}
                  className="w-full rounded-xl border px-3 py-2 text-xs outline-none"
                  style={{
                    backgroundColor: 'var(--bg-canvas)',
                    borderColor: 'var(--border-default)',
                    color: 'var(--text-primary)',
                  }}
                >
                  <option value="">Host default</option>
                  {agents.map((agent) => (
                    <option key={agent.id} value={agent.id}>
                      {agent.displayName || agent.id}
                    </option>
                  ))}
                </select>
                {agents.length === 0 && (
                  <p
                    data-testid="new-session-agent-fallback"
                    className="mt-1 mb-0 text-[11px]"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    The host reported no agent catalog; the session uses the
                    default agent.
                  </p>
                )}
              </div>

              <div>
                <label
                  htmlFor="new-session-title"
                  className="mb-1 block text-xs font-medium"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  Title (optional)
                </label>
                <input
                  id="new-session-title"
                  data-testid="new-session-title-input"
                  type="text"
                  placeholder="e.g. Inspect gateway tests"
                  value={newSessionTitle}
                  onChange={(e) => setNewSessionTitle(e.target.value)}
                  className="w-full rounded-xl border px-3 py-2 text-xs outline-none"
                  style={{
                    backgroundColor: 'var(--bg-canvas)',
                    borderColor: 'var(--border-default)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>

              {createSessionError && (
                <div
                  className="rounded-xl border px-3 py-2 text-xs"
                  style={{
                    backgroundColor: 'var(--signal-red-soft)',
                    borderColor: 'var(--signal-red)',
                  }}
                >
                  {createSessionError}
                </div>
              )}
            </div>

            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setNewSessionOpen(false)}
                className="rounded-xl border px-3.5 py-2 text-xs font-medium cursor-pointer"
                style={{
                  backgroundColor: 'var(--bg-canvas)',
                  borderColor: 'var(--border-default)',
                  color: 'var(--text-secondary)',
                }}
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={creatingSession}
                onClick={() => void handleCreateSession()}
                data-testid="confirm-new-session-btn"
                className="rounded-xl px-4 py-2 text-xs font-semibold cursor-pointer disabled:opacity-50"
                style={{
                  backgroundColor: 'var(--accent-honey)',
                  color: 'var(--accent-honey-contrast)',
                }}
              >
                {creatingSession ? 'Creating...' : 'Create Session'}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
