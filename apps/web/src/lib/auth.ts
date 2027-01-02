import type { StoredDeviceAuth } from './types';

const AUTH_STORAGE_KEY = 'honeycomb.companion.deviceAuth.v1';

export function loadDeviceAuth(): StoredDeviceAuth | null {
  try {
    const raw = window.localStorage.getItem(AUTH_STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<StoredDeviceAuth>;
    if (!parsed.token || !parsed.deviceId) return null;
    return {
      token: parsed.token,
      deviceId: parsed.deviceId,
      deviceName: parsed.deviceName || 'Web Companion',
      pairedAt: parsed.pairedAt || new Date().toISOString(),
    };
  } catch {
    return null;
  }
}

export function saveDeviceAuth(auth: StoredDeviceAuth): void {
  try {
    window.localStorage.setItem(AUTH_STORAGE_KEY, JSON.stringify(auth));
  } catch {
    // Storage quota or private browsing restriction; keep session active in memory.
  }
}

export function clearDeviceAuth(): void {
  try {
    window.localStorage.removeItem(AUTH_STORAGE_KEY);
  } catch {
    // Ignore storage cleanup errors.
  }
}

export function defaultDeviceName(): string {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent : '';
  if (/iPhone/i.test(ua)) return 'iPhone Web';
  if (/iPad/i.test(ua)) return 'iPad Web';
  if (/Android/i.test(ua)) return 'Android Web';
  if (/Macintosh|Mac OS X/i.test(ua)) return 'Mac Browser';
  if (/Windows/i.test(ua)) return 'Windows Browser';
  return 'Web Companion';
}
