import type { ThemeId } from '../lib/theme';
import type {
  ConnectionState,
  HealthResult,
  StoredDeviceAuth,
} from '../lib/types';
import {
  IconLink,
  IconLogout,
  IconMoon,
  IconRefresh,
  IconSun,
} from './Icons';

interface ConnectionPanelProps {
  auth: StoredDeviceAuth;
  connectionState: ConnectionState;
  health: HealthResult | null;
  theme: ThemeId;
  onSelectTheme: (theme: ThemeId) => void;
  onReconnect: () => void;
  onRefreshAll: () => void;
  onUnpair: () => void;
}

function statusMeta(state: ConnectionState): {
  label: string;
  color: string;
  soft: string;
} {
  switch (state) {
    case 'connected':
      return {
        label: 'Live Stream Connected',
        color: 'var(--status-success)',
        soft: 'var(--status-success-soft)',
      };
    case 'connecting':
    case 'reconnecting':
      return {
        label: state === 'connecting' ? 'Connecting...' : 'Reconnecting...',
        color: 'var(--accent-honey)',
        soft: 'var(--accent-honey-soft)',
      };
    default:
      return {
        label: 'Disconnected',
        color: 'var(--signal-red)',
        soft: 'var(--signal-red-soft)',
      };
  }
}

export function ConnectionPanel({
  auth,
  connectionState,
  health,
  theme,
  onSelectTheme,
  onReconnect,
  onRefreshAll,
  onUnpair,
}: ConnectionPanelProps) {
  const status = statusMeta(connectionState);

  return (
    <div className="flex-1 overflow-y-auto p-4 sm:p-6" data-testid="connection-panel">
      <div className="mx-auto max-w-2xl space-y-5">
        <div>
          <h2 className="text-base font-semibold m-0">
            Connection & Companion Settings
          </h2>
          <p
            className="mt-1 text-xs m-0"
            style={{ color: 'var(--text-muted)' }}
          >
            Authenticated remote link to honeycombd over same-origin JSON-RPC
            and WebSocket event stream.
          </p>
        </div>

        {/* Status Card */}
        <div
          className="rounded-2xl border p-4 sm:p-5 space-y-4"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-default)',
          }}
        >
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2.5">
              <div
                className="flex h-9 w-9 items-center justify-center rounded-xl"
                style={{ backgroundColor: status.soft, color: status.color }}
              >
                <IconLink size={18} />
              </div>
              <div>
                <div className="text-sm font-semibold">{status.label}</div>
                <div
                  className="font-mono text-[11px]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  {window.location.origin}
                </div>
              </div>
            </div>

            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={onReconnect}
                className="inline-flex items-center gap-1.5 rounded-xl border px-3 py-1.5 text-xs font-medium cursor-pointer"
                style={{
                  backgroundColor: 'var(--bg-elevated)',
                  borderColor: 'var(--border-default)',
                  color: 'var(--text-primary)',
                }}
              >
                <IconRefresh size={13} />
                <span>Reconnect</span>
              </button>
              <button
                type="button"
                onClick={onRefreshAll}
                className="inline-flex items-center gap-1.5 rounded-xl border px-3 py-1.5 text-xs font-medium cursor-pointer"
                style={{
                  backgroundColor: 'var(--bg-canvas)',
                  borderColor: 'var(--border-hairline)',
                  color: 'var(--text-secondary)',
                }}
              >
                <span>Sync State</span>
              </button>
            </div>
          </div>

          <div
            className="grid grid-cols-1 gap-3 rounded-xl border p-3.5 text-xs sm:grid-cols-2"
            style={{
              backgroundColor: 'var(--bg-sidebar)',
              borderColor: 'var(--border-hairline)',
            }}
          >
            <div>
              <div
                className="text-[10px] uppercase tracking-wider"
                style={{ color: 'var(--text-muted)' }}
              >
                Paired Device
              </div>
              <div className="mt-0.5 font-medium">{auth.deviceName}</div>
            </div>
            <div>
              <div
                className="text-[10px] uppercase tracking-wider"
                style={{ color: 'var(--text-muted)' }}
              >
                Device ID
              </div>
              <div className="mt-0.5 font-mono text-[11px] truncate">
                {auth.deviceId}
              </div>
            </div>
            <div>
              <div
                className="text-[10px] uppercase tracking-wider"
                style={{ color: 'var(--text-muted)' }}
              >
                Daemon Version
              </div>
              <div className="mt-0.5 font-mono text-[11px]">
                {health?.version || 'unknown'}{' '}
                {health?.protocolVersion ? `(proto ${health.protocolVersion})` : ''}
              </div>
            </div>
            <div>
              <div
                className="text-[10px] uppercase tracking-wider"
                style={{ color: 'var(--text-muted)' }}
              >
                Boot ID
              </div>
              <div className="mt-0.5 font-mono text-[11px] truncate">
                {health?.bootId || 'pending'}
              </div>
            </div>
          </div>
        </div>

        {/* Theme Switcher */}
        <div
          className="rounded-2xl border p-4 sm:p-5 space-y-3"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-default)',
          }}
        >
          <div className="text-sm font-semibold">Appearance</div>
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <button
              type="button"
              onClick={() => onSelectTheme('midnight-plum-dark')}
              data-testid="theme-option-dark"
              className="flex items-center gap-3 rounded-xl border p-3 text-left transition-colors cursor-pointer"
              style={
                theme === 'midnight-plum-dark'
                  ? {
                      backgroundColor: 'var(--accent-honey-soft)',
                      borderColor: 'var(--accent-honey-border)',
                    }
                  : {
                      backgroundColor: 'var(--bg-sidebar)',
                      borderColor: 'var(--border-hairline)',
                    }
              }
            >
              <IconMoon size={18} style={{ color: 'var(--accent-honey)' }} />
              <div>
                <div className="text-xs font-semibold">Midnight Plum Dark</div>
                <div
                  className="text-[11px]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  Deep plum canvas with amber honey accents
                </div>
              </div>
            </button>

            <button
              type="button"
              onClick={() => onSelectTheme('daylight-honeycomb')}
              data-testid="theme-option-light"
              className="flex items-center gap-3 rounded-xl border p-3 text-left transition-colors cursor-pointer"
              style={
                theme === 'daylight-honeycomb'
                  ? {
                      backgroundColor: 'var(--accent-honey-soft)',
                      borderColor: 'var(--accent-honey-border)',
                    }
                  : {
                      backgroundColor: 'var(--bg-sidebar)',
                      borderColor: 'var(--border-hairline)',
                    }
              }
            >
              <IconSun size={18} style={{ color: 'var(--accent-honey)' }} />
              <div>
                <div className="text-xs font-semibold">Daylight Honeycomb</div>
                <div
                  className="text-[11px]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  Warm parchment surfaces for bright environments
                </div>
              </div>
            </button>
          </div>
        </div>

        {/* Unpair */}
        <div
          className="flex items-center justify-between gap-4 rounded-2xl border p-4 sm:p-5"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-default)',
          }}
        >
          <div>
            <div className="text-sm font-semibold">Disconnect Device</div>
            <div
              className="mt-0.5 text-xs"
              style={{ color: 'var(--text-muted)' }}
            >
              Clears the stored device token from this browser. You can pair
              again anytime with a new one-time code.
            </div>
          </div>
          <button
            type="button"
            onClick={onUnpair}
            data-testid="unpair-btn"
            className="inline-flex shrink-0 items-center gap-1.5 rounded-xl border px-3.5 py-2 text-xs font-semibold cursor-pointer"
            style={{
              backgroundColor: 'var(--signal-red-soft)',
              borderColor: 'var(--signal-red)',
              color: 'var(--signal-red)',
            }}
          >
            <IconLogout size={14} />
            <span>Unpair</span>
          </button>
        </div>
      </div>
    </div>
  );
}
