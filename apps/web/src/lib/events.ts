import type { ConnectionState, GatewayEvent } from './types';

const FRAME_AUTH_REFUSED_CLOSE_CODE = 4401;
const MIN_RECONNECT_MS = 1000;
const MAX_RECONNECT_MS = 15000;

/**
 * Matches pkg/protocol.ShouldResetEventCursor semantics: returns true only when
 * both boot IDs are known and differ, indicating the daemon restarted and
 * sequence numbers must be rewound to zero.
 */
export function shouldResetEventCursor(
  knownBootId: string,
  observedBootId: string,
): boolean {
  if (!knownBootId || !observedBootId) {
    return false;
  }
  return knownBootId !== observedBootId;
}

export interface EventStreamCallbacks {
  onEvent: (event: GatewayEvent) => void;
  onStateChange: (state: ConnectionState) => void;
  onCursorReset: (nextBootId: string) => void;
  onUnauthorized: () => void;
  probeBootId?: () => Promise<string | null>;
}

/**
 * Browser WebSocket event stream for honeycombd's /ws?auth=frame endpoint.
 * Performs the first-frame JSON token handshake, tracks bootId/lastSeq, and
 * rewinds the cursor to zero whenever the daemon restarts with a new bootId.
 */
export class GatewayEventStream {
  private readonly token: string;
  private readonly callbacks: EventStreamCallbacks;
  private ws: WebSocket | null = null;
  private lastSeq = 0;
  private bootId = '';
  private stopped = false;
  private attempt = 0;
  private connectId = 0;
  private reconnectTimer: number | null = null;
  private authed = false;
  private readonly handleOnline = () => this.retryNow();
  private readonly handleVisibility = () => {
    if (document.visibilityState === 'visible') {
      this.retryNow();
    }
  };

  constructor(token: string, callbacks: EventStreamCallbacks, initialSeq = 0) {
    this.token = token;
    this.callbacks = callbacks;
    this.lastSeq = Math.max(0, initialSeq);
  }

  observeBootId(observedBootId?: string | null): void {
    const next = (observedBootId ?? '').trim();
    if (!next) return;
    if (shouldResetEventCursor(this.bootId, next)) {
      this.bootId = next;
      this.lastSeq = 0;
      this.callbacks.onCursorReset(next);
      return;
    }
    if (!this.bootId) {
      this.bootId = next;
    }
  }

  start(): void {
    this.stopped = false;
    window.addEventListener('online', this.handleOnline);
    document.addEventListener('visibilitychange', this.handleVisibility);
    void this.connect();
  }

  stop(): void {
    this.stopped = true;
    this.connectId += 1;
    window.removeEventListener('online', this.handleOnline);
    document.removeEventListener('visibilitychange', this.handleVisibility);
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.ws) {
      try {
        this.ws.close(1000, 'client closed');
      } catch {
        // Ignore socket close races.
      }
      this.ws = null;
    }
  }

  retryNow(): void {
    if (this.stopped) return;
    if (
      this.ws &&
      (this.ws.readyState === WebSocket.OPEN ||
        this.ws.readyState === WebSocket.CONNECTING)
    ) {
      return;
    }
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.attempt = 0;
    void this.connect();
  }

  private buildSocketURL(): string {
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const params = new URLSearchParams({ auth: 'frame' });
    if (this.lastSeq > 0) {
      params.set('last_seq', String(this.lastSeq));
    }
    return `${proto}//${window.location.host}/ws?${params.toString()}`;
  }

  private async connect(): Promise<void> {
    if (this.stopped) return;
    const seq = ++this.connectId;
    this.authed = false;
    this.callbacks.onStateChange(
      this.attempt === 0 ? 'connecting' : 'reconnecting',
    );

    // Before reconnecting with a non-zero cursor, probe the daemon's current
    // bootId so a restart that already advanced past lastSeq still rewinds to 0.
    if (this.lastSeq > 0 && this.callbacks.probeBootId) {
      try {
        const observed = await this.callbacks.probeBootId();
        if (this.stopped || this.connectId !== seq) return;
        if (observed && shouldResetEventCursor(this.bootId, observed)) {
          this.bootId = observed;
          this.lastSeq = 0;
          this.callbacks.onCursorReset(observed);
        } else if (observed && !this.bootId) {
          this.bootId = observed;
        }
      } catch {
        if (this.stopped || this.connectId !== seq) return;
        // Proceed to open WebSocket; close/error handler will back off if down.
      }
    }

    if (this.stopped || this.connectId !== seq) return;

    let socket: WebSocket;
    try {
      socket = new WebSocket(this.buildSocketURL());
    } catch {
      this.scheduleReconnect();
      return;
    }
    this.ws = socket;

    socket.addEventListener('open', () => {
      if (this.ws !== socket || this.stopped) return;
      try {
        socket.send(JSON.stringify({ type: 'auth', token: this.token }));
      } catch {
        socket.close();
      }
    });

    socket.addEventListener('message', (msg) => {
      if (this.ws !== socket || this.stopped) return;
      if (typeof msg.data !== 'string') return;
      let parsed: Record<string, unknown>;
      try {
        parsed = JSON.parse(msg.data) as Record<string, unknown>;
      } catch {
        return;
      }

      if (!this.authed) {
        if (parsed.type === 'auth' && parsed.ok === true) {
          this.authed = true;
          this.attempt = 0;
          this.callbacks.onStateChange('connected');
        }
        return;
      }

      const ev = parsed as unknown as GatewayEvent;
      if (typeof ev.type !== 'string') return;

      if (ev.bootId) {
        if (shouldResetEventCursor(this.bootId, ev.bootId)) {
          this.bootId = ev.bootId;
          this.lastSeq = 0;
          this.callbacks.onCursorReset(ev.bootId);
          // If the first event seen from the new boot already skipped earlier
          // sequence numbers, reconnect from last_seq=0 to replay them all.
          if (typeof ev.seq === 'number' && ev.seq > 1) {
            this.ws = null;
            try {
              socket.close(1000, 'bootId changed; rewinding cursor');
            } catch {
              // Ignore close errors.
            }
            this.attempt = 0;
            void this.connect();
            return;
          }
        } else if (!this.bootId) {
          this.bootId = ev.bootId;
        }
      }

      if (typeof ev.seq === 'number' && ev.seq > this.lastSeq) {
        this.lastSeq = ev.seq;
      }

      this.callbacks.onEvent(ev);
    });

    socket.addEventListener('close', (ev) => {
      if (this.ws === socket) {
        this.ws = null;
      } else {
        return;
      }
      if (this.stopped) return;

      if (ev.code === FRAME_AUTH_REFUSED_CLOSE_CODE) {
        this.stopped = true;
        this.callbacks.onStateChange('unauthorized');
        this.callbacks.onUnauthorized();
        return;
      }

      this.scheduleReconnect();
    });

    socket.addEventListener('error', () => {
      // The close event always follows an error and handles reconnection.
    });
  }

  private scheduleReconnect(): void {
    if (this.stopped) return;
    this.callbacks.onStateChange('reconnecting');
    const delay = Math.min(
      MAX_RECONNECT_MS,
      MIN_RECONNECT_MS * Math.pow(2, Math.min(this.attempt, 4)),
    );
    this.attempt += 1;
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      void this.connect();
    }, delay);
  }
}
