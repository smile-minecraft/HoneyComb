import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from 'react';
import { isSessionBusy } from '../lib/gateway';
import type {
  Session,
  SessionMessage,
  SessionState,
  SteerDeliveryMode,
  UIArtifact,
  UIResolvedAction,
} from '../lib/types';
import { ApprovalCards } from './ApprovalCards';
import {
  IconAlert,
  IconArrowDown,
  IconChat,
  IconPlus,
  IconSend,
  IconStop,
} from './Icons';
import { MarkdownContent } from './MarkdownContent';
import { TurnWorkPanel } from './TurnWorkPanel';

const WINDOW_PAGE_SIZE = 50;

interface ChatViewProps {
  session: Session | null;
  messages: SessionMessage[];
  loadingMessages: boolean;
  sessionState: SessionState | null;
  artifacts: UIArtifact[];
  draftText: string;
  onDraftChange: (text: string) => void;
  onSendMessage: (text: string, delivery?: SteerDeliveryMode) => Promise<void>;
  onStopTurn: () => Promise<void>;
  onRespondPermission: (permissionId: string, choiceId: string) => Promise<void>;
  onDispatchArtifactAction: (
    artifact: UIArtifact,
    nodeId: string,
    action: UIResolvedAction,
  ) => Promise<void>;
  onCreateSession: () => void;
  canCreateSession: boolean;
}

function formatTime(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

const MessageBubble = memo(function MessageBubble({
  message,
}: {
  message: SessionMessage;
}) {
  const isUser = message.role === 'user';
  const isSystem = message.role === 'system';

  if (isSystem) {
    return (
      <div className="my-2 flex justify-center px-2">
        <div
          className="max-w-xl rounded-xl border px-3.5 py-2 text-xs leading-relaxed"
          style={{
            backgroundColor: 'var(--bg-sidebar)',
            borderColor: 'var(--border-hairline)',
            color: 'var(--text-secondary)',
          }}
        >
          <span
            className="mr-2 font-semibold uppercase tracking-wider text-[10px]"
            style={{ color: 'var(--text-muted)' }}
          >
            {message.author || 'System'}
          </span>
          <span className="whitespace-pre-wrap break-words">{message.text}</span>
        </div>
      </div>
    );
  }

  return (
    <div
      data-testid="chat-message"
      data-role={message.role}
      className={`flex w-full ${isUser ? 'justify-end' : 'justify-start'}`}
    >
      <div
        className={`max-w-[92%] sm:max-w-[82%] rounded-2xl border px-4 py-3 ${
          isUser ? 'rounded-br-md' : 'rounded-bl-md'
        }`}
        style={
          isUser
            ? {
                backgroundColor: 'var(--accent-honey-soft)',
                borderColor: 'var(--accent-honey-border)',
                color: 'var(--text-primary)',
              }
            : {
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-hairline)',
                color: 'var(--text-primary)',
              }
        }
      >
        <div className="mb-1 flex items-center justify-between gap-3 text-[11px]">
          <span
            className="font-semibold"
            style={{
              color: isUser ? 'var(--accent-honey)' : 'var(--text-secondary)',
            }}
          >
            {message.author || (isUser ? 'You' : 'Agent')}
          </span>
          <span
            className="font-mono text-[10px]"
            style={{ color: 'var(--text-muted)' }}
          >
            {formatTime(message.createdAt)}
          </span>
        </div>
        <MarkdownContent text={message.text} />
      </div>
    </div>
  );
});

