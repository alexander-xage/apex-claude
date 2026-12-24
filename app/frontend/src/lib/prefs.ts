import type {
  ACPUIPrefs,
  SidebarPlacement,
  SidebarSectionId,
  SidebarSide,
  UIPrefs,
  UITheme,
} from './types';

export const SIDEBAR_SECTIONS: readonly SidebarSectionId[] = [
  'workspaces',
  'threads',
  'apex',
  'windows',
] as const;

export const SIDEBAR_SECTION_LABELS: Record<SidebarSectionId, string> = {
  workspaces: 'Workspaces',
  threads: 'Threads',
  apex: 'Apex (Ledger / Workers / Skills)',
  windows: 'Windows',
};

export function defaultSidebarPlacement(): SidebarPlacement {
  return {
    workspaces: 'left',
    threads: 'left',
    apex: 'right',
    windows: 'right',
  };
}

function normalizeSidebarSide(v: unknown, fallback: SidebarSide): SidebarSide {
  return v === 'left' || v === 'right' ? v : fallback;
}

export function normalizeSidebarPlacement(raw: unknown): SidebarPlacement {
  const def = defaultSidebarPlacement();
  if (typeof raw !== 'object' || raw === null) {
    return def;
  }
  const src = raw as Record<string, unknown>;
  return {
    workspaces: normalizeSidebarSide(src.workspaces, def.workspaces),
    threads: normalizeSidebarSide(src.threads, def.threads),
    apex: normalizeSidebarSide(src.apex, def.apex),
    windows: normalizeSidebarSide(src.windows, def.windows),
  };
}

export const DEFAULT_THEME: UITheme = 'dark-tui';
export const DEFAULT_FONT_SIZE = 13;
export const MIN_FONT_SIZE = 11;
export const MAX_FONT_SIZE = 18;

export const DEFAULT_UI_SCALE = 1;
export const MIN_UI_SCALE = 0.75;
export const MAX_UI_SCALE = 2.5;
export const UI_SCALE_STEPS: readonly number[] = [
  0.75, 0.9, 1, 1.15, 1.25, 1.5, 1.75, 2, 2.25, 2.5,
] as const;
export const UI_SCALE_PRESETS: readonly number[] = [1, 1.25, 1.5, 1.75, 2] as const;

export const UI_THEMES: readonly UITheme[] = [
  'dark-tui',
  'midnight-black',
  'high-contrast',
  'tokyo-night',
  'gruvbox-dark',
  'nord',
  'catppuccin-mocha',
  'light-tui',
  'solarized-light',
] as const;

export const UI_THEME_LABELS: Record<UITheme, string> = {
  'dark-tui': 'Dark TUI',
  'midnight-black': 'Midnight Black',
  'high-contrast': 'High Contrast',
  'tokyo-night': 'Tokyo Night',
  'gruvbox-dark': 'Gruvbox Dark',
  nord: 'Nord',
  'catppuccin-mocha': 'Catppuccin',
  'light-tui': 'Light TUI',
  'solarized-light': 'Solarized Light',
};

export interface UIThemeMeta {
  label: string;
  scheme: 'dark' | 'light';
  swatches: [string, string, string];
}

export const UI_THEME_META: Record<UITheme, UIThemeMeta> = {
  'dark-tui': { label: 'Dark TUI', scheme: 'dark', swatches: ['#0b0c0f', '#eceef2', '#5e9eff'] },
  'midnight-black': {
    label: 'Midnight Black',
    scheme: 'dark',
    swatches: ['#000000', '#ffffff', '#737373'],
  },
  'high-contrast': {
    label: 'High Contrast',
    scheme: 'dark',
    swatches: ['#000000', '#ffffff', '#79c0ff'],
  },
  'tokyo-night': {
    label: 'Tokyo Night',
    scheme: 'dark',
    swatches: ['#1a1b26', '#c0caf5', '#7aa2f7'],
  },
  'gruvbox-dark': {
    label: 'Gruvbox Dark',
    scheme: 'dark',
    swatches: ['#1d2021', '#ebdbb2', '#fabd2f'],
  },
  nord: { label: 'Nord', scheme: 'dark', swatches: ['#2e3440', '#eceff4', '#88c0d0'] },
  'catppuccin-mocha': {
    label: 'Catppuccin',
    scheme: 'dark',
    swatches: ['#1e1e2e', '#cdd6f4', '#cba6f7'],
  },
  'light-tui': { label: 'Light TUI', scheme: 'light', swatches: ['#fafafa', '#14171f', '#0969da'] },
  'solarized-light': {
    label: 'Solarized Light',
    scheme: 'light',
    swatches: ['#fdf6e3', '#073642', '#268bd2'],
  },
};

export function isUITheme(value: unknown): value is UITheme {
  return typeof value === 'string' && (UI_THEMES as readonly string[]).includes(value);
}

export function clampFontSize(value: unknown): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    return DEFAULT_FONT_SIZE;
  }
  const rounded = Math.round(value);
  return Math.max(MIN_FONT_SIZE, Math.min(MAX_FONT_SIZE, rounded));
}

export function clampUIScale(value: unknown): number {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0) {
    return DEFAULT_UI_SCALE;
  }
  const rounded = Math.round(value * 100) / 100;
  return Math.max(MIN_UI_SCALE, Math.min(MAX_UI_SCALE, rounded));
}

export function stepUIScale(current: number, direction: 1 | -1): number {
  const cur = clampUIScale(current);
  if (direction > 0) {
    const next = UI_SCALE_STEPS.find((s) => s > cur + 0.001);
    return next ?? MAX_UI_SCALE;
  }
  for (let i = UI_SCALE_STEPS.length - 1; i >= 0; i--) {
    if (UI_SCALE_STEPS[i] < cur - 0.001) {
      return UI_SCALE_STEPS[i];
    }
  }
  return MIN_UI_SCALE;
}

