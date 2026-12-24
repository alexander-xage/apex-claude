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

<div class="browser-pane" data-slot="browser-pane" class:focused>
  <!-- Sleek Minimalist Top Chrome Bar -->
  <header class="chrome-bar" data-slot="browser-chrome">
    <div class="nav-group" role="group" aria-label="Browser history">
      <button
        type="button"
        class="icon-chrome-btn"
        title="Back"
        aria-label="Back"
        disabled={navigating || tabNotFound}
        onclick={() => void handleNavigate('back')}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M10 3.5 5.5 8 10 12.5" />
        </svg>
      </button>
      <button
        type="button"
        class="icon-chrome-btn"
        title="Forward"
        aria-label="Forward"
        disabled={navigating || tabNotFound}
        onclick={() => void handleNavigate('forward')}
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M6 3.5 10.5 8 6 12.5" />
        </svg>
      </button>
      <button
        type="button"
        class="icon-chrome-btn"
        title="Reload"
        aria-label="Reload"
        disabled={navigating || tabNotFound}
        onclick={() => void handleNavigate('reload')}
      >
        <svg class:spinning={navigating} viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M13.5 8a5.5 5.5 0 1 1-1.4-3.65" />
          <path d="M13.5 2.75v2.75h-2.75" />
        </svg>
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
        {#if urlSecurity.kind === 'https'}
          <svg viewBox="0 0 16 16" width="12.5" height="12.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <rect x="3.5" y="7.25" width="9" height="6.25" rx="1.5" />
            <path d="M5.5 7.25V5.25a2.5 2.5 0 0 1 5 0v2" />
          </svg>
        {:else if urlSecurity.kind === 'local'}
          <svg viewBox="0 0 16 16" width="12.5" height="12.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M2.5 7.25 8 2.75l5.5 4.5" />
            <path d="M4.25 6.5V13h7.5V6.5" />
          </svg>
        {:else if urlSecurity.kind === 'http'}
          <svg viewBox="0 0 16 16" width="12.5" height="12.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M8 2.5 14 13H2L8 2.5Z" />
            <path d="M8 6.25v3" />
            <circle cx="8" cy="11.25" r="0.5" fill="currentColor" />
          </svg>
        {:else}
          <svg viewBox="0 0 16 16" width="12.5" height="12.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="8" cy="8" r="5.5" />
            <path d="M2.75 8h10.5M8 2.5c1.6 1.5 2.25 3.4 2.25 5.5S9.6 12 8 13.5C6.4 12 5.75 10.1 5.75 8S6.4 4 8 2.5Z" />
          </svg>
        {/if}
      </span>
      <input
        bind:this={urlInputEl}
        type="text"
        name="browser-url"
        class="url-input"
        bind:value={urlDraft}
        placeholder="Enter URL (e.g. example.com)…"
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
          <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M5 11 11.5 4.5M6.5 4.5h5v5" />
          </svg>
          <span>{focusButtonLabel}</span>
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
        <span class="mode-dot" aria-hidden="true"></span>
        <span>{inputMode === 'agent' ? 'Agent' : 'Human'}</span>
      </button>

      <div class="vault-wrap" bind:this={vaultPopoverEl}>
        <button
          type="button"
          class="chrome-btn vault-btn"
          class:has-matches={vaultMatches.length > 0}
          class:active={vaultPopoverOpen}
          aria-expanded={vaultPopoverOpen}
          aria-haspopup="dialog"
          title="Blind Vault autofill for the committed origin"
          disabled={tabNotFound}
          onclick={() => (vaultPopoverOpen = !vaultPopoverOpen)}
        >
          <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="5.75" cy="9.25" r="2.75" />
            <path d="M7.75 7.25 13 2m-2.25 2.25 1.75 1.75M12 3l1.5 1.5" />
          </svg>
          <span>Vault</span>
          {#if vaultMatches.length > 0}
            <span class="pill-count">{vaultMatches.length}</span>
          {/if}
        </button>

        {#if vaultPopoverOpen}
          <div class="vault-popover" role="dialog" aria-label="Vault autofill matches">
            <div class="vault-pop-head">
              <div class="vault-pop-title-row">
                <span class="vault-pop-title">Vault Autofill</span>
                <span class="vault-pop-origin truncate" translate="no">
                  {tab?.origin || 'no origin'}
                </span>
              </div>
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
                  <div class="vault-pop-label">Passwords</div>
                  {#each passwordMatches as m (m.id)}
                    <div class="vault-pop-row">
                      <div class="vault-pop-meta">
                        <span class="vault-pop-name truncate">{m.name}</span>
                        {#if m.username}
                          <span class="vault-pop-sub truncate" translate="no">{m.username}</span>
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
                  <div class="vault-pop-label">Live 2FA / TOTP</div>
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
                            <code class="totp-code" translate="no">{formatTotpCode(entry.code)}</code>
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
          class="icon-chrome-btn"
          title="Toggle Chromium DevTools for this tab"
          aria-label="Toggle Chromium DevTools"
          disabled={actionBusy || tabNotFound}
          onclick={() => void handleToggleDevTools()}
        >
          <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="m5.25 4.5-3 3.5 3 3.5M10.75 4.5l3 3.5-3 3.5M8.75 3.5 7.25 12.5" />
          </svg>
        </button>

        <button
          type="button"
          class="chrome-btn inspector-toggle-btn"
          class:active={inspectorOpen}
          aria-pressed={inspectorOpen}
          title={inspectorOpen
            ? 'Collapse Agent Inspector drawer'
            : 'Open Agent Inspector (DOM Refs, Network, Console, Snapshot)'}
          disabled={tabNotFound}
          onclick={handleToggleInspector}
        >
          <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <rect x="2.25" y="2.75" width="11.5" height="10.5" rx="1.75" />
            <path d="M9.75 2.75v10.5" />
          </svg>
          <span>Inspect</span>
        </button>
      {/if}
    </div>
  </header>

  <!-- Status & Handoff Header -->
  {#if isAwaitingHuman}
    <div class="human-banner" role="alert">
      <div class="human-banner-text">
        <span class="human-tag">Human action required</span>
        <span>
          {#if isEmbedded}
            {activeHumanReason} — Complete verification or SSO in the browser below, then click Resume Agent.
          {:else}
            {activeHumanReason} — Complete verification or SSO in the {browserWindowLabel} window, then click Resume Agent.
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
            {focusButtonLabel}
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
                  Fill {m.name}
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
                  2FA {m.name}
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
            Vault-tainted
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

        <span
          class="session-origin truncate"
          title={tab?.origin || effectiveUrl || 'about:blank'}
          translate="no"
        >
          {tab?.origin || effectiveUrl || 'about:blank'}
        </span>

        {#if tab?.hasTaintedFields}
          <span
            class="badge-tainted"
            title="Page contains Vault-tainted secret fields; agent JS reads are blocked/redacted"
          >
            Vault-tainted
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
            Reload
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
                Fill {m.name}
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
                2FA {m.name}
              </button>
            {/each}
          </div>
        {/if}
      </div>
    </div>
  {/if}

  {#if paneError}
    <div class="notice-strip err" role="alert">
      <span class="truncate">{paneError}</span>
      <button
        type="button"
        class="strip-dismiss"
        aria-label="Dismiss error"
        onclick={() => (paneError = null)}
      >
        ×
      </button>
    </div>
  {:else if notice}
    <div class="notice-strip ok" role="status" aria-live="polite">
      <span class="truncate">{notice}</span>
      <button
        type="button"
        class="strip-dismiss"
        aria-label="Dismiss notice"
        onclick={() => (notice = null)}
      >
        ×
      </button>
    </div>
  {/if}

  {#snippet inspectorSection()}
  <section class="inspector" data-slot="browser-inspector" aria-label="Browser Control Center Inspector">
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
            name="dom-ref-filter"
            autocomplete="off"
            spellcheck="false"
            class="filter-input"
            bind:value={refSearch}
            placeholder="Filter @e refs…"
            aria-label="Filter DOM refs"
            disabled={tabNotFound}
          />
          <span class="epoch-badge" title="Current snapshot epoch" translate="no">
            epoch:{snapshotEpoch}
          </span>
          <button
            type="button"
            class="chrome-btn"
            disabled={inspectorLoading || tabNotFound}
            onclick={() => void refreshInspectorTab('refs')}
          >
            {inspectorLoading ? 'Refreshing…' : 'Refresh'}
          </button>
        {:else if activeTab === 'network'}
          <button
            type="button"
            class="chrome-btn"
            disabled={inspectorLoading || tabNotFound}
            onclick={() => void refreshInspectorTab('network')}
          >
            {inspectorLoading ? 'Refreshing…' : 'Refresh'}
          </button>
        {:else if activeTab === 'console'}
          <button
            type="button"
            class="chrome-btn"
            disabled={inspectorLoading || tabNotFound}
            onclick={() => void refreshInspectorTab('console')}
          >
            {inspectorLoading ? 'Refreshing…' : 'Refresh'}
          </button>
        {:else if capturedSnapshot}
          <button
            type="button"
            class="chrome-btn primary"
            disabled={capturingSnapshot || tabNotFound}
            onclick={() => void handleCaptureSnapshot()}
          >
            {capturingSnapshot ? 'Capturing…' : 'Recapture'}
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
            Tab <code translate="no">{tabId}</code> is no longer open in the {browserWindowLabel} browser session.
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
              Reload Tab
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
                Navigate in the URL bar or click Refresh to index interactive elements (@e1..@eN).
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
                {inspectorLoading ? 'Refreshing…' : 'Refresh Snapshot'}
              </button>
            {/if}
          </div>
        {:else}
          <ul class="inspector-list">
            {#each filteredRefs as r (r.ref)}
              {@const isSensitive = Boolean(r.tainted || r.inputType === 'password')}
              <li class="inspector-row ref-row" class:row-tainted={r.tainted}>
                <code class="ref-badge" translate="no">{r.ref}</code>
                <span class="ref-role" title={`tag: <${r.tag}>`} translate="no">
                  {r.role}{#if r.tag && r.tag !== r.role}<span class="ref-tag-dim">·{r.tag}</span>{/if}{#if r.inputType}[{r.inputType}]{/if}
                </span>
                <span
                  class="ref-label truncate"
                  title={r.label || r.name || r.text || r.placeholder || r.tag}
                >
                  {r.label || r.name || r.text || r.placeholder || `<${r.tag}>`}
                </span>
                {#if r.tainted}
                  <span
                    class="badge-tainted"
                    title="Vault-filled secret field protected by isolated-world WeakSet taint"
                  >
                    Tainted
                  </span>
                {/if}
                {#if isSensitive}
                  <span class="badge-redacted" translate="no">[REDACTED:vault]</span>
                {:else if r.value}
                  <span class="ref-val truncate" title={r.value} translate="no">="{r.value}"</span>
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
              {inspectorLoading ? 'Refreshing…' : 'Refresh Network'}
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
                    <td class="col-method">
                      <span class="net-method" translate="no">{n.method}</span>
                    </td>
                    <td class="col-status">
                      <span class="net-status {formatStatusClass(n.status, n.blocked)}" translate="no">
                        {n.blocked ? 'BLK' : n.status || '—'}
                      </span>
                    </td>
                    <td class="col-host truncate" title={host} translate="no">{host || '—'}</td>
                    <td class="col-url truncate" title={n.url} translate="no">{n.url}</td>
                    <td class="col-policy">
                      {#if n.blocked}
                        <span
                          class="badge-blocked"
                          title={n.blockReason || 'Blocked by SSRF/exfiltration policy'}
                        >
                          Blocked{n.blockReason ? ` · ${n.blockReason}` : ''}
                        </span>
                      {:else if n.contentType}
                        <span class="badge-muted truncate" title={n.contentType} translate="no">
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
              {inspectorLoading ? 'Refreshing…' : 'Refresh Console'}
            </button>
          </div>
        {:else}
          <ul class="inspector-list">
            {#each consoleEntries as c (`${c.seq}-${c.timestamp}`)}
              <li class="inspector-row console-row">
                <span class="con-level level-{c.level.toLowerCase()}" translate="no">{c.level}</span>
                <span class="con-time" title={c.timestamp} translate="no">
                  {formatTimestamp(c.timestamp)}
                </span>
                <span class="con-text">{c.text}</span>
                {#if c.sourceUrl}
                  <span class="con-source truncate" title={c.sourceUrl} translate="no">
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
                  {focusButtonLabel}
                </button>
              {/if}
            </div>
          </div>
        {:else}
          <div class="snapshot-view">
            <div class="snapshot-meta">
              <span class="badge-muted mono-meta">
                {capturedSnapshot.width}×{capturedSnapshot.height} · {capturedSnapshot.mimeType}
              </span>
              {#if (capturedSnapshot.redactedCount ?? 0) > 0}
                <span class="badge-tainted">
                  {capturedSnapshot.redactedCount} sensitive {capturedSnapshot.redactedCount === 1 ? 'field' : 'fields'} redacted
                </span>
              {:else}
                <span class="badge-ok">Vault redaction verified (0 sensitive fields)</span>
              {/if}
              {#if capturedAt}
                <span class="dim mono-meta">Captured {capturedAt}</span>
              {/if}
            </div>
            <div class="snapshot-stage">
              <img
                class="snapshot-img"
                src={snapshotImageSrc}
                width={capturedSnapshot.width || undefined}
                height={capturedSnapshot.height || undefined}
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
              Tab <code translate="no">{tabId}</code> is no longer open in the embedded Chromium session.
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
                Reload Tab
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
    position: relative;
    display: flex;
    flex-direction: column;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 13px;
  }

  /* Top Chrome Bar (Arc / Chrome minimalist) */

  .chrome-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 10px;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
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

  .icon-chrome-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .icon-chrome-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--fg);
  }

  .icon-chrome-btn:disabled {
    opacity: 0.35;
    cursor: default;
  }

  .spinning {
    animation: browser-spin 0.9s linear infinite;
  }

  @keyframes browser-spin {
    from {
      transform: rotate(0deg);
    }
    to {
      transform: rotate(360deg);
    }
  }

  /* Rounded Address Bar Pill */
  .url-form {
    flex: 1 1 200px;
    min-width: 150px;
    display: flex;
    align-items: center;
    gap: 7px;
    padding: 3px 5px 3px 10px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .url-form:focus-within {
    background: var(--bg);
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .url-scheme {
    display: inline-flex;
    align-items: center;
    justify-content: center;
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
    font-size: 12px;
    padding: 2px 0;
  }

  .url-input:focus,
  .url-input:focus-visible {
    outline: 2px solid transparent;
    border-color: transparent;
    background: transparent;
    box-shadow: none;
  }

  .url-go-btn {
    border: 1px solid transparent;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 11px;
    font-weight: 500;
    padding: 2px 8px;
    line-height: 1.4;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .url-go-btn:hover:not(:disabled) {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .url-go-btn:disabled {
    opacity: 0.35;
    cursor: default;
  }

  .engine-pill {
    font-size: 10.5px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    color: var(--fg-dim);
    user-select: none;
    flex-shrink: 0;
  }

  .chrome-btn {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    font-size: 11.5px;
    font-weight: 500;
    padding: 4px 9px;
    line-height: 1.3;
    cursor: pointer;
    white-space: nowrap;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .chrome-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border);
    color: var(--fg);
  }

  .chrome-btn:disabled {
    opacity: 0.4;
    cursor: default;
  }

  .chrome-btn.active,
  .chrome-btn.primary {
    border-color: color-mix(in srgb, var(--accent) 35%, transparent);
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .chrome-btn.primary:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
    border-color: color-mix(in srgb, var(--accent) 55%, transparent);
    color: var(--accent);
  }

  .chrome-btn.focus-browser-btn {
    border-color: color-mix(in srgb, var(--accent) 35%, transparent);
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .chrome-btn.focus-browser-btn:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
  }

  .chrome-btn.mode-pill {
    border-radius: var(--radius-pill, 999px);
    padding: 3px 9px;
  }

  .mode-dot {
    width: 6px;
    height: 6px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .chrome-btn.mode-agent {
    border-color: transparent;
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .chrome-btn.mode-agent .mode-dot {
    background: var(--ok);
  }

  .chrome-btn.mode-human {
    border-color: transparent;
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
  }

  .chrome-btn.mode-human .mode-dot {
    background: var(--warn);
  }

  .chrome-btn.vault-btn {
    background: transparent;
    border-color: transparent;
  }

  .chrome-btn.vault-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: transparent;
  }

  .chrome-btn.vault-btn.has-matches,
  .chrome-btn.vault-btn.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 30%, transparent);
    color: var(--accent);
  }

  .chrome-btn.inspector-toggle-btn {
    background: transparent;
    border-color: transparent;
  }

  .chrome-btn.inspector-toggle-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: transparent;
  }

  .chrome-btn.inspector-toggle-btn.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 30%, transparent);
    color: var(--accent);
  }

  .pill-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10px;
    font-weight: 600;
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
    background: color-mix(in srgb, var(--accent) 18%, transparent);
  }

  .icon-chrome-btn:focus-visible,
  .url-go-btn:focus-visible,
  .chrome-btn:focus-visible,
  .vault-chip:focus-visible,
  .strip-dismiss:focus-visible,
  .inspector-tab:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -1px;
  }

  /* Vault Autofill Popover */

  .vault-wrap {
    position: relative;
  }

  .vault-popover {
    position: absolute;
    top: calc(100% + 6px);
    right: 0;
    z-index: 40;
    width: 336px;
    max-width: 85vw;
    max-height: 70vh;
    overflow-y: auto;
    overscroll-behavior: contain;
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border);
    border-radius: var(--radius-lg, 12px);
    padding: 12px;
    display: flex;
    flex-direction: column;
    gap: 10px;
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
  }

  .vault-pop-head {
    display: flex;
    flex-direction: column;
    gap: 3px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding-bottom: 8px;
    min-width: 0;
  }

  .vault-pop-title-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    min-width: 0;
  }

  .vault-pop-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
    flex-shrink: 0;
  }

  .vault-pop-origin {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-muted);
    min-width: 0;
  }

  .vault-pop-note {
    font-size: 11px;
    color: var(--fg-dim);
  }

  .vault-pop-empty {
    font-size: 12px;
    color: var(--fg-muted);
    padding: 6px 2px;
    line-height: 1.45;
  }

  .vault-pop-group {
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .vault-pop-label {
    font-size: 11px;
    font-weight: 600;
    color: var(--fg-dim);
  }

  .vault-pop-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 7px 9px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    min-width: 0;
  }

  .vault-pop-meta {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .vault-pop-name {
    color: var(--fg);
    font-size: 12px;
    font-weight: 600;
  }

  .vault-pop-sub {
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-size: 11px;
  }

  .totp-live {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    margin-top: 2px;
  }

  .totp-code {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--accent);
    font-size: 12.5px;
    font-weight: 700;
    letter-spacing: 0.06em;
  }

  .totp-rem {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    color: var(--fg-muted);
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .totp-rem.expiring {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  /* Status & Handoff Header */

  .human-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 8px 12px;
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-bottom: 1px solid color-mix(in srgb, var(--warn) 35%, transparent);
    color: var(--fg);
    font-size: 12px;
    flex-shrink: 0;
    flex-wrap: wrap;
  }

  .human-banner-text {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex: 1;
    flex-wrap: wrap;
  }

  .human-tag {
    font-size: 11px;
    font-weight: 600;
    color: var(--warn);
    background: color-mix(in srgb, var(--warn) 18%, transparent);
    padding: 1px 8px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .human-banner-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .resume-btn {
    border-color: color-mix(in srgb, var(--ok) 40%, transparent);
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    font-weight: 600;
  }

  .resume-btn:hover:not(:disabled) {
    background: color-mix(in srgb, var(--ok) 20%, transparent);
    border-color: var(--ok);
    color: var(--ok);
  }

  .session-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 6px 12px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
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
    gap: 6px;
    font-size: 11px;
    font-weight: 500;
    padding: 2px 9px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    white-space: nowrap;
    flex-shrink: 0;
  }

  .session-dot {
    width: 6px;
    height: 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--fg-dim);
  }

  .session-pill.status-live {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .session-pill.status-live .session-dot {
    background: var(--ok);
  }

  .session-pill.status-crashed {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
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
    font-size: 12px;
    max-width: 240px;
  }

  .session-origin {
    font-family: var(--font-mono);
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
    gap: 5px;
    flex-wrap: wrap;
  }

  .vault-chip {
    border: 1px solid color-mix(in srgb, var(--accent) 32%, transparent);
    border-radius: var(--radius-pill, 999px);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    font-size: 11px;
    font-weight: 500;
    padding: 2px 9px;
    cursor: pointer;
    white-space: nowrap;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .vault-chip:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
  }

  .vault-chip.totp-chip {
    border-color: color-mix(in srgb, var(--ok) 32%, transparent);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    color: var(--ok);
  }

  .vault-chip.totp-chip:hover:not(:disabled) {
    background: color-mix(in srgb, var(--ok) 20%, transparent);
  }

  .vault-chip:disabled {
    opacity: 0.4;
    cursor: default;
  }

  /* Inline Notice / Error Strip */

  .notice-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 12px;
    font-size: 12px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
  }

  .notice-strip.err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .notice-strip.ok {
    position: absolute;
    bottom: 14px;
    right: 14px;
    z-index: 25;
    max-width: min(420px, calc(100% - 28px));
    padding: 6px 10px 6px 13px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid color-mix(in srgb, var(--ok) 38%, var(--border));
    background: color-mix(in srgb, var(--ok) 14%, var(--bg-surface, var(--bg-elevated)));
    color: var(--ok);
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
    backdrop-filter: blur(10px);
    -webkit-backdrop-filter: blur(10px);
  }

  .strip-dismiss {
    border: none;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: inherit;
    cursor: pointer;
    font-size: 14px;
    padding: 0 5px;
    line-height: 1.2;
    touch-action: manipulation;
  }

  .strip-dismiss:hover {
    background: var(--bg-hover);
  }

  /* Native Embedded Chromium Workspace & Viewport Slot */

  .quick-vault-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 5px 10px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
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
    background: var(--bg-code);
    overflow: hidden;
  }

  .overlay-paused {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 8px;
    padding: 20px;
    text-align: center;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    user-select: none;
  }

  .overlay-paused-pill {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg-muted);
    padding: 4px 12px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
  }

  .overlay-paused-sub {
    font-size: 12px;
    color: var(--fg-dim);
  }

  .inspector-drawer {
    flex: 0 0 clamp(300px, 38%, 490px);
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    border-left: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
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
      border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    }
  }

  /* Refined Console / Network / Refs Inspector with Clean Hairline Tabs */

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
    padding: 0 10px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
    flex-wrap: wrap;
    min-height: 36px;
  }

  .inspector-tabs {
    display: flex;
    align-items: center;
    gap: 2px;
    flex-wrap: wrap;
  }

  .inspector-controls {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 4px 0;
    flex-wrap: wrap;
  }

  .inspector-tab {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: none;
    border-bottom: 2px solid transparent;
    border-radius: var(--radius-xs, 4px) var(--radius-xs, 4px) 0 0;
    background: transparent;
    color: var(--fg-muted);
    font-size: 12px;
    font-weight: 500;
    padding: 8px 9px 6px;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .inspector-tab:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .inspector-tab.selected {
    color: var(--fg);
    border-bottom-color: var(--accent);
    font-weight: 600;
  }

  .tab-count {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10px;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
  }

  .inspector-tab.selected .tab-count {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .tab-alert {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10px;
    font-weight: 600;
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .filter-input {
    width: 164px;
    padding: 3px 8px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11.5px;
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .filter-input:focus-visible {
    outline: 2px solid transparent;
    background: var(--bg);
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .epoch-badge {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
    color: var(--fg-dim);
    padding: 0 4px;
  }

  .inspector-body {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
    overscroll-behavior: contain;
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
    padding: 32px 24px;
    text-align: center;
  }

  .empty-title {
    font-size: 14px;
    font-weight: 600;
    color: var(--fg);
    text-wrap: balance;
  }

  .empty-sub {
    font-size: 12.5px;
    color: var(--fg-muted);
    max-width: 440px;
    line-height: 1.55;
    text-wrap: pretty;
  }

  .empty-sub code {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
  }

  .empty-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-top: 4px;
  }

  .capture-btn {
    padding: 6px 14px;
    font-weight: 600;
  }

  .err-text {
    color: var(--err);
  }

  .dim {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .mono-meta {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  /* DOM Refs & Console Lists */

  .inspector-list {
    list-style: none;
    margin: 0;
    padding: 6px 8px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .inspector-row {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 5px 8px;
    border-radius: var(--radius-sm, 6px);
    font-size: 12px;
    min-width: 0;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .inspector-row:hover {
    background: var(--bg-hover);
  }

  .inspector-row.row-tainted {
    background: var(--err-soft, color-mix(in srgb, var(--err) 10%, transparent));
  }

  .ref-badge {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-radius: var(--radius-xs, 4px);
    padding: 1px 6px;
    font-size: 11px;
    font-weight: 600;
    flex-shrink: 0;
    min-width: 38px;
    text-align: center;
  }

  .ref-role {
    font-family: var(--font-mono);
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
    font-family: var(--font-mono);
    color: var(--fg-dim);
    max-width: 180px;
    font-size: 11px;
  }

  .badge-tainted,
  .badge-blocked,
  .badge-redacted,
  .badge-ok,
  .badge-accent,
  .badge-muted {
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
    white-space: nowrap;
  }

  .badge-tainted,
  .badge-blocked {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .badge-redacted {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .badge-ok {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .badge-accent {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .badge-muted {
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    max-width: 170px;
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
    font-size: 11.5px;
  }

  .net-table th {
    text-align: left;
    font-size: 11px;
    font-weight: 600;
    color: var(--fg-dim);
    padding: 7px 10px;
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    position: sticky;
    top: 0;
    z-index: 1;
  }

  .net-table td {
    padding: 6px 10px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    vertical-align: middle;
    font-family: var(--font-mono);
  }

  .net-table tbody tr:hover {
    background: var(--bg-hover);
  }

  .net-table tbody tr.row-blocked {
    background: var(--err-soft, color-mix(in srgb, var(--err) 10%, transparent));
  }

  .col-method {
    width: 68px;
  }

  .col-status {
    width: 60px;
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
    font-variant-numeric: tabular-nums;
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

  .console-row {
    align-items: baseline;
    font-family: var(--font-mono);
    font-size: 11.5px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: 0;
  }

  .con-level {
    min-width: 50px;
    text-transform: uppercase;
    font-size: 9.5px;
    font-weight: 600;
    flex-shrink: 0;
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    text-align: center;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .con-level.level-error {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .con-level.level-warn,
  .con-level.level-warning {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .con-level.level-info {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .con-time {
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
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
    gap: 10px;
    padding: 12px 14px;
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
    overscroll-behavior: contain;
    padding: 12px;
    background: var(--bg-code);
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .snapshot-img {
    max-width: 100%;
    height: auto;
    display: block;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (prefers-reduced-motion: reduce) {
    .spinning {
      animation: none;
    }

    .icon-chrome-btn,
    .url-form,
    .url-go-btn,
    .chrome-btn,
    .vault-chip,
    .inspector-tab,
    .filter-input,
    .inspector-row {
      transition: none;
    }
  }
</style>