export function ChatView({
  session,
  messages,
  loadingMessages,
  sessionState,
  artifacts,
  draftText,
  onDraftChange,
  onSendMessage,
  onStopTurn,
  onRespondPermission,
  onDispatchArtifactAction,
  onCreateSession,
  canCreateSession,
}: ChatViewProps) {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const draftTextRef = useRef(draftText);
  draftTextRef.current = draftText;
  const activeSessionIdRef = useRef<string | null>(session?.id ?? null);
  activeSessionIdRef.current = session?.id ?? null;
  const [sending, setSending] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [steerMode, setSteerMode] = useState<SteerDeliveryMode>('queued');
  const [sendError, setSendError] = useState<string | null>(null);
  const [pinnedToBottom, setPinnedToBottom] = useState(true);
  const [visibleCount, setVisibleCount] = useState(WINDOW_PAGE_SIZE);

  // Coalesce high-frequency streaming draft updates with requestAnimationFrame.
  const [renderedDraft, setRenderedDraft] = useState('');
  const pendingDraftRef = useRef('');
  const draftRafRef = useRef<number | null>(null);

  const rawDraft = sessionState?.draft ?? '';
  useEffect(() => {
    pendingDraftRef.current = rawDraft;
    if (draftRafRef.current !== null) return;
    draftRafRef.current = window.requestAnimationFrame(() => {
      draftRafRef.current = null;
      setRenderedDraft(pendingDraftRef.current);
    });
  }, [rawDraft]);

  useEffect(() => {
    return () => {
      if (draftRafRef.current !== null) {
        window.cancelAnimationFrame(draftRafRef.current);
      }
    };
  }, []);

  // Reset window size and clear transient errors when switching sessions.
  useEffect(() => {
    setVisibleCount(WINDOW_PAGE_SIZE);
    setSendError(null);
    setPinnedToBottom(true);
  }, [session?.id]);

  const busy = isSessionBusy(sessionState);
  // Joining the running turn needs its id, so a session whose state names no
  // turn keeps the queued delivery the daemon defaults to.
  const runningTurnId = sessionState?.turn?.id;
  const steerModeEffective: SteerDeliveryMode =
    steerMode === 'in_flight' && !runningTurnId ? 'queued' : steerMode;

  const hiddenCount = Math.max(0, messages.length - visibleCount);
  const visibleMessages = useMemo(() => {
    if (hiddenCount === 0) return messages;
    return messages.slice(hiddenCount);
  }, [messages, hiddenCount]);

  const scrollToBottom = useCallback((behavior: ScrollBehavior = 'auto') => {
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior });
    setPinnedToBottom(true);
  }, []);

  // Auto-scroll smoothly when pinned to bottom and new content arrives.
  useEffect(() => {
    if (!pinnedToBottom) return;
    const raf = window.requestAnimationFrame(() => {
      const el = scrollRef.current;
      if (el) {
        el.scrollTop = el.scrollHeight;
      }
    });
    return () => window.cancelAnimationFrame(raf);
  }, [visibleMessages.length, renderedDraft, pinnedToBottom, session?.id]);

  function handleScroll() {
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    setPinnedToBottom(distanceFromBottom < 72);
    if (el.scrollTop < 120 && hiddenCount > 0) {
      setVisibleCount((prev) => Math.min(messages.length, prev + WINDOW_PAGE_SIZE));
    }
  }

  async function submitDraft() {
    const rawSubmitted = draftText;
    const text = rawSubmitted.trim();
    if (!text || !session || sending) return;
    const targetSessionId = session.id;
    setSending(true);
    setSendError(null);
    try {
      await onSendMessage(text, busy ? steerModeEffective : undefined);
      if (activeSessionIdRef.current === targetSessionId) {
        const currentDraft = draftTextRef.current;
        if (currentDraft === rawSubmitted) {
          onDraftChange('');
        } else if (currentDraft.startsWith(rawSubmitted)) {
          onDraftChange(currentDraft.slice(rawSubmitted.length).trimStart());
        }
      }
      setPinnedToBottom(true);
    } catch (err) {
      // Preserve draft text on failure without clobbering newer input typed while waiting.
      if (
        activeSessionIdRef.current === targetSessionId &&
        draftTextRef.current === ''
      ) {
        onDraftChange(rawSubmitted);
      }
      setSendError(
        err instanceof Error ? err.message : 'Message failed to send',
      );
    } finally {
      setSending(false);
    }
  }

  function handleFormSubmit(e: FormEvent) {
    e.preventDefault();
    void submitDraft();
  }

  function handleKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void submitDraft();
    }
  }

  async function handleStop() {
    if (!session || stopping) return;
    setStopping(true);
    setSendError(null);
    try {
      await onStopTurn();
    } catch (err) {
      setSendError(
        err instanceof Error ? err.message : 'Unable to stop the active turn',
      );
    } finally {
      setStopping(false);
    }
  }

  if (!session) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center px-6 text-center">
        <div
          className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl border"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-default)',
            color: 'var(--accent-honey)',
          }}
        >
          <IconChat size={22} />
        </div>
        <h2 className="text-base font-semibold m-0">No Session Selected</h2>
        <p
          className="mt-1.5 max-w-sm text-xs leading-relaxed m-0"
          style={{ color: 'var(--text-muted)' }}
        >
          Select an active conversation from the sidebar or start a new session
          in one of your registered projects.
        </p>
        {canCreateSession && (
          <button
            type="button"
            onClick={onCreateSession}
            data-testid="empty-new-session-btn"
            className="mt-4 inline-flex items-center gap-2 rounded-xl px-4 py-2 text-xs font-semibold cursor-pointer"
            style={{
              backgroundColor: 'var(--accent-honey)',
              color: 'var(--accent-honey-contrast)',
            }}
          >
            <IconPlus size={15} />
            <span>New Session</span>
          </button>
        )}
      </div>
    );
  }

  const permissions = sessionState?.permissions ?? [];
  const sessionArtifacts = artifacts.filter(
    (a) => !a.sessionId || a.sessionId === session.id,
  );

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      {/* Sub-header for active session */}
      <div
        className="flex items-center justify-between gap-3 border-b px-4 py-2.5 sm:px-6"
        style={{
          backgroundColor: 'var(--bg-canvas)',
          borderColor: 'var(--border-hairline)',
        }}
      >
        <div className="min-w-0">
          <div className="flex items-center gap-2 min-w-0">
            <h2
              className="truncate text-sm font-semibold m-0"
              data-testid="active-session-title"
            >
              {session.title || 'Untitled Session'}
            </h2>
            {sessionState?.agentName || session.agent ? (
              <span
                className="shrink-0 rounded-md border px-1.5 py-0.5 font-mono text-[10px]"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-hairline)',
                  color: 'var(--text-secondary)',
                }}
              >
                {sessionState?.agentName || session.agent}
              </span>
            ) : null}
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          {busy ? (
            <span
              className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-medium"
              style={{
                backgroundColor: 'var(--accent-honey-soft)',
                color: 'var(--accent-honey)',
              }}
            >
              <span
                className="h-1.5 w-1.5 rounded-full hc-pulse"
                style={{ backgroundColor: 'var(--accent-honey)' }}
              />
              <span>
                {sessionState?.status === 'awaiting_permission'
                  ? 'Awaiting Approval'
                  : 'Running'}
              </span>
            </span>
          ) : sessionState === null ? (
            <span
              className="rounded-full border px-2.5 py-0.5 text-[11px]"
              style={{
                borderColor: 'var(--border-hairline)',
                color: 'var(--text-muted)',
              }}
            >
              Transcript
            </span>
          ) : (
            <span
              className="rounded-full px-2.5 py-0.5 text-[11px]"
              style={{
                backgroundColor: 'var(--status-success-soft)',
                color: 'var(--status-success)',
              }}
            >
              Idle
            </span>
          )}
        </div>
      </div>

      {/* Transcript stream */}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        data-testid="chat-transcript"
        className="flex-1 overflow-y-auto px-3 py-4 sm:px-6"
      >
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-3">
          {hiddenCount > 0 && (
            <div className="flex justify-center py-1">
              <button
                type="button"
                onClick={() =>
                  setVisibleCount((prev) =>
                    Math.min(messages.length, prev + WINDOW_PAGE_SIZE),
                  )
                }
                className="rounded-full border px-3 py-1 text-xs font-medium cursor-pointer"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-default)',
                  color: 'var(--text-secondary)',
                }}
              >
                Load earlier ({hiddenCount} hidden)
              </button>
            </div>
          )}

          {loadingMessages && messages.length === 0 ? (
            <div
              className="py-10 text-center text-xs"
              style={{ color: 'var(--text-muted)' }}
            >
              Loading transcript...
            </div>
          ) : messages.length === 0 && !renderedDraft ? (
            <div className="py-12 text-center">
              <p
                className="text-sm font-medium m-0"
                style={{ color: 'var(--text-secondary)' }}
              >
                Ready when you are
              </p>
              <p
                className="mt-1 text-xs m-0"
                style={{ color: 'var(--text-muted)' }}
              >
                Send a message to start collaborating in this session.
              </p>
            </div>
          ) : (
            visibleMessages.map((msg) => (
              <MessageBubble key={msg.id} message={msg} />
            ))
          )}

          {/* Collapsed turn work group with its steps */}
          {sessionState?.turn && (
            <TurnWorkPanel
              key={sessionState.turn.id ?? 'active-turn'}
              turn={sessionState.turn}
            />
          )}

          {/* Streaming assistant draft bubble */}
          {(renderedDraft || (busy && sessionState?.status !== 'awaiting_permission')) && (
            <div className="flex justify-start" data-testid="streaming-draft">
              <div
                className="max-w-[92%] sm:max-w-[82%] rounded-2xl rounded-bl-md border px-4 py-3"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--accent-honey-border)',
                }}
              >
                <div className="mb-1.5 flex items-center gap-2 text-[11px]">
                  <span
                    className="h-1.5 w-1.5 rounded-full hc-pulse"
                    style={{ backgroundColor: 'var(--accent-honey)' }}
                  />
                  <span
                    className="font-semibold"
                    style={{ color: 'var(--accent-honey)' }}
                  >
                    {sessionState?.agentName || session.agent || 'Agent'}
                  </span>
                  <span style={{ color: 'var(--text-muted)' }}>
                    {renderedDraft ? 'Streaming...' : 'Thinking...'}
                  </span>
                </div>
                {renderedDraft ? (
                  <MarkdownContent text={renderedDraft} />
                ) : (
                  <div
                    className="text-xs"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    {sessionState?.turn?.summary || 'Working on your request...'}
                  </div>
                )}
              </div>
            </div>
          )}

          {sessionState?.error && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-xl border px-3.5 py-2.5 text-xs"
              style={{
                backgroundColor: 'var(--signal-red-soft)',
                borderColor: 'var(--signal-red)',
                color: 'var(--text-primary)',
              }}
            >
              <IconAlert
                size={15}
                className="mt-0.5 shrink-0"
                style={{ color: 'var(--signal-red)' }}
              />
              <span>{sessionState.error}</span>
            </div>
          )}
        </div>
      </div>

      {/* Jump to latest button */}
      {!pinnedToBottom && (
        <div className="pointer-events-none absolute bottom-28 right-5 z-10">
          <button
            type="button"
            onClick={() => scrollToBottom('smooth')}
            className="pointer-events-auto inline-flex items-center gap-1.5 rounded-full border px-3 py-1.5 text-xs font-medium shadow-md cursor-pointer"
            style={{
              backgroundColor: 'var(--bg-elevated)',
              borderColor: 'var(--border-default)',
              color: 'var(--text-primary)',
            }}
          >
            <IconArrowDown size={14} />
            <span>Latest</span>
          </button>
        </div>
      )}

      {/* Pending approvals / permissions */}
      <ApprovalCards
        permissions={permissions}
        artifacts={sessionArtifacts}
        onRespondPermission={onRespondPermission}
        onDispatchArtifactAction={onDispatchArtifactAction}
      />

      {/* Composer */}
      <div
        className="border-t px-3 py-3 sm:px-6"
        style={{
          backgroundColor: 'var(--bg-sidebar)',
          borderColor: 'var(--border-hairline)',
        }}
      >
        <form
          onSubmit={handleFormSubmit}
          className="mx-auto w-full max-w-3xl space-y-2"
        >
          {sendError && (
            <div
              role="alert"
              data-testid="chat-send-error"
              className="flex items-center justify-between gap-2 rounded-xl border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--signal-red-soft)',
                borderColor: 'var(--signal-red)',
                color: 'var(--text-primary)',
              }}
            >
              <div className="flex items-center gap-2 min-w-0">
                <IconAlert
                  size={14}
                  className="shrink-0"
                  style={{ color: 'var(--signal-red)' }}
                />
                <span className="truncate">
                  {sendError} (draft preserved)
                </span>
              </div>
              <button
                type="button"
                onClick={() => setSendError(null)}
                className="shrink-0 text-[11px] underline cursor-pointer"
                style={{ color: 'var(--text-secondary)' }}
              >
                Dismiss
              </button>
            </div>
          )}

          {busy && (
            <div
              data-testid="chat-steer-hint"
              className="flex flex-wrap items-center gap-2 rounded-xl border px-3 py-2 text-[11px]"
              style={{
                backgroundColor: 'var(--accent-honey-soft)',
                borderColor: 'var(--accent-honey-border)',
                color: 'var(--text-secondary)',
              }}
            >
              <span
                className="inline-flex shrink-0 items-center gap-1.5 font-semibold"
                style={{ color: 'var(--accent-honey)' }}
              >
                <span
                  className="h-1.5 w-1.5 rounded-full hc-pulse"
                  style={{ backgroundColor: 'var(--accent-honey)' }}
                />
                <span>Steer</span>
              </span>
              <span className="min-w-0 flex-1">
                {steerModeEffective === 'in_flight'
                  ? 'Your message joins the turn that runs now.'
                  : 'Your message waits for the next turn of this session.'}
              </span>
              <div
                role="group"
                aria-label="Steer delivery"
                className="flex shrink-0 items-center gap-1"
              >
                <button
                  type="button"
                  data-testid="steer-mode-queued"
                  aria-pressed={steerModeEffective === 'queued'}
                  onClick={() => setSteerMode('queued')}
                  className="rounded-lg border px-2 py-1 text-[10px] font-medium cursor-pointer"
                  style={
                    steerModeEffective === 'queued'
                      ? {
                          backgroundColor: 'var(--accent-honey)',
                          borderColor: 'var(--accent-honey)',
                          color: 'var(--accent-honey-contrast)',
                        }
                      : {
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-default)',
                          color: 'var(--text-secondary)',
                        }
                  }
                >
                  Queue
                </button>
                <button
                  type="button"
                  data-testid="steer-mode-in-flight"
                  aria-pressed={steerModeEffective === 'in_flight'}
                  disabled={!runningTurnId}
                  onClick={() => setSteerMode('in_flight')}
                  className="rounded-lg border px-2 py-1 text-[10px] font-medium cursor-pointer disabled:opacity-45"
                  style={
                    steerModeEffective === 'in_flight'
                      ? {
                          backgroundColor: 'var(--accent-honey)',
                          borderColor: 'var(--accent-honey)',
                          color: 'var(--accent-honey-contrast)',
                        }
                      : {
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-default)',
                          color: 'var(--text-secondary)',
                        }
                  }
                >
                  Steer now
                </button>
              </div>
            </div>
          )}

          <div
            className="flex items-end gap-2 rounded-2xl border p-2 transition-colors"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-default)',
            }}
          >
            <textarea
              data-testid="chat-composer-input"
              rows={1}
              value={draftText}
              onChange={(e) => onDraftChange(e.target.value)}
              onKeyDown={handleKeyDown}
              placeholder={
                busy
                  ? 'Steer the running turn...'
                  : 'Message agent...'
              }
              className="max-h-36 min-h-[38px] flex-1 resize-none bg-transparent px-2 py-1.5 text-sm leading-relaxed outline-none"
              style={{ color: 'var(--text-primary)' }}
            />

            {busy && (
              <button
                type="button"
                onClick={handleStop}
                disabled={stopping}
                data-testid="chat-stop-btn"
                className="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-xl border px-3 text-xs font-semibold transition-opacity disabled:opacity-50 cursor-pointer"
                style={{
                  backgroundColor: 'var(--signal-red-soft)',
                  borderColor: 'var(--signal-red)',
                  color: 'var(--signal-red)',
                }}
                aria-label="Stop running turn"
              >
                <IconStop size={14} />
                <span className="hidden sm:inline">Stop</span>
              </button>
            )}

            <button
              type="submit"
              disabled={sending || !draftText.trim()}
              data-testid="chat-send-btn"
              data-delivery={busy ? steerModeEffective : 'send'}
              className="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-xl px-3.5 text-xs font-semibold transition-opacity disabled:opacity-45 cursor-pointer"
              style={{
                backgroundColor: 'var(--accent-honey)',
                color: 'var(--accent-honey-contrast)',
              }}
              aria-label={busy ? 'Steer running turn' : 'Send message'}
            >
              <IconSend size={14} />
              <span className="hidden sm:inline">
                {sending ? 'Sending' : busy ? 'Steer' : 'Send'}
              </span>
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
