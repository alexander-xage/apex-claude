import type { UIPrefs, UITheme } from './types';

export const DEFAULT_THEME: UITheme = 'dark-tui';
export const DEFAULT_FONT_SIZE = 13;
export const MIN_FONT_SIZE = 11;
export const MAX_FONT_SIZE = 18;

export const UI_THEMES: readonly UITheme[] = ['dark-tui', 'high-contrast', 'light-tui'] as const;

export const UI_THEME_LABELS: Record<UITheme, string> = {
  'dark-tui': 'Dark TUI',
  'high-contrast': 'High Contrast',
  'light-tui': 'Light TUI',
};

export function isUITheme(value: unknown): value is UITheme {
  return value === 'dark-tui' || value === 'high-contrast' || value === 'light-tui';
}

export function clampFontSize(value: unknown): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    return DEFAULT_FONT_SIZE;
  }
  const rounded = Math.round(value);
  return Math.max(MIN_FONT_SIZE, Math.min(MAX_FONT_SIZE, rounded));
}

export function defaultUIPrefs(): UIPrefs {
  return {
    theme: DEFAULT_THEME,
    fontSize: DEFAULT_FONT_SIZE,
  };
}

export function normalizeUIPrefsValue(raw: unknown): UIPrefs {
  if (typeof raw !== 'object' || raw === null) {
    return defaultUIPrefs();
  }
  const src = raw as Record<string, unknown>;
  return {
    theme: isUITheme(src.theme) ? src.theme : DEFAULT_THEME,
    fontSize: clampFontSize(src.fontSize),
  };
}

/**
 * Applies theme and monospace font-size tokens to the document root via
 * `data-theme` and `--tui-font-size`. Safe no-op in non-DOM environments.
 */
export function applyUIPrefsToDocument(prefs: UIPrefs, root?: HTMLElement | null): void {
  const target =
    root ?? (typeof document !== 'undefined' ? document.documentElement : null);
  if (!target) {
    return;
  }
  const normalized = normalizeUIPrefsValue(prefs);
  target.dataset.theme = normalized.theme;
  target.style.setProperty('--tui-font-size', `${normalized.fontSize}px`);
}