export function formatUIScalePercent(scale: number): string {
  return `${Math.round(clampUIScale(scale) * 100)}%`;
}

export function defaultUIPrefs(): UIPrefs {
  return {
    theme: DEFAULT_THEME,
    fontSize: DEFAULT_FONT_SIZE,
    uiScale: DEFAULT_UI_SCALE,
    showSystemLogs: false,
    defaultHarness: '',
    leftSidebarCollapsed: false,
    rightSidebarCollapsed: false,
    sidebarPlacement: defaultSidebarPlacement(),
  };
}

export function normalizeACPPrefs(raw: unknown): Record<string, ACPUIPrefs> | undefined {
  if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) {
    return undefined;
  }
  const out: Record<string, ACPUIPrefs> = {};
  for (const [key, val] of Object.entries(raw as Record<string, unknown>)) {
    const id = key.trim();
    if (!id || typeof val !== 'object' || val === null || Array.isArray(val)) continue;
    const src = val as Record<string, unknown>;
    const entry: ACPUIPrefs = {};
    if (typeof src.defaultModel === 'string' && src.defaultModel.trim()) {
      entry.defaultModel = src.defaultModel.trim();
    }
    if (typeof src.defaultEffort === 'string' && src.defaultEffort.trim()) {
      entry.defaultEffort = src.defaultEffort.trim().toLowerCase();
    }
    if (typeof src.showThoughts === 'boolean') {
      entry.showThoughts = src.showThoughts;
    }
    if (src.autoExpandTools === true) {
      entry.autoExpandTools = true;
    }
    if (src.ultracode === true) {
      entry.ultracode = true;
    }
    if (src.midRunDelivery === 'queue' || src.midRunDelivery === 'steer') {
      entry.midRunDelivery = src.midRunDelivery;
    }
    if (Object.keys(entry).length > 0) {
      out[id] = entry;
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

export function normalizeUIPrefsValue(raw: unknown): UIPrefs {
  if (typeof raw !== 'object' || raw === null) {
    return defaultUIPrefs();
  }
  const src = raw as Record<string, unknown>;
  const acpPrefs = normalizeACPPrefs(src.acpPrefs);
  const out: UIPrefs = {
    theme: isUITheme(src.theme) ? src.theme : DEFAULT_THEME,
    fontSize: clampFontSize(src.fontSize),
    uiScale: clampUIScale(src.uiScale),
    showSystemLogs: Boolean(src.showSystemLogs),
    defaultHarness: typeof src.defaultHarness === 'string' ? src.defaultHarness.trim() : '',
    leftSidebarCollapsed: Boolean(src.leftSidebarCollapsed),
    rightSidebarCollapsed: Boolean(src.rightSidebarCollapsed),
    sidebarPlacement: normalizeSidebarPlacement(src.sidebarPlacement),
  };
  if (typeof src.defaultProjectsDir === 'string' && src.defaultProjectsDir.trim()) {
    out.defaultProjectsDir = src.defaultProjectsDir.trim();
  }
  if (typeof src.defaultOffloadRoot === 'string' && src.defaultOffloadRoot.trim()) {
    out.defaultOffloadRoot = src.defaultOffloadRoot.trim();
  }
  if (acpPrefs) {
    out.acpPrefs = acpPrefs;
  }
  return out;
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
  const scale = clampUIScale(normalized.uiScale);
  // Freeze macOS unified traffic-light inset (82pt), topbar height (48pt, vertically aligned with
  // MacTitleBarHiddenInsetUnified traffic lights), square tab height (36pt, 150% of 24pt),
  // font size, padding, corner radius, and icon sizes in native OS points regardless of WebView zoom (0.75x - 2.5x).
  const macInsetPx = (82 / scale).toFixed(2);
  const topbarHeightPx = (48 / scale).toFixed(2);
  const topbarPillPx = (36 / scale).toFixed(2);
  const topbarFontPx = (13.5 / scale).toFixed(2);
  const topbarGapPx = (8 / scale).toFixed(2);
  const topbarPadXPx = (12 / scale).toFixed(2);
  const topbarIconPx = (18 / scale).toFixed(2);
  const topbarRadiusPx = (7 / scale).toFixed(2);
  const meta = UI_THEME_META[normalized.theme];
  target.dataset.theme = normalized.theme;
  target.dataset.colorScheme = meta.scheme;
  target.style.colorScheme = meta.scheme;
  target.style.setProperty('--tui-font-size', `${normalized.fontSize}px`);
  target.style.setProperty('--mac-traffic-inset', `${macInsetPx}px`);
  target.style.setProperty('--topbar-min-height', `${topbarHeightPx}px`);
  target.style.setProperty('--topbar-pill-height', `${topbarPillPx}px`);
  target.style.setProperty('--topbar-font-size', `${topbarFontPx}px`);
  target.style.setProperty('--topbar-gap', `${topbarGapPx}px`);
  target.style.setProperty('--topbar-pad-x', `${topbarPadXPx}px`);
  target.style.setProperty('--topbar-icon-size', `${topbarIconPx}px`);
  target.style.setProperty('--topbar-radius', `${topbarRadiusPx}px`);

  const doc = target.ownerDocument ?? (typeof document !== 'undefined' ? document : null);
  if (doc && typeof doc.querySelector === 'function') {
    const themeColorMeta = doc.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
    if (themeColorMeta) {
      themeColorMeta.content = meta.swatches[0];
    }
  }
}
