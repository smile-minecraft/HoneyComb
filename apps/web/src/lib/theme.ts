export type ThemeId = 'midnight-plum-dark' | 'daylight-honeycomb';

const THEME_STORAGE_KEY = 'honeycomb.companion.theme.v1';

export function normalizeThemeId(id?: string | null): ThemeId {
  const normalized = (id ?? '').trim().toLowerCase();
  if (
    normalized === 'daylight-honeycomb' ||
    normalized === 'honeycomb-light' ||
    normalized === 'paper-hive-light'
  ) {
    return 'daylight-honeycomb';
  }
  return 'midnight-plum-dark';
}

export function loadStoredTheme(): ThemeId {
  try {
    const raw = window.localStorage.getItem(THEME_STORAGE_KEY);
    if (raw) return normalizeThemeId(raw);
  } catch {
    // Ignore storage access failures.
  }
  return 'midnight-plum-dark';
}

export function applyTheme(theme: ThemeId): void {
  document.documentElement.setAttribute('data-theme', theme);
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) {
    meta.setAttribute(
      'content',
      theme === 'daylight-honeycomb' ? '#EDE6D8' : '#100E17',
    );
  }
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, theme);
  } catch {
    // Ignore storage write failures.
  }
}
