<script lang="ts">
  import { formatError, type BackendClient } from './backend';
  import type {
    BrowserConsoleEntry,
    BrowserDOMRef,
    BrowserInputMode,
    BrowserNetworkEntry,
    BrowserScreenshotResult,
    BrowserTabInfo,
  } from './types';

  interface Props {
    client: BackendClient;
    tabId: string;
    windowId?: string;
    overlaySuppressed?: boolean;
    isActiveTab?: boolean;
    focused?: boolean;
    uiScale?: number;
    onLabelChange?: (label: string) => void;
    onReopenTab?: (newTab: BrowserTabInfo) => void;
  }

  let {
    client,
    tabId,
    windowId = 'main',
    overlaySuppressed = false,
    isActiveTab = true,
    focused = false,
    uiScale = 1,
    onLabelChange,
    onReopenTab,
  }: Props = $props();

  type InspectorTab = 'refs' | 'network' | 'console' | 'snapshot';

  interface LiveCodeEntry {
    code: string;
    expiresInSeconds: number;
    period: number;
    fetchedAtMs: number;
    error?: string;
  }

  let tab = $state<BrowserTabInfo | null>(null);
  let hasHydratedTab = $state(false);
  let urlInputEl = $state<HTMLInputElement | null>(null);
  let urlDraft = $state('');
  let urlFocused = $state(false);
  let autoFocusedBlankTabId = '';
  let navigating = $state(false);
  let actionBusy = $state(false);
  let paneError = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let noticeTimer: ReturnType<typeof setTimeout> | null = null;
  let tabNotFound = $state(false);

  // Human handoff state (kept in sync with tab.state + onBrowserHumanRequired)
  let humanBannerReason = $state('');

  // Vault autofill popover & live TOTP state (fetched ONLY while popover is open)
  let vaultPopoverOpen = $state(false);
  let vaultPopoverEl = $state<HTMLDivElement | null>(null);
  let liveCodes = $state<Record<string, LiveCodeEntry>>({});
  let nowMs = $state(Date.now());
  const fetchingCodeIds = new Set<string>();

  // Native embedded CEF viewport slot & collapsible Agent Inspector drawer
  let slotEl = $state<HTMLDivElement | null>(null);
  let inspectorOpen = $state(false);

  // Inspector tabs (full-pane when external CDP/Gecko; collapsible drawer when embedded CEF)
  let activeTab = $state<InspectorTab>('refs');
  let inspectorLoading = $state(false);
  let refSearch = $state('');

  // Inspector data
  let refs = $state<BrowserDOMRef[]>([]);
  let snapshotEpoch = $state(0);
  let networkEntries = $state<BrowserNetworkEntry[]>([]);
  let consoleEntries = $state<BrowserConsoleEntry[]>([]);

  // On-demand static redacted page snapshot (NEVER polled or auto-captured)
  let capturedSnapshot = $state<BrowserScreenshotResult | null>(null);
  let capturedAt = $state<string>('');
  let capturingSnapshot = $state(false);

  let isEmbedded = $derived(Boolean(tab?.embedded));
  let effectiveUrl = $derived(tab?.committedUrl || tab?.url || '');
  let inputMode = $derived<BrowserInputMode>(tab?.inputMode ?? 'agent');
  let isAwaitingHuman = $derived(tab?.state === 'awaiting_human' || Boolean(humanBannerReason));
  let activeHumanReason = $derived(
    tab?.humanReason || humanBannerReason || 'Verification or SSO required',
  );
  let vaultMatches = $derived(tab?.vaultMatches ?? []);
  let passwordMatches = $derived(vaultMatches.filter((m) => m.kind === 'password'));
  let authCodeMatches = $derived(vaultMatches.filter((m) => m.kind === 'auth_code'));

  let engineLabel = $derived.by(() => {
    const raw = (tab?.engine || '').toLowerCase();
    if (raw.includes('gecko') || raw.includes('firefox')) return 'Gecko';
    if (raw.includes('mock')) return 'Mock';
    if (raw.includes('chromium') || raw.includes('chrome') || raw.includes('cef')) {
      return 'Chromium';
    }
    return tab?.engine ? tab.engine : 'Chromium';
  });

  let browserWindowLabel = $derived(engineLabel === 'Gecko' ? 'Gecko' : 'Chromium');
  let focusButtonLabel = $derived(`Focus ${browserWindowLabel}`);

  let urlSecurity = $derived.by(
    (): { glyph: string; kind: 'https' | 'local' | 'http' | 'blank'; title: string } => {
      const u = effectiveUrl.trim().toLowerCase();
      if (!u || u === 'about:blank') {
        return { glyph: '○', kind: 'blank', title: 'Empty page' };
      }
      if (u.startsWith('https://')) {
        return { glyph: '🔒', kind: 'https', title: 'HTTPS secure origin' };
      }
      if (
        u.startsWith('http://127.0.0.1') ||
        u.startsWith('http://localhost') ||
        u.startsWith('http://[::1]')
      ) {
        return { glyph: '⌂', kind: 'local', title: 'Local loopback origin' };
      }
      return {
        glyph: '⚠',
        kind: 'http',
        title: 'Insecure HTTP origin (Vault autofill disabled)',
      };
    },
  );

  let filteredRefs = $derived.by(() => {
    const q = refSearch.trim().toLowerCase();
    if (!q) return refs;
    return refs.filter((r) => {
      const hay = [
        r.ref,
        r.role,
        r.tag,
        r.inputType ?? '',
        r.name ?? '',
        r.label ?? '',
        r.text ?? '',
        r.placeholder ?? '',
      ]
        .join(' ')
        .toLowerCase();
      return hay.includes(q);
    });
  });

  let blockedNetworkCount = $derived(networkEntries.filter((n) => n.blocked).length);
  let errorConsoleCount = $derived(
    consoleEntries.filter((c) => c.level.toLowerCase() === 'error').length,
  );

  let snapshotImageSrc = $derived.by(() => {
    if (!capturedSnapshot?.dataBase64) return '';
    const rawMime = (capturedSnapshot.mimeType || 'image/png').toLowerCase().trim();
    const safeMime =
      rawMime === 'image/png' || rawMime === 'image/jpeg' || rawMime === 'image/webp'
        ? rawMime
        : 'image/png';
    return `data:${safeMime};base64,${capturedSnapshot.dataBase64}`;
  });

  let sessionStatus = $derived.by((): { kind: 'live' | 'closed' | 'crashed'; label: string } => {
    if (tabNotFound || tab?.state === 'closed') {
      return { kind: 'closed', label: 'Closed' };
    }
    if (tab?.state === 'crashed') {
      return { kind: 'crashed', label: 'Crashed' };
    }
    return { kind: 'live', label: `Live in ${browserWindowLabel} window` };
  });

  function showNotice(msg: string): void {
    notice = msg;
    paneError = null;
    if (noticeTimer) clearTimeout(noticeTimer);
    noticeTimer = setTimeout(() => {
      if (notice === msg) notice = null;
      noticeTimer = null;
    }, 3200);
  }

  function normalizeUserUrl(raw: string): string {
    const trimmed = raw.trim();
    if (!trimmed) return '';
    if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed) || trimmed.startsWith('about:')) {
      return trimmed;
    }
    if (/^(localhost|127\.0\.0\.1|\[::1\])(:\d+)?(\/|$)/i.test(trimmed)) {
      return `http://${trimmed}`;
    }
    return `https://${trimmed}`;
  }

  function formatTimestamp(raw: string): string {
    if (!raw) return '—';
    const d = new Date(raw);
    if (Number.isNaN(d.getTime())) return raw;
    const hh = String(d.getHours()).padStart(2, '0');
    const mm = String(d.getMinutes()).padStart(2, '0');
    const ss = String(d.getSeconds()).padStart(2, '0');
    return `${hh}:${mm}:${ss}`;
  }

  function formatTotpCode(code: string): string {
    const clean = code.replace(/\s+/g, '');
    if (clean.length === 6) return `${clean.slice(0, 3)} ${clean.slice(3)}`;
    if (clean.length === 8) return `${clean.slice(0, 4)} ${clean.slice(4)}`;
    return clean;
  }

  function extractHost(entry: BrowserNetworkEntry): string {
    if (entry.host) return entry.host;
    try {
      return new URL(entry.url).host;
    } catch {
      return '';
    }
  }

  function remainingSecondsFor(entry: LiveCodeEntry | undefined, currentMs: number): number {
    if (!entry || !entry.code) return 0;
    const elapsedSec = Math.max(0, (currentMs - entry.fetchedAtMs) / 1000);
    return Math.max(0, Math.ceil(entry.expiresInSeconds - elapsedSec));
  }

  async function fetchLiveCode(id: string): Promise<void> {
    if (!id || !vaultPopoverOpen || fetchingCodeIds.has(id)) return;
    fetchingCodeIds.add(id);
    try {
      const res = await client.getLiveAuthCode(id);
      if (!vaultPopoverOpen) return;
      liveCodes = {
        ...liveCodes,
        [id]: {
          code: res.code,
          expiresInSeconds: res.expiresInSeconds,
          period: res.period > 0 ? res.period : 30,
          fetchedAtMs: Date.now(),
        },
      };
    } catch (err) {
      if (!vaultPopoverOpen) return;
      liveCodes = {
        ...liveCodes,
        [id]: {
          code: '',
          expiresInSeconds: 0,
          period: 30,
          fetchedAtMs: Date.now(),
          error: formatError(err),
        },
      };
    } finally {
      fetchingCodeIds.delete(id);
    }
  }

  function applyTabInfo(next: BrowserTabInfo): void {
    const wasHydrated = hasHydratedTab;
    const prevUrl = tab?.committedUrl || tab?.url || '';
    const prevEpoch = tab?.snapshotEpoch ?? 0;
    tab = next;
    hasHydratedTab = true;
    tabNotFound = next.state === 'closed';
    if (next.snapshotEpoch > 0) {
      snapshotEpoch = next.snapshotEpoch;
    }
    if (!urlFocused) {
      const nextRaw = next.committedUrl || next.url || '';
      urlDraft = nextRaw.toLowerCase() === 'about:blank' ? '' : nextRaw;
    }
    if (next.state === 'awaiting_human') {
      humanBannerReason = next.humanReason || humanBannerReason || 'Verification required';
    } else {
      humanBannerReason = '';
    }
    const label = next.title || next.committedUrl || next.url || 'Browser';
    onLabelChange?.(label);

    const nextUrl = next.committedUrl || next.url || '';
    const changed =
      (nextUrl && nextUrl !== prevUrl) ||
      (next.snapshotEpoch > 0 && next.snapshotEpoch !== prevEpoch);
    // Refresh live metadata tab on navigation/epoch change — NEVER auto-capture screenshots.
    if (wasHydrated && changed && (!next.embedded || inspectorOpen) && activeTab !== 'snapshot' && !tabNotFound) {
      void refreshInspectorTab(activeTab);
    }
  }

  async function refreshTabMeta(expectedTabId = tabId): Promise<boolean> {
    try {
      const list = await client.listTabs();
      if (expectedTabId !== tabId) return false;
      const found = list.find((t) => t.tabId === expectedTabId);
      if (found) {
        applyTabInfo(found);
        return true;
      }
      tabNotFound = true;
      return false;
    } catch (err) {
      if (expectedTabId === tabId) {
        paneError = formatError(err);
      }
      return false;
    }
  }

  async function refreshInspectorTab(
    target: Exclude<InspectorTab, 'snapshot'>,
    expectedTabId = tabId,
  ): Promise<void> {
    if (!expectedTabId || tabNotFound) return;
    inspectorLoading = true;
    try {
      if (target === 'refs') {
        const snap = await client.getSnapshot(expectedTabId, 'interactive');
        if (expectedTabId !== tabId) return;
        refs = snap.refs;
        if (snap.snapshotEpoch > 0) snapshotEpoch = snap.snapshotEpoch;
        if (snap.humanRequired) {
          humanBannerReason = snap.humanReason || 'Human verification required';
        }
      } else if (target === 'network') {
        const entries = await client.getNetwork(expectedTabId, 200);
        if (expectedTabId !== tabId) return;
        networkEntries = entries;
      } else {
        const entries = await client.getConsole(expectedTabId, 200);
        if (expectedTabId !== tabId) return;
        consoleEntries = entries;
      }
    } catch (err) {
      if (expectedTabId === tabId) {
        paneError = formatError(err);
      }
    } finally {
      if (expectedTabId === tabId) {
        inspectorLoading = false;
      }
    }
  }

  // Subscribe to backend browser events + hydrate tab info for this tabId.
  $effect(() => {
    const currentTabId = tabId;
    let disposed = false;
    tab = null;
    hasHydratedTab = false;
    tabNotFound = false;
    paneError = null;
    humanBannerReason = '';
    refs = [];
    snapshotEpoch = 0;
    networkEntries = [];
    consoleEntries = [];
    capturedSnapshot = null;
    capturedAt = '';
    liveCodes = {};

    const offChanged = client.onBrowserChanged((tabs) => {
      if (disposed) return;
      const match = tabs.find((t) => t.tabId === currentTabId);
      if (match) {
        applyTabInfo(match);
      } else if (hasHydratedTab) {
        tabNotFound = true;
      }
    });
    const offHuman = client.onBrowserHumanRequired((ev) => {
      if (disposed || ev.tabId !== currentTabId) return;
      humanBannerReason = ev.reason || 'Human verification required';
      if (tab) {
        tab = {
          ...tab,
          state: 'awaiting_human',
          inputMode: 'human',
          humanReason: humanBannerReason,
        };
      }
    });

    void refreshTabMeta(currentTabId).then((found) => {
      if (!disposed && found && !tabNotFound && (!tab?.embedded || inspectorOpen) && activeTab !== 'snapshot') {
        void refreshInspectorTab(activeTab, currentTabId);
      }
    });

    return () => {
      disposed = true;
      offChanged();
      offHuman();
    };
  });

  // --- Native CEF Embedded Viewport Bounds Synchronization ---
  // Coordinate system invariant:
  //   CEF Views `CefOverlayController::set_bounds()` expects logical window DIP coordinates
  //   relative to the CefWindow content area (independent of `window.devicePixelRatio`).
  //   `Element.getBoundingClientRect()` returns CSS pixels in the shell viewport. When the shell
  //   CefBrowser applies native page zoom via `uiScale` (`set_zoom_level(log(scale)/log(1.2))`),
  //   1 CSS px = `uiScale` window DIPs, so multiplying rect values by `zoom` converts CSS px to
  //   exact window DIPs. When `uiScale === 1.0`, DIPs === CSS pixels.
  let lastSentBoundsKey = '';
  let syncedEmbeddedTabKey = '';

  function pushEmbeddedBoundsNow(
    targetTabId: string,
    targetWindowId: string,
    x: number,
    y: number,
    width: number,
    height: number,
    visible: boolean,
    force = false,
  ): void {
    if (!targetTabId || typeof client.syncEmbeddedBounds !== 'function') return;
    const rx = visible ? Math.max(0, Math.round(x)) : 0;
    const ry = visible ? Math.max(0, Math.round(y)) : 0;
    const rw = visible ? Math.max(0, Math.round(width)) : 0;
    const rh = visible ? Math.max(0, Math.round(height)) : 0;
    const key = `${targetTabId}|${targetWindowId}|${rx}|${ry}|${rw}|${rh}|${visible ? 1 : 0}`;
    if (!force && key === lastSentBoundsKey) return;
    lastSentBoundsKey = key;
    syncedEmbeddedTabKey = `${targetTabId}|${targetWindowId}`;
    void client
      .syncEmbeddedBounds(targetTabId, targetWindowId, rx, ry, rw, rh, visible)
      .catch(() => {});
  }

  // Immediately hide any active native CEF overlay when unmounting, switching tabs, or moving windows
  // so no native Chromium overlay ever ghosts over another tab.
  $effect(() => {
    const currentTabId = tabId;
    const currentWindowId = windowId || 'main';
    lastSentBoundsKey = '';
    syncedEmbeddedTabKey = '';

    return () => {
      if (
        currentTabId &&
        (syncedEmbeddedTabKey === `${currentTabId}|${currentWindowId}` || tab?.embedded)
      ) {
        pushEmbeddedBoundsNow(currentTabId, currentWindowId, 0, 0, 0, 0, false, true);
      }
    };
  });

  // Coalesced ResizeObserver + window resize + reactive overlay suppression sync.
  $effect(() => {
    const currentTabId = tabId;
    const currentWindowId = windowId || 'main';
    const embedded = isEmbedded;
    const tabState = tab?.state;
    const suppressed = overlaySuppressed;
    const vaultOpen = vaultPopoverOpen;
    const missing = tabNotFound;
    const active = isActiveTab;
    const inspector = inspectorOpen;
    const scale = Number.isFinite(uiScale) && uiScale > 0 ? uiScale : 1;
    const el = slotEl;

    // Re-measure whenever dynamic flex siblings above/beside `.native-browser-slot` toggle.
    void isAwaitingHuman;
    void vaultMatches.length;
    void tab?.hasTaintedFields;
    void paneError;
    void notice;
    void inspector;
    void focused;

    if (!currentTabId) return;

    if (!embedded) {
      if (syncedEmbeddedTabKey === `${currentTabId}|${currentWindowId}`) {
        pushEmbeddedBoundsNow(currentTabId, currentWindowId, 0, 0, 0, 0, false);
      }
      return;
    }

    const canShow = Boolean(
      embedded &&
        active &&
        !missing &&
        tabState !== 'closed' &&
        tabState !== 'crashed' &&
        !suppressed &&
        !vaultOpen,
    );

    if (!canShow || !el) {
      // Hide immediately (without waiting for rAF) so modals/popovers are never occluded for a frame.
      pushEmbeddedBoundsNow(currentTabId, currentWindowId, 0, 0, 0, 0, false);
      return;
    }

    let rafId = 0;
    let disposed = false;

    const measureAndSync = (): void => {
      rafId = 0;
      if (disposed || !el) return;
      const r = el.getBoundingClientRect();
      const width = Math.round(r.width * scale);
      const height = Math.round(r.height * scale);
      const visible = width > 10 && height > 10;
      if (!visible) {
        pushEmbeddedBoundsNow(currentTabId, currentWindowId, 0, 0, 0, 0, false);
        return;
      }
      pushEmbeddedBoundsNow(
        currentTabId,
        currentWindowId,
        Math.round(r.left * scale),
        Math.round(r.top * scale),
        width,
        height,
        true,
      );
    };

    const scheduleSync = (): void => {
      if (disposed || rafId !== 0) return;
      if (typeof requestAnimationFrame === 'function') {
        rafId = requestAnimationFrame(measureAndSync);
      } else {
        measureAndSync();
      }
    };

    scheduleSync();

    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(() => scheduleSync());
      ro.observe(el);
      if (typeof document !== 'undefined' && document.documentElement) {
        ro.observe(document.documentElement);
      }
    }

    const onWindowEvent = (): void => scheduleSync();
    if (typeof window !== 'undefined') {
      window.addEventListener('resize', onWindowEvent);
      window.addEventListener('scroll', onWindowEvent, true);
      window.addEventListener('transitionend', onWindowEvent, true);
    }

    return () => {
      disposed = true;
      if (rafId !== 0 && typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(rafId);
        rafId = 0;
      }
      ro?.disconnect();
      if (typeof window !== 'undefined') {
        window.removeEventListener('resize', onWindowEvent);
        window.removeEventListener('scroll', onWindowEvent, true);
        window.removeEventListener('transitionend', onWindowEvent, true);
      }
    };
  });

  // Live TOTP countdown & fetch ONLY while the Vault Autofill dropdown is open.
  $effect(() => {
    if (!vaultPopoverOpen) {
      liveCodes = {};
      return;
    }
    const ids = authCodeMatches.map((m) => m.id);
    if (ids.length === 0) return;

    nowMs = Date.now();
    for (const id of ids) {
      void fetchLiveCode(id);
    }

    const timer = setInterval(() => {
      const ts = Date.now();
      nowMs = ts;
      for (const id of ids) {
        const entry = liveCodes[id];
        if (!entry || (entry.code && remainingSecondsFor(entry, ts) <= 0)) {
          void fetchLiveCode(id);
        }
      }
    }, 1000);

    return () => {
      clearInterval(timer);
    };
  });

  // Auto-focus URL bar once when a brand-new blank browser tab opens, so the user can type a URL right away.
  $effect(() => {
    const curId = tabId;
    const blank = !effectiveUrl || effectiveUrl.toLowerCase() === 'about:blank';
    if (curId && isActiveTab && focused && hasHydratedTab && !tabNotFound && blank && urlInputEl) {
      if (autoFocusedBlankTabId !== curId) {
        autoFocusedBlankTabId = curId;
        urlInputEl.focus();
        urlInputEl.select();
      }
    }
  });

  // Cmd+L (macOS) / Ctrl+L (Linux/Windows) focuses & selects the URL bar (works even when the
  // embedded Chromium view previously held focus, via bridge.c's KeyboardHandler).
  $effect(() => {
    if (!isActiveTab || tabNotFound || typeof window === 'undefined') return;
    const isMac = /Mac/i.test(navigator.platform || navigator.userAgent);
    const onKeyDown = (e: KeyboardEvent): void => {
      const mod = isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
      if (!mod || e.altKey || e.shiftKey) return;
      if (e.key.toLowerCase() === 'l') {
        e.preventDefault();
        urlInputEl?.focus();
        urlInputEl?.select();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  });

  // Close Vault popover on outside click / Escape.
  $effect(() => {
    if (!vaultPopoverOpen) return;
    const onPointerDown = (e: PointerEvent): void => {
      if (vaultPopoverEl && e.target instanceof Node && vaultPopoverEl.contains(e.target)) return;
      vaultPopoverOpen = false;
    };
    const onKey = (e: KeyboardEvent): void => {
      if (e.key === 'Escape') {
        vaultPopoverOpen = false;
      }
    };
    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('keydown', onKey, true);
    return () => {
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('keydown', onKey, true);
    };
  });

  // Cleanup notice timer on unmount.
  $effect(() => {
    return () => {
      if (noticeTimer) {
        clearTimeout(noticeTimer);
        noticeTimer = null;
      }
    };
  });

  // --- Navigation & Controls ---

  async function handleNavigate(
    action: 'goto' | 'back' | 'forward' | 'reload',
    targetUrl = '',
  ): Promise<void> {
    if (navigating || tabNotFound) return;
    const cleanUrl = action === 'goto' ? normalizeUserUrl(targetUrl || urlDraft) : '';
    if (action === 'goto' && !cleanUrl) return;
    navigating = true;
    paneError = null;
    if (action === 'goto') {
      urlInputEl?.blur();
    }
    try {
      const res = await client.navigate(tabId, action, cleanUrl);
      if (res.committedUrl && (action === 'goto' || !urlFocused)) {
        urlDraft = res.committedUrl.toLowerCase() === 'about:blank' ? '' : res.committedUrl;
      }
      if (res.snapshotEpoch > 0) {
        snapshotEpoch = res.snapshotEpoch;
      }
      if (tab) {
        tab = {
          ...tab,
          url: res.committedUrl || tab.url,
          committedUrl: res.committedUrl || tab.committedUrl,
          origin: res.origin ?? tab.origin,
          title: res.title || tab.title,
          snapshotEpoch: res.snapshotEpoch || tab.snapshotEpoch,
          vaultMatches: res.vaultMatches,
          state:
            res.status === 'human_required' || res.humanChallenge ? 'awaiting_human' : 'active',
          humanReason: res.humanChallenge || undefined,
        };
      }
      if (res.status === 'human_required' || res.humanChallenge) {
        humanBannerReason = res.humanChallenge || 'Verification required';
      } else {
        humanBannerReason = '';
      }
      onLabelChange?.(res.title || res.committedUrl || 'Browser');
      if ((!isEmbedded || inspectorOpen) && activeTab !== 'snapshot') {
        void refreshInspectorTab(activeTab);
      }
    } catch (err) {
      paneError = formatError(err);
    } finally {
      navigating = false;
    }
  }

  async function handleToggleDevTools(): Promise<void> {
    if (actionBusy || tabNotFound || !isEmbedded) return;
    actionBusy = true;
    paneError = null;
    try {
      await client.toggleDevTools(tabId);
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  function handleToggleInspector(): void {
    inspectorOpen = !inspectorOpen;
    if (inspectorOpen && activeTab !== 'snapshot' && !tabNotFound) {
      void refreshInspectorTab(activeTab);
    }
  }

  async function handleFocusBrowserWindow(): Promise<void> {
    if (actionBusy || tabNotFound) return;
    actionBusy = true;
    paneError = null;
    try {
      await client.setNativeWindowVisible(tabId, true);
      if (tab) {
        tab = { ...tab, nativeWindowOpen: true };
      }
      showNotice(`Focused ${browserWindowLabel} window`);
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  async function handleToggleInputMode(nextMode?: BrowserInputMode): Promise<void> {
    if (actionBusy || tabNotFound) return;
    const target: BrowserInputMode = nextMode ?? (inputMode === 'human' ? 'agent' : 'human');
    actionBusy = true;
    paneError = null;
    try {
      const updated = await client.setInputMode(tabId, target);
      applyTabInfo(updated);
      showNotice(target === 'human' ? 'Switched to Human control' : 'Switched to Agent control');
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  async function handleResumeAgent(): Promise<void> {
    if (actionBusy || tabNotFound) return;
    actionBusy = true;
    paneError = null;
    try {
      const updated = await client.resumeAgent(tabId);
      humanBannerReason = '';
      applyTabInfo(updated);
      showNotice('Handed control back to Agent');
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  async function handleFillVaultLogin(credentialId: string): Promise<void> {
    if (actionBusy || tabNotFound) return;
    actionBusy = true;
    paneError = null;
    try {
      const res = await client.fillVaultLoginUI(tabId, credentialId);
      vaultPopoverOpen = false;
      showNotice(
        res.filled
          ? `Blind-filled login for ${res.matchedDomain || 'origin'}`
          : 'No matching login fields found on page',
      );
      if ((!isEmbedded || inspectorOpen) && activeTab === 'refs') {
        void refreshInspectorTab('refs');
      }
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  async function handleFillVaultAuthCode(credentialId: string): Promise<void> {
    if (actionBusy || tabNotFound) return;
    actionBusy = true;
    paneError = null;
    try {
      const res = await client.fillVaultAuthCodeUI(tabId, credentialId);
      vaultPopoverOpen = false;
      showNotice(
        res.filled
          ? `Blind-filled 2FA code (${res.expiresInSeconds}s remaining)`
          : 'No 2FA input field found on page',
      );
      if ((!isEmbedded || inspectorOpen) && activeTab === 'refs') {
        void refreshInspectorTab('refs');
      }
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  // Strictly on-demand Vault-redacted screenshot capture — ONLY invoked on explicit button click.
  async function handleCaptureSnapshot(): Promise<void> {
    if (capturingSnapshot || tabNotFound) return;
    capturingSnapshot = true;
    paneError = null;
    try {
      const res = await client.captureScreenshot(tabId);
      capturedSnapshot = res;
      capturedAt = formatTimestamp(new Date().toISOString());
      if (res.snapshotEpoch && res.snapshotEpoch > 0) {
        snapshotEpoch = res.snapshotEpoch;
      }
    } catch (err) {
      paneError = formatError(err);
    } finally {
      capturingSnapshot = false;
    }
  }

  function handleClearSnapshot(): void {
    capturedSnapshot = null;
    capturedAt = '';
  }

  async function handleReopenFreshTab(): Promise<void> {
    if (actionBusy) return;
    actionBusy = true;
    paneError = null;
    try {
      const created = await client.openTab(urlDraft.trim(), 'ephemeral');
      onReopenTab?.(created);
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
  }

  function selectInspectorTab(next: InspectorTab): void {
    activeTab = next;
    if (next !== 'snapshot' && !tabNotFound) {
      void refreshInspectorTab(next);
    }
  }

  function formatStatusClass(status: number, blocked?: boolean): string {
    if (blocked) return 'status-err';
    if (status >= 200 && status < 300) return 'status-ok';
    if (status >= 300 && status < 400) return 'status-accent';
    if (status >= 400) return 'status-err';
    return 'status-dim';
  }
</script>

<div class="browser-pane" class:focused>
  <!-- Top Chrome Bar -->
  <header class="chrome-bar">
    <div class="nav-group">
      <button
        type="button"
        class="chrome-btn"
        title="Back"
        aria-label="Back"
        disabled={navigating || tabNotFound}
        onclick={() => void handleNavigate('back')}
      >
        ←
      </button>
      <button
        type="button"
        class="chrome-btn"
        title="Forward"
        aria-label="Forward"
        disabled={navigating || tabNotFound}
        onclick={() => void handleNavigate('forward')}
      >
        →
      </button>
      <button
        type="button"
        class="chrome-btn"
        title="Reload"
        aria-label="Reload"
        disabled={navigating || tabNotFound}
        onclick={() => void handleNavigate('reload')}
      >
        {navigating ? '…' : '↻'}
      </button>
    </div>

    <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
    <form
      class="url-form"
      onpointerdown={() => {
        if (!tabNotFound) urlInputEl?.focus();
      }}
      onsubmit={(e) => {
        e.preventDefault();
        void handleNavigate('goto', urlDraft);
      }}
    >
      <span
        class="url-scheme scheme-{urlSecurity.kind}"
        title={urlSecurity.title}
        aria-label={urlSecurity.title}
      >
        {urlSecurity.glyph}
      </span>
      <input
        bind:this={urlInputEl}
        type="text"
        class="url-input"
        bind:value={urlDraft}
        placeholder="Enter URL (e.g. example.com) and press Enter…"
        aria-label="Browser URL"
        spellcheck="false"
        autocomplete="off"
        disabled={tabNotFound}
        onfocus={() => (urlFocused = true)}
        onblur={() => (urlFocused = false)}
      />
      <button
        type="submit"
        class="url-go-btn"
        title="Navigate to URL (Enter)"
        disabled={navigating || tabNotFound || !urlDraft.trim()}
      >
        Go
      </button>
    </form>

    <div class="chrome-tools">
      <span class="engine-pill" title={`Browser engine: ${tab?.engine || 'chromium'}`}>
        {engineLabel}
      </span>

      {#if !isEmbedded}
        <button
          type="button"
          class="chrome-btn focus-browser-btn"
          title={`Raise and activate this tab in the real ${browserWindowLabel} window`}
          disabled={actionBusy || tabNotFound}
          onclick={() => void handleFocusBrowserWindow()}
        >
          ↗ {focusButtonLabel}
        </button>
      {/if}

      <button
        type="button"
        class="chrome-btn mode-pill"
        class:mode-agent={inputMode === 'agent'}
        class:mode-human={inputMode === 'human'}
        title={inputMode === 'agent'
          ? 'Agent controls session — click to switch to Human mode'
          : 'Human controls session — click to switch back to Agent mode'}
        disabled={actionBusy || tabNotFound}
        onclick={() => void handleToggleInputMode()}
      >
        {inputMode === 'agent' ? '● Agent' : '○ Human'}
      </button>

      <div class="vault-wrap" bind:this={vaultPopoverEl}>
        <button
          type="button"
          class="chrome-btn vault-btn"
          class:has-matches={vaultMatches.length > 0}
          class:active={vaultPopoverOpen}
          title="Blind Vault autofill for the committed origin"
          disabled={tabNotFound}
          onclick={() => (vaultPopoverOpen = !vaultPopoverOpen)}
        >
          🔑 Vault{vaultMatches.length > 0 ? ` (${vaultMatches.length})` : ''}
        </button>

        {#if vaultPopoverOpen}
          <div class="vault-popover" role="dialog" aria-label="Vault autofill matches">
            <div class="vault-pop-head">
              <span class="truncate">VAULT AUTOFILL · {tab?.origin || 'no origin'}</span>
              <span class="vault-pop-note">Domain-verified blind fill · passwords never revealed</span>
            </div>

            {#if vaultMatches.length === 0}
              <div class="vault-pop-empty">
                {#if urlSecurity.kind === 'http'}
                  Vault autofill is disabled on insecure HTTP origins.
                {:else}
                  No saved Vault credentials match the committed origin.
                {/if}
              </div>
            {:else}
              {#if passwordMatches.length > 0}
                <div class="vault-pop-group">
                  <div class="vault-pop-label">PASSWORDS</div>
                  {#each passwordMatches as m (m.id)}
                    <div class="vault-pop-row">
                      <div class="vault-pop-meta">
                        <span class="vault-pop-name truncate">{m.name}</span>
                        {#if m.username}
                          <span class="vault-pop-sub truncate">{m.username}</span>
                        {/if}
                      </div>
                      <button
                        type="button"
                        class="chrome-btn primary"
                        disabled={actionBusy}
                        onclick={() => void handleFillVaultLogin(m.id)}
                      >
                        Fill Login
                      </button>
                    </div>
                  {/each}
                </div>
              {/if}

              {#if authCodeMatches.length > 0}
                <div class="vault-pop-group">
                  <div class="vault-pop-label">LIVE 2FA / TOTP</div>
                  {#each authCodeMatches as m (m.id)}
                    {@const entry = liveCodes[m.id]}
                    {@const rem = remainingSecondsFor(entry, nowMs)}
                    <div class="vault-pop-row">
                      <div class="vault-pop-meta">
                        <span class="vault-pop-name truncate">{m.name}</span>
                        {#if m.account || m.issuer}
                          <span class="vault-pop-sub truncate">
                            {[m.issuer, m.account].filter(Boolean).join(' · ')}
                          </span>
                        {/if}
                        {#if entry?.code}
                          <span class="totp-live">
                            <code class="totp-code">{formatTotpCode(entry.code)}</code>
                            <span class="totp-rem" class:expiring={rem <= 5}>{rem}s</span>
                          </span>
                        {:else if entry?.error}
                          <span class="vault-pop-sub err-text truncate">{entry.error}</span>
                        {/if}
                      </div>
                      <button
                        type="button"
                        class="chrome-btn primary"
                        disabled={actionBusy}
                        onclick={() => void handleFillVaultAuthCode(m.id)}
                      >
                        Fill 2FA
                      </button>
                    </div>
                  {/each}
                </div>
              {/if}
            {/if}
          </div>
        {/if}
      </div>

      {#if isEmbedded}
        <button
          type="button"
          class="chrome-btn"
          title="Toggle Chromium DevTools for this tab"
          disabled={actionBusy || tabNotFound}
          onclick={() => void handleToggleDevTools()}
        >
          DevTools
        </button>

        <button
          type="button"
          class="chrome-btn"
          class:active={inspectorOpen}
          title={inspectorOpen
            ? 'Collapse Agent Inspector drawer'
            : 'Open Agent Inspector (DOM Refs, Network, Console, Snapshot)'}
          disabled={tabNotFound}
          onclick={handleToggleInspector}
        >
          Inspector
        </button>
      {/if}
    </div>
  </header>

  <!-- Status & Handoff Header -->
  {#if isAwaitingHuman}
    <div class="human-banner" role="alert">
      <div class="human-banner-text">
        <span class="human-tag">HUMAN ACTION REQUIRED:</span>
        <span>
          {#if isEmbedded}
            {activeHumanReason} — Complete verification/SSO directly in the browser below, then click Resume Agent
          {:else}
            {activeHumanReason} — Complete verification/SSO in the {browserWindowLabel} window, then click Resume Agent
          {/if}
        </span>
      </div>
      <div class="human-banner-actions">
        {#if !isEmbedded}
          <button
            type="button"
            class="chrome-btn focus-browser-btn"
            disabled={actionBusy || tabNotFound}
            onclick={() => void handleFocusBrowserWindow()}
          >
            ↗ {focusButtonLabel}
          </button>
        {/if}
        <button
          type="button"
          class="chrome-btn resume-btn"
          disabled={actionBusy || tabNotFound}
          onclick={() => void handleResumeAgent()}
        >
          Resume Agent
        </button>
      </div>
    </div>
  {:else if isEmbedded}
    {#if sessionStatus.kind === 'live' && (vaultMatches.length > 0 || tab?.hasTaintedFields)}
      <div class="quick-vault-bar">
        <div class="quick-vault-bar-left">
          {#if vaultMatches.length > 0}
            <div class="quick-vault-chips" aria-label="Quick Vault autofill">
              {#each passwordMatches.slice(0, 3) as m (m.id)}
                <button
                  type="button"
                  class="vault-chip"
                  title={`1-click blind login autofill: ${m.name}${m.username ? ` (${m.username})` : ''}`}
                  disabled={actionBusy}
                  onclick={() => void handleFillVaultLogin(m.id)}
                >
                  🔑 Fill {m.name}
                </button>
              {/each}
              {#each authCodeMatches.slice(0, 2) as m (m.id)}
                <button
                  type="button"
                  class="vault-chip totp-chip"
                  title={`1-click blind 2FA autofill: ${m.name}`}
                  disabled={actionBusy}
                  onclick={() => void handleFillVaultAuthCode(m.id)}
                >
                  ⏱ 2FA {m.name}
                </button>
              {/each}
            </div>
          {/if}
        </div>
        {#if tab?.hasTaintedFields}
          <span
            class="badge-tainted"
            title="Page contains Vault-tainted secret fields; agent JS reads are blocked/redacted"
          >
            🔒 Vault-tainted
          </span>
        {/if}
      </div>
    {/if}
  {:else}
    <div class="session-strip">
      <div class="session-meta">
        <span class="session-pill status-{sessionStatus.kind}">
          <span class="session-dot" aria-hidden="true"></span>
          {sessionStatus.label}
        </span>

        {#if tab?.title}
          <span class="session-title truncate" title={tab.title}>{tab.title}</span>
        {/if}

        <span class="session-origin truncate" title={tab?.origin || effectiveUrl || 'about:blank'}>
          {tab?.origin || effectiveUrl || 'about:blank'}
        </span>

        {#if tab?.hasTaintedFields}
          <span class="badge-tainted" title="Page contains Vault-tainted secret fields; agent JS reads are blocked/redacted">
            🔒 Vault-tainted
          </span>
        {/if}
      </div>

      <div class="session-actions">
        {#if sessionStatus.kind === 'crashed'}
          <button
            type="button"
            class="chrome-btn primary"
            disabled={navigating}
            onclick={() => void handleNavigate('reload')}
          >
            ↻ Reload
          </button>
          {#if onReopenTab}
            <button
              type="button"
              class="chrome-btn"
              disabled={actionBusy}
              onclick={() => void handleReopenFreshTab()}
            >
              Reopen Tab
            </button>
          {/if}
        {:else if sessionStatus.kind === 'closed'}
          {#if onReopenTab}
            <button
              type="button"
              class="chrome-btn primary"
              disabled={actionBusy}
              onclick={() => void handleReopenFreshTab()}
            >
              Reopen Tab
            </button>
          {/if}
        {:else if vaultMatches.length > 0}
          <div class="quick-vault-chips" aria-label="Quick Vault autofill">
            {#each passwordMatches.slice(0, 2) as m (m.id)}
              <button
                type="button"
                class="vault-chip"
                title={`1-click blind login autofill: ${m.name}${m.username ? ` (${m.username})` : ''}`}
                disabled={actionBusy}
                onclick={() => void handleFillVaultLogin(m.id)}
              >
                🔑 Fill {m.name}
              </button>
            {/each}
            {#each authCodeMatches.slice(0, 2) as m (m.id)}
              <button
                type="button"
                class="vault-chip totp-chip"
                title={`1-click blind 2FA autofill: ${m.name}`}
                disabled={actionBusy}
                onclick={() => void handleFillVaultAuthCode(m.id)}
              >
                ⏱ 2FA {m.name}
              </button>
            {/each}
          </div>
        {/if}
      </div>
    </div>
  {/if}

  {#if paneError}
    <div class="notice-strip err" role="alert">
      <span class="truncate">[err] {paneError}</span>
      <button type="button" class="strip-dismiss" aria-label="Dismiss error" onclick={() => (paneError = null)}>
        ×
      </button>
    </div>
  {:else if notice}
    <div class="notice-strip ok" role="status">
      <span class="truncate">{notice}</span>
      <button type="button" class="strip-dismiss" aria-label="Dismiss notice" onclick={() => (notice = null)}>
        ×
      </button>
    </div>
  {/if}

  {#snippet inspectorSection()}
  <section class="inspector" aria-label="Browser Control Center Inspector">
    <div class="inspector-bar">
      <div class="inspector-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'refs'}
          class="inspector-tab"
          class:selected={activeTab === 'refs'}
          onclick={() => selectInspectorTab('refs')}
        >
          DOM Refs
          <span class="tab-count">{refs.length}</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'network'}
          class="inspector-tab"
          class:selected={activeTab === 'network'}
          onclick={() => selectInspectorTab('network')}
        >
          Network
          <span class="tab-count">{networkEntries.length}</span>
          {#if blockedNetworkCount > 0}
            <span class="tab-alert" title={`${blockedNetworkCount} blocked request(s)`}>
              {blockedNetworkCount} blk
            </span>
          {/if}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'console'}
          class="inspector-tab"
          class:selected={activeTab === 'console'}
          onclick={() => selectInspectorTab('console')}
        >
          Console
          <span class="tab-count">{consoleEntries.length}</span>
          {#if errorConsoleCount > 0}
            <span class="tab-alert" title={`${errorConsoleCount} console error(s)`}>
              {errorConsoleCount} err
            </span>
          {/if}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'snapshot'}
          class="inspector-tab"
          class:selected={activeTab === 'snapshot'}
          onclick={() => selectInspectorTab('snapshot')}
        >
          Snapshot
          {#if capturedSnapshot}
            <span class="tab-count">PNG</span>
          {/if}
        </button>
      </div>

      <div class="inspector-controls">
        {#if activeTab === 'refs'}
          <input
            type="text"
            class="filter-input"
            bind:value={refSearch}
            placeholder="Filter @e refs…"
            aria-label="Filter DOM refs"
            disabled={tabNotFound}
          />
          <span class="epoch-badge" title="Current snapshot epoch">epoch:{snapshotEpoch}</span>
          <button
            type="button"
            class="chrome-btn"
            disabled={inspectorLoading || tabNotFound}
            onclick={() => void refreshInspectorTab('refs')}
          >
            {inspectorLoading ? 'Refreshing…' : '↻ Refresh Snapshot'}
          </button>
        {:else if activeTab === 'network'}
          <button
            type="button"
            class="chrome-btn"
            disabled={inspectorLoading || tabNotFound}
            onclick={() => void refreshInspectorTab('network')}
          >
            {inspectorLoading ? 'Refreshing…' : '↻ Refresh'}
          </button>
        {:else if activeTab === 'console'}
          <button
            type="button"
            class="chrome-btn"
            disabled={inspectorLoading || tabNotFound}
            onclick={() => void refreshInspectorTab('console')}
          >
            {inspectorLoading ? 'Refreshing…' : '↻ Refresh'}
          </button>
        {:else if capturedSnapshot}
          <button
            type="button"
            class="chrome-btn primary"
            disabled={capturingSnapshot || tabNotFound}
            onclick={() => void handleCaptureSnapshot()}
          >
            {capturingSnapshot ? 'Capturing…' : '↻ Recapture'}
          </button>
          <button
            type="button"
            class="chrome-btn"
            disabled={capturingSnapshot}
            onclick={handleClearSnapshot}
          >
            Clear
          </button>
        {/if}
      </div>
    </div>

    <div class="inspector-body" role="tabpanel">
      {#if tabNotFound}
        <div class="empty-state">
          <div class="empty-title">Browser tab closed</div>
          <div class="empty-sub">
            Tab <code>{tabId}</code> is no longer open in the {browserWindowLabel} browser session.
          </div>
          {#if onReopenTab}
            <button
              type="button"
              class="chrome-btn primary"
              disabled={actionBusy}
              onclick={() => void handleReopenFreshTab()}
            >
              Reopen Browser Tab
            </button>
          {/if}
        </div>
      {:else if tab?.state === 'crashed'}
        <div class="empty-state">
          <div class="empty-title err-text">Browser process crashed</div>
          <div class="empty-sub">
            {tab.error || `The ${browserWindowLabel} session exited unexpectedly.`} Reload or reopen a fresh tab to recover.
          </div>
          <div class="empty-actions">
            <button
              type="button"
              class="chrome-btn primary"
              disabled={navigating}
              onclick={() => void handleNavigate('reload')}
            >
              ↻ Reload Tab
            </button>
            {#if onReopenTab}
              <button
                type="button"
                class="chrome-btn"
                disabled={actionBusy}
                onclick={() => void handleReopenFreshTab()}
              >
                Reopen Tab
              </button>
            {/if}
          </div>
        </div>
      {:else if activeTab === 'refs'}
        {#if filteredRefs.length === 0}
          <div class="empty-state">
            <div class="empty-title">
              {refs.length === 0 ? 'No interactive DOM refs captured yet' : 'No DOM refs match filter'}
            </div>
            <div class="empty-sub">
              {#if refs.length === 0}
                Navigate in the URL bar or click Refresh Snapshot to index interactive elements (@e1..@eN).
              {:else}
                Clear or broaden your filter query to see all {refs.length} interactive refs.
              {/if}
            </div>
            {#if refs.length === 0}
              <button
                type="button"
                class="chrome-btn primary"
                disabled={inspectorLoading}
                onclick={() => void refreshInspectorTab('refs')}
              >
                {inspectorLoading ? 'Refreshing…' : '↻ Refresh Snapshot'}
              </button>
            {/if}
          </div>
        {:else}
          <ul class="inspector-list">
            {#each filteredRefs as r (r.ref)}
              {@const isSensitive = Boolean(r.tainted || r.inputType === 'password')}
              <li class="inspector-row ref-row" class:row-tainted={r.tainted}>
                <code class="ref-badge">{r.ref}</code>
                <span class="ref-role" title={`tag: <${r.tag}>`}>
                  {r.role}{#if r.tag && r.tag !== r.role}<span class="ref-tag-dim">·{r.tag}</span>{/if}{#if r.inputType}[{r.inputType}]{/if}
                </span>
                <span
                  class="ref-label truncate"
                  title={r.label || r.name || r.text || r.placeholder || r.tag}
                >
                  {r.label || r.name || r.text || r.placeholder || `<${r.tag}>`}
                </span>
                {#if r.tainted}
                  <span class="badge-tainted" title="Vault-filled secret field protected by isolated-world WeakSet taint">
                    🔒 TAINTED
                  </span>
                {/if}
                {#if isSensitive}
                  <span class="badge-redacted">[REDACTED:vault]</span>
                {:else if r.value}
                  <span class="ref-val truncate" title={r.value}>="{r.value}"</span>
                {/if}
                {#if r.focused}
                  <span class="badge-accent">focused</span>
                {/if}
                {#if r.checked}
                  <span class="badge-muted">checked</span>
                {/if}
                {#if r.disabled}
                  <span class="badge-muted">disabled</span>
                {/if}
              </li>
            {/each}
          </ul>
        {/if}
      {:else if activeTab === 'network'}
        {#if networkEntries.length === 0}
          <div class="empty-state">
            <div class="empty-title">No network requests recorded</div>
            <div class="empty-sub">
              Requests intercepted by the Chromium Fetch security layer appear here with SSRF and exfiltration status.
            </div>
            <button
              type="button"
              class="chrome-btn primary"
              disabled={inspectorLoading}
              onclick={() => void refreshInspectorTab('network')}
            >
              {inspectorLoading ? 'Refreshing…' : '↻ Refresh Network'}
            </button>
          </div>
        {:else}
          <div class="net-table-wrap">
            <table class="net-table">
              <thead>
                <tr>
                  <th class="col-method">Method</th>
                  <th class="col-status">Status</th>
                  <th class="col-host">Host</th>
                  <th class="col-url">URL</th>
                  <th class="col-policy">Policy / Type</th>
                </tr>
              </thead>
              <tbody>
                {#each networkEntries as n (n.requestId)}
                  {@const host = extractHost(n)}
                  <tr class:row-blocked={n.blocked}>
                    <td class="col-method"><span class="net-method">{n.method}</span></td>
                    <td class="col-status">
                      <span class="net-status {formatStatusClass(n.status, n.blocked)}">
                        {n.blocked ? 'BLK' : n.status || '—'}
                      </span>
                    </td>
                    <td class="col-host truncate" title={host}>{host || '—'}</td>
                    <td class="col-url truncate" title={n.url}>{n.url}</td>
                    <td class="col-policy">
                      {#if n.blocked}
                        <span
                          class="badge-blocked"
                          title={n.blockReason || 'Blocked by SSRF/exfiltration policy'}
                        >
                          ⚠ BLOCKED{n.blockReason ? ` · ${n.blockReason}` : ''}
                        </span>
                      {:else if n.contentType}
                        <span class="badge-muted truncate" title={n.contentType}>
                          {n.contentType}
                        </span>
                      {:else}
                        <span class="dim">—</span>
                      {/if}
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      {:else if activeTab === 'console'}
        {#if consoleEntries.length === 0}
          <div class="empty-state">
            <div class="empty-title">No console output recorded</div>
            <div class="empty-sub">
              Scrubbed browser console messages and runtime exceptions appear here.
            </div>
            <button
              type="button"
              class="chrome-btn primary"
              disabled={inspectorLoading}
              onclick={() => void refreshInspectorTab('console')}
            >
              {inspectorLoading ? 'Refreshing…' : '↻ Refresh Console'}
            </button>
          </div>
        {:else}
          <ul class="inspector-list">
            {#each consoleEntries as c (`${c.seq}-${c.timestamp}`)}
              <li class="inspector-row console-row">
                <span class="con-level level-{c.level.toLowerCase()}">{c.level}</span>
                <span class="con-time" title={c.timestamp}>{formatTimestamp(c.timestamp)}</span>
                <span class="con-text">{c.text}</span>
                {#if c.sourceUrl}
                  <span class="con-source truncate" title={c.sourceUrl}>
                    {c.sourceUrl}{c.line ? `:${c.line}` : ''}
                  </span>
                {/if}
              </li>
            {/each}
          </ul>
        {/if}
      {:else}
        <!-- On-Demand Snapshot Tab -->
        {#if !capturedSnapshot || !snapshotImageSrc}
          <div class="empty-state">
            <div class="empty-title">On-Demand Page Snapshot</div>
            <div class="empty-sub">
              {#if isEmbedded}
                The live interactive Chromium browser is rendered directly in this pane.
                Capture a static Vault-redacted PNG snapshot on demand whenever you need to verify redaction.
              {:else}
                The live interactive session renders directly in the real {browserWindowLabel} window.
                Capture a static Vault-redacted PNG snapshot on demand whenever you need to inspect layout here.
              {/if}
            </div>
            <div class="empty-actions">
              <button
                type="button"
                class="chrome-btn primary capture-btn"
                disabled={capturingSnapshot}
                onclick={() => void handleCaptureSnapshot()}
              >
                {capturingSnapshot ? 'Capturing Snapshot…' : 'Capture Page Snapshot'}
              </button>
              {#if !isEmbedded}
                <button
                  type="button"
                  class="chrome-btn"
                  disabled={actionBusy}
                  onclick={() => void handleFocusBrowserWindow()}
                >
                  ↗ {focusButtonLabel}
                </button>
              {/if}
            </div>
          </div>
        {:else}
          <div class="snapshot-view">
            <div class="snapshot-meta">
              <span class="badge-muted">
                {capturedSnapshot.width}×{capturedSnapshot.height} · {capturedSnapshot.mimeType}
              </span>
              {#if (capturedSnapshot.redactedCount ?? 0) > 0}
                <span class="badge-tainted">
                  🔒 {capturedSnapshot.redactedCount} sensitive {capturedSnapshot.redactedCount === 1 ? 'field' : 'fields'} redacted
                </span>
              {:else}
                <span class="badge-ok">🔒 Vault redaction verified (0 sensitive fields)</span>
              {/if}
              {#if capturedAt}
                <span class="dim">Captured {capturedAt}</span>
              {/if}
            </div>
            <div class="snapshot-stage">
              <img
                class="snapshot-img"
                src={snapshotImageSrc}
                alt={`On-demand redacted snapshot of ${effectiveUrl || 'browser tab'}`}
              />
            </div>
          </div>
        {/if}
      {/if}
    </div>
  </section>
  {/snippet}

  {#if isEmbedded}
    <div class="embedded-workspace" class:inspector-open={inspectorOpen}>
      <div class="native-browser-slot" bind:this={slotEl}>
        {#if tabNotFound}
          <div class="empty-state">
            <div class="empty-title">Browser tab closed</div>
            <div class="empty-sub">
              Tab <code>{tabId}</code> is no longer open in the embedded Chromium session.
            </div>
            {#if onReopenTab}
              <button
                type="button"
                class="chrome-btn primary"
                disabled={actionBusy}
                onclick={() => void handleReopenFreshTab()}
              >
                Reopen Browser Tab
              </button>
            {/if}
          </div>
        {:else if tab?.state === 'crashed'}
          <div class="empty-state">
            <div class="empty-title err-text">Browser process crashed</div>
            <div class="empty-sub">
              {tab.error || 'The embedded Chromium tab exited unexpectedly.'} Reload or reopen a fresh tab to recover.
            </div>
            <div class="empty-actions">
              <button
                type="button"
                class="chrome-btn primary"
                disabled={navigating}
                onclick={() => void handleNavigate('reload')}
              >
                ↻ Reload Tab
              </button>
              {#if onReopenTab}
                <button
                  type="button"
                  class="chrome-btn"
                  disabled={actionBusy}
                  onclick={() => void handleReopenFreshTab()}
                >
                  Reopen Tab
                </button>
              {/if}
            </div>
          </div>
        {:else if overlaySuppressed || vaultPopoverOpen || !isActiveTab}
          <div class="overlay-paused" role="status" aria-live="polite">
            <span class="overlay-paused-pill">Chromium view paused</span>
            <span class="overlay-paused-sub">
              {vaultPopoverOpen
                ? 'Vault autofill menu open'
                : 'Overlay active — browser resumes automatically when closed'}
            </span>
          </div>
        {/if}
      </div>

      {#if inspectorOpen}
        <aside class="inspector-drawer" aria-label="Agent Inspector Drawer">
          {@render inspectorSection()}
        </aside>
      {/if}
    </div>
  {:else}
    {@render inspectorSection()}
  {/if}
</div>

<style>
  .browser-pane {
    display: flex;
    flex-direction: column;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 12px;
  }

  /* Top Chrome Bar */

  .chrome-bar {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 5px 8px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
    min-width: 0;
    flex-wrap: wrap;
  }

  .nav-group,
  .chrome-tools {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
  }

  .url-form {
    flex: 1 1 200px;
    min-width: 140px;
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 2px 8px;
    background: var(--bg-code);
    border: 1px solid var(--border);
  }

  .url-form:focus-within {
    border-color: var(--accent);
  }

  .url-scheme {
    font-size: 11px;
    flex-shrink: 0;
    user-select: none;
  }

  .url-scheme.scheme-https {
    color: var(--ok);
  }

  .url-scheme.scheme-local {
    color: var(--accent);
  }

  .url-scheme.scheme-http {
    color: var(--warn);
  }

  .url-scheme.scheme-blank {
    color: var(--fg-dim);
  }

  .url-input {
    flex: 1;
    min-width: 0;
    border: none;
    background: transparent;
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11.5px;
    padding: 2px 0;
    outline: none;
  }

  .url-go-btn {
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-size: 10.5px;
    padding: 1px 7px;
    line-height: 1.4;
    cursor: pointer;
    flex-shrink: 0;
  }

  .url-go-btn:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
  }

  .url-go-btn:disabled {
    opacity: 0.4;
    cursor: not-allowed;
  }

  .engine-pill {
    font-size: 10px;
    padding: 2px 6px;
    border: 1px solid var(--border);
    color: var(--fg-muted);
    background: var(--bg);
    text-transform: uppercase;
    letter-spacing: 0.04em;
    user-select: none;
  }

  .chrome-btn {
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-size: 11px;
    padding: 2px 8px;
    line-height: 1.4;
    cursor: pointer;
    white-space: nowrap;
  }

  .chrome-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
    color: var(--fg);
  }

  .chrome-btn:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  .chrome-btn.active,
  .chrome-btn.primary {
    border-color: var(--accent);
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, var(--bg));
  }

  .chrome-btn.focus-browser-btn {
    border-color: var(--accent);
    color: var(--fg);
    background: color-mix(in srgb, var(--accent) 18%, var(--bg));
    font-weight: 600;
  }

  .chrome-btn.focus-browser-btn:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 28%, var(--bg));
    border-color: var(--accent);
  }

  .chrome-btn.mode-agent {
    border-color: var(--ok);
    color: var(--ok);
  }

  .chrome-btn.mode-human {
    border-color: var(--warn);
    color: var(--warn);
  }

  .chrome-btn.vault-btn.has-matches {
    border-color: var(--accent);
    color: var(--fg);
    background: color-mix(in srgb, var(--accent) 10%, var(--bg));
  }

  /* Vault Autofill Dropdown */

  .vault-wrap {
    position: relative;
  }

  .vault-popover {
    position: absolute;
    top: calc(100% + 4px);
    right: 0;
    z-index: 40;
    width: 320px;
    max-width: 85vw;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    padding: 8px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.38);
  }

  .vault-pop-head {
    display: flex;
    flex-direction: column;
    gap: 2px;
    font-size: 10px;
    color: var(--fg-muted);
    border-bottom: 1px solid var(--border);
    padding-bottom: 5px;
  }

  .vault-pop-note {
    color: var(--fg-dim);
  }

  .vault-pop-empty {
    font-size: 11px;
    color: var(--fg-muted);
    padding: 6px 2px;
  }

  .vault-pop-group {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .vault-pop-label {
    font-size: 9.5px;
    color: var(--fg-dim);
    letter-spacing: 0.06em;
  }

  .vault-pop-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 6px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .vault-pop-meta {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .vault-pop-name {
    color: var(--fg);
    font-size: 11px;
    font-weight: 600;
  }

  .vault-pop-sub {
    color: var(--fg-muted);
    font-size: 10px;
  }

  .totp-live {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    margin-top: 2px;
  }

  .totp-code {
    color: var(--accent);
    font-size: 12px;
    font-weight: 700;
    letter-spacing: 0.06em;
  }

  .totp-rem {
    font-size: 10px;
    color: var(--fg-muted);
    padding: 0 4px;
    border: 1px solid var(--border);
  }

  .totp-rem.expiring {
    color: var(--warn);
    border-color: var(--warn);
  }

  /* Status & Handoff Header */

  .human-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 7px 10px;
    background: color-mix(in srgb, var(--warn) 16%, var(--bg-elevated));
    border-bottom: 1px solid var(--warn);
    color: var(--fg);
    font-size: 11.5px;
    flex-shrink: 0;
    flex-wrap: wrap;
  }

  .human-banner-text {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    flex: 1;
    flex-wrap: wrap;
  }

  .human-tag {
    color: var(--warn);
    font-weight: 700;
    flex-shrink: 0;
  }

  .human-banner-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .resume-btn {
    border-color: var(--ok);
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 12%, var(--bg));
    font-weight: 600;
  }

  .session-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 5px 10px;
    background: var(--bg-code);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
    min-width: 0;
    flex-wrap: wrap;
  }

  .session-meta {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1 1 240px;
  }

  .session-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 10.5px;
    padding: 1px 7px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .session-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--fg-dim);
  }

  .session-pill.status-live {
    color: var(--ok);
    border-color: color-mix(in srgb, var(--ok) 55%, var(--border));
  }

  .session-pill.status-live .session-dot {
    background: var(--ok);
  }

  .session-pill.status-crashed {
    color: var(--err);
    border-color: color-mix(in srgb, var(--err) 55%, var(--border));
  }

  .session-pill.status-crashed .session-dot {
    background: var(--err);
  }

  .session-pill.status-closed {
    color: var(--fg-muted);
  }

  .session-title {
    color: var(--fg);
    font-weight: 600;
    font-size: 11.5px;
    max-width: 240px;
  }

  .session-origin {
    color: var(--fg-dim);
    font-size: 11px;
    min-width: 0;
  }

  .session-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .quick-vault-chips {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .vault-chip {
    border: 1px solid color-mix(in srgb, var(--accent) 55%, var(--border));
    background: color-mix(in srgb, var(--accent) 10%, var(--bg));
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 10.5px;
    padding: 1px 7px;
    cursor: pointer;
    white-space: nowrap;
  }

  .vault-chip:hover:not(:disabled) {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 20%, var(--bg));
  }

  .vault-chip.totp-chip {
    border-color: color-mix(in srgb, var(--ok) 55%, var(--border));
    background: color-mix(in srgb, var(--ok) 10%, var(--bg));
  }

  .vault-chip.totp-chip:hover:not(:disabled) {
    border-color: var(--ok);
    background: color-mix(in srgb, var(--ok) 20%, var(--bg));
  }

  .vault-chip:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  /* Inline Notice / Error Strip */

  .notice-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 3px 10px;
    font-size: 11px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .notice-strip.err {
    color: var(--err);
    background: color-mix(in srgb, var(--err) 10%, var(--bg));
  }

  .notice-strip.ok {
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 10%, var(--bg));
  }

  .strip-dismiss {
    border: none;
    background: transparent;
    color: inherit;
    cursor: pointer;
    font-size: 13px;
    padding: 0 4px;
  }

  /* Native Embedded Chromium Workspace & Viewport Slot */

  .quick-vault-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 3px 8px;
    background: var(--bg-code);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
    min-width: 0;
    flex-wrap: wrap;
  }

  .quick-vault-bar-left {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    flex: 1;
  }

  .embedded-workspace {
    display: flex;
    flex-direction: row;
    flex: 1;
    min-height: 0;
    min-width: 0;
    position: relative;
    background: var(--bg);
  }

  .native-browser-slot {
    flex: 1;
    min-height: 0;
    min-width: 0;
    position: relative;
    display: flex;
    flex-direction: column;
    background: #0d0e10;
    overflow: hidden;
  }

  .overlay-paused {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 6px;
    padding: 16px;
    text-align: center;
    background: color-mix(in srgb, var(--bg) 92%, var(--bg-elevated));
    user-select: none;
  }

  .overlay-paused-pill {
    font-size: 11px;
    font-weight: 600;
    color: var(--fg-muted);
    padding: 2px 9px;
    border: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .overlay-paused-sub {
    font-size: 10.5px;
    color: var(--fg-dim);
  }

  .inspector-drawer {
    flex: 0 0 clamp(280px, 38%, 480px);
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    border-left: 1px solid var(--border);
    background: var(--bg);
    overflow: hidden;
  }

  @media (max-width: 780px) {
    .embedded-workspace {
      flex-direction: column;
    }

    .inspector-drawer {
      flex: 0 0 42%;
      border-left: none;
      border-top: 1px solid var(--border);
    }
  }

  /* Full-Pane Inspector */

  .inspector {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    min-width: 0;
    background: var(--bg);
  }

  .inspector-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 4px 8px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
    flex-shrink: 0;
    flex-wrap: wrap;
  }

  .inspector-tabs,
  .inspector-controls {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .inspector-tab {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-size: 11px;
    padding: 3px 9px;
    cursor: pointer;
  }

  .inspector-tab:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .inspector-tab.selected {
    color: var(--accent);
    border-color: var(--border-strong);
    background: var(--bg);
    font-weight: 600;
  }

  .tab-count {
    font-size: 10px;
    color: var(--fg-dim);
  }

  .inspector-tab.selected .tab-count {
    color: var(--fg-muted);
  }

  .tab-alert {
    font-size: 9.5px;
    padding: 0 4px;
    border: 1px solid var(--err);
    color: var(--err);
    background: color-mix(in srgb, var(--err) 10%, transparent);
  }

  .filter-input {
    width: 170px;
    padding: 2px 7px;
    border: 1px solid var(--border);
    background: var(--bg-code);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11px;
    outline: none;
  }

  .filter-input:focus {
    border-color: var(--accent);
  }

  .epoch-badge {
    font-size: 10px;
    color: var(--fg-dim);
    padding: 0 4px;
  }

  .inspector-body {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
    display: flex;
    flex-direction: column;
  }

  /* Empty / Error / Closed States */

  .empty-state {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 10px;
    padding: 28px 20px;
    text-align: center;
  }

  .empty-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
  }

  .empty-sub {
    font-size: 11.5px;
    color: var(--fg-muted);
    max-width: 480px;
    line-height: 1.5;
  }

  .empty-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-top: 2px;
  }

  .capture-btn {
    padding: 5px 14px;
    font-weight: 600;
  }

  .err-text {
    color: var(--err);
  }

  .dim {
    color: var(--fg-dim);
    font-size: 10.5px;
  }

  /* DOM Refs & Console Lists */

  .inspector-list {
    list-style: none;
    margin: 0;
    padding: 4px 8px;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }

  .inspector-row {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 4px 6px;
    font-size: 11.5px;
    border-bottom: 1px solid color-mix(in srgb, var(--border) 45%, transparent);
    min-width: 0;
  }

  .inspector-row:hover {
    background: var(--bg-hover);
  }

  .inspector-row.row-tainted {
    background: color-mix(in srgb, var(--err) 6%, transparent);
  }

  .ref-badge {
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, var(--bg-elevated));
    border: 1px solid color-mix(in srgb, var(--accent) 45%, var(--border));
    padding: 0 5px;
    font-size: 10.5px;
    font-weight: 600;
    flex-shrink: 0;
    min-width: 40px;
    text-align: center;
  }

  .ref-role {
    color: var(--fg-muted);
    flex-shrink: 0;
    font-size: 11px;
  }

  .ref-tag-dim {
    color: var(--fg-dim);
  }

  .ref-label {
    color: var(--fg);
    flex: 1;
    min-width: 0;
  }

  .ref-val {
    color: var(--fg-dim);
    max-width: 180px;
    font-size: 10.5px;
  }

  .badge-tainted,
  .badge-blocked {
    font-size: 9.5px;
    padding: 0 5px;
    border: 1px solid var(--err);
    color: var(--err);
    background: color-mix(in srgb, var(--err) 10%, transparent);
    flex-shrink: 0;
    white-space: nowrap;
  }

  .badge-redacted {
    font-size: 9.5px;
    padding: 0 5px;
    border: 1px solid var(--warn);
    color: var(--warn);
    background: color-mix(in srgb, var(--warn) 10%, transparent);
    flex-shrink: 0;
    white-space: nowrap;
  }

  .badge-ok {
    font-size: 9.5px;
    padding: 0 5px;
    border: 1px solid var(--ok);
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 10%, transparent);
    flex-shrink: 0;
    white-space: nowrap;
  }

  .badge-accent {
    font-size: 9.5px;
    padding: 0 5px;
    border: 1px solid var(--accent);
    color: var(--accent);
    flex-shrink: 0;
    white-space: nowrap;
  }

  .badge-muted {
    font-size: 9.5px;
    padding: 0 5px;
    border: 1px solid var(--border);
    color: var(--fg-dim);
    flex-shrink: 0;
    max-width: 160px;
    white-space: nowrap;
  }

  /* Network Table */

  .net-table-wrap {
    width: 100%;
    overflow-x: auto;
  }

  .net-table {
    width: 100%;
    border-collapse: collapse;
    table-layout: fixed;
    font-size: 11px;
  }

  .net-table th {
    text-align: left;
    font-size: 10px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--fg-dim);
    padding: 5px 8px;
    background: var(--bg-code);
    border-bottom: 1px solid var(--border);
    position: sticky;
    top: 0;
    z-index: 1;
  }

  .net-table td {
    padding: 4px 8px;
    border-bottom: 1px solid color-mix(in srgb, var(--border) 45%, transparent);
    vertical-align: middle;
  }

  .net-table tbody tr:hover {
    background: var(--bg-hover);
  }

  .net-table tbody tr.row-blocked {
    background: color-mix(in srgb, var(--err) 9%, transparent);
  }

  .col-method {
    width: 66px;
  }

  .col-status {
    width: 58px;
  }

  .col-host {
    width: 170px;
    color: var(--fg-muted);
  }

  .col-url {
    color: var(--fg);
  }

  .col-policy {
    width: 190px;
  }

  .net-method {
    color: var(--accent);
    font-weight: 600;
  }

  .net-status {
    font-weight: 600;
  }

  .net-status.status-ok {
    color: var(--ok);
  }

  .net-status.status-accent {
    color: var(--accent);
  }

  .net-status.status-err {
    color: var(--err);
  }

  .net-status.status-dim {
    color: var(--fg-dim);
  }

  /* Console Stream */

  .con-level {
    min-width: 48px;
    text-transform: uppercase;
    font-size: 9.5px;
    font-weight: 700;
    flex-shrink: 0;
    padding: 0 4px;
    border: 1px solid var(--border);
    text-align: center;
    color: var(--fg-muted);
  }

  .con-level.level-error {
    color: var(--err);
    border-color: color-mix(in srgb, var(--err) 60%, var(--border));
    background: color-mix(in srgb, var(--err) 10%, transparent);
  }

  .con-level.level-warn,
  .con-level.level-warning {
    color: var(--warn);
    border-color: color-mix(in srgb, var(--warn) 60%, var(--border));
    background: color-mix(in srgb, var(--warn) 10%, transparent);
  }

  .con-level.level-info {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 60%, var(--border));
  }

  .con-time {
    color: var(--fg-dim);
    font-size: 10.5px;
    flex-shrink: 0;
  }

  .con-text {
    flex: 1;
    min-width: 0;
    word-break: break-word;
    color: var(--fg);
  }

  .con-source {
    color: var(--fg-dim);
    max-width: 180px;
    flex-shrink: 0;
    font-size: 10.5px;
  }

  /* On-Demand Snapshot View */

  .snapshot-view {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 8px 10px;
  }

  .snapshot-meta {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    flex-shrink: 0;
  }

  .snapshot-stage {
    flex: 1;
    min-height: 0;
    display: flex;
    align-items: flex-start;
    justify-content: center;
    overflow: auto;
    padding: 8px;
    background: var(--bg-code);
    border: 1px solid var(--border);
  }

  .snapshot-img {
    max-width: 100%;
    height: auto;
    display: block;
    border: 1px solid var(--border);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
