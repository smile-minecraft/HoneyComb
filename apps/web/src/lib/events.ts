import type { ConnectionState, GatewayEvent } from './types';

const FRAME_AUTH_REFUSED_CLOSE_CODE = 4401;
const MIN_RECONNECT_MS = 1000;
const MAX_RECONNECT_MS = 15000;

export interface EventStreamCallbacks {
  onEvent: (event: GatewayEvent) => void;
  onStateChange: (state: ConnectionState) => void;
  onCursorReset: (nextBootId: string) => void;
  onUnauthorized: () => void;
}

/**
 * Browser WebSocket event stream for honeycombd's /ws?auth=frame endpoint.
 * Performs the first-frame JSON token handshake, tracks bootId/lastSeq, and
 * reconnects with exponential backoff when the socket drops.
 */
export class GatewayEventStream {
  private readonly token: string;
  private readonly callbacks: EventStreamCallbacks;
  private ws: WebSocket | null = null;
  private lastSeq = 0;
  private bootId = '';
  private stopped = false;
  private attempt = 0;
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

  start(): void {
    this.stopped = false;
    window.addEventListener('online', this.handleOnline);
    document.addEventListener('visibilitychange', this.handleVisibility);
    this.connect();
  }

  stop(): void {
    this.stopped = true;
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
    if (this.ws && (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING)) {
      return;
    }
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.attempt = 0;
    this.connect();
  }

  private buildSocketURL(): string {
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const params = new URLSearchParams({ auth: 'frame' });
    if (this.lastSeq > 0) {
      params.set('last_seq', String(this.lastSeq));
    }
    return `${proto}//${window.location.host}/ws?${params.toString()}`;
  }

  private connect(): void {
    if (this.stopped) return;
    this.authed = false;
    this.callbacks.onStateChange(this.attempt === 0 ? 'connecting' : 'reconnecting');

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
        if (this.bootId && this.bootId !== ev.bootId) {
          this.bootId = ev.bootId;
          this.lastSeq = ev.seq || 0;
          this.callbacks.onCursorReset(ev.bootId);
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
      this.connect();
    }, delay);
  }
}
