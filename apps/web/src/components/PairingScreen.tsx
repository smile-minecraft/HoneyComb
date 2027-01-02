import { useEffect, useState, type FormEvent } from 'react';
import { defaultDeviceName } from '../lib/auth';
import type { GatewayClient } from '../lib/gateway';
import type { ThemeId } from '../lib/theme';
import type { PairingResult, PingResult } from '../lib/types';
import {
  IconAlert,
  IconHoneycomb,
  IconKey,
  IconMoon,
  IconSun,
} from './Icons';

interface PairingScreenProps {
  gateway: GatewayClient;
  theme: ThemeId;
  onToggleTheme: () => void;
  onPaired: (result: PairingResult) => void;
  initialNotice?: string | null;
}

export function PairingScreen({
  gateway,
  theme,
  onToggleTheme,
  onPaired,
  initialNotice,
}: PairingScreenProps) {
  const [code, setCode] = useState('');
  const [deviceName, setDeviceName] = useState(() => defaultDeviceName());
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(initialNotice ?? null);
  const [health, setHealth] = useState<PingResult | null>(null);
  const [healthError, setHealthError] = useState<string | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    gateway
      .healthz(controller.signal)
      .then((res) => {
        setHealth(res);
        setHealthError(null);
      })
      .catch((err) => {
        if (err instanceof DOMException && err.name === 'AbortError') return;
        setHealthError('Gateway unreachable');
      });
    return () => controller.abort();
  }, [gateway]);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    const trimmed = code.trim();
    if (!trimmed) {
      setError('Enter the one-time pairing code shown by honeycombd.');
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const result = await gateway.pair(trimmed, deviceName);
      onPaired(result);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Pairing failed');
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      className="flex min-h-full flex-col items-center justify-center px-4 py-8"
      style={{ backgroundColor: 'var(--bg-canvas)' }}
    >
      <div className="fixed right-4 top-4">
        <button
          type="button"
          onClick={onToggleTheme}
          data-testid="theme-toggle"
          className="inline-flex items-center gap-2 rounded-xl border px-3 py-2 text-xs font-medium transition-colors cursor-pointer"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-default)',
            color: 'var(--text-secondary)',
          }}
          aria-label="Toggle color theme"
        >
          {theme === 'midnight-plum-dark' ? (
            <>
              <IconSun size={15} />
              <span>Daylight</span>
            </>
          ) : (
            <>
              <IconMoon size={15} />
              <span>Midnight Plum</span>
            </>
          )}
        </button>
      </div>

      <div
        className="w-full max-w-md rounded-2xl border p-6 sm:p-8"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-default)',
          boxShadow: 'var(--shadow-elevated)',
        }}
      >
        <div className="mb-6 flex items-center gap-3.5">
          <div
            className="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl border"
            style={{
              backgroundColor: 'var(--accent-honey-soft)',
              borderColor: 'var(--accent-honey-border)',
              color: 'var(--accent-honey)',
            }}
          >
            <IconHoneycomb size={22} />
          </div>
          <div className="min-w-0">
            <h1 className="text-lg font-semibold tracking-tight m-0">
              HoneyComb Companion
            </h1>
            <p className="mt-0.5 text-xs m-0" style={{ color: 'var(--text-muted)' }}>
              Pair this browser with your local honeycombd gateway
            </p>
          </div>
        </div>

        <div
          className="mb-5 flex items-center justify-between rounded-xl border px-3.5 py-2.5 text-xs"
          style={{
            backgroundColor: 'var(--bg-sidebar)',
            borderColor: 'var(--border-hairline)',
          }}
        >
          <span style={{ color: 'var(--text-secondary)' }}>Gateway Origin</span>
          <div className="flex items-center gap-2 min-w-0">
            <span
              className="h-2 w-2 shrink-0 rounded-full"
              style={{
                backgroundColor: health?.ok
                  ? 'var(--status-success)'
                  : healthError
                    ? 'var(--signal-red)'
                    : 'var(--accent-honey)',
              }}
            />
            <span
              className="truncate font-mono text-[11px]"
              style={{ color: 'var(--text-primary)' }}
            >
              {window.location.host}
            </span>
          </div>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label
              htmlFor="pairing-code"
              className="mb-1.5 block text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              One-Time Pairing Code
            </label>
            <div className="relative">
              <div
                className="pointer-events-none absolute inset-y-0 left-3 flex items-center"
                style={{ color: 'var(--text-muted)' }}
              >
                <IconKey size={15} />
              </div>
              <input
                id="pairing-code"
                data-testid="pairing-code-input"
                type="text"
                autoComplete="one-time-code"
                spellCheck={false}
                placeholder="Paste pairing code from Studio or hc"
                value={code}
                onChange={(e) => setCode(e.target.value)}
                className="w-full rounded-xl border py-2.5 pl-9 pr-3 font-mono text-sm outline-none transition-colors"
                style={{
                  backgroundColor: 'var(--bg-canvas)',
                  borderColor: 'var(--border-default)',
                  color: 'var(--text-primary)',
                }}
              />
            </div>
          </div>

          <div>
            <label
              htmlFor="device-name"
              className="mb-1.5 block text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              Device Name
            </label>
            <input
              id="device-name"
              data-testid="device-name-input"
              type="text"
              placeholder="e.g. Pixel 9 Browser"
              value={deviceName}
              onChange={(e) => setDeviceName(e.target.value)}
              className="w-full rounded-xl border px-3 py-2.5 text-sm outline-none transition-colors"
              style={{
                backgroundColor: 'var(--bg-canvas)',
                borderColor: 'var(--border-default)',
                color: 'var(--text-primary)',
              }}
            />
          </div>

          {error && (
            <div
              role="alert"
              data-testid="pairing-error"
              className="flex items-start gap-2 rounded-xl border px-3 py-2.5 text-xs"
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
              <span>{error}</span>
            </div>
          )}

          <button
            type="submit"
            disabled={submitting}
            data-testid="pair-submit-btn"
            className="w-full rounded-xl px-4 py-2.5 text-sm font-semibold transition-opacity disabled:opacity-60 cursor-pointer"
            style={{
              backgroundColor: 'var(--accent-honey)',
              color: 'var(--accent-honey-contrast)',
            }}
          >
            {submitting ? 'Pairing...' : 'Pair Device'}
          </button>
        </form>

        <p
          className="mt-5 text-[11px] leading-relaxed m-0"
          style={{ color: 'var(--text-muted)' }}
        >
          Your pairing code is exchanged once over same-origin JSON-RPC for a
          scoped device token. Privileged host actions remain locked to the
          local socket.
        </p>
      </div>
    </div>
  );
}
