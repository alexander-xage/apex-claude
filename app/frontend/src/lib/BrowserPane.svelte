<script lang="ts">
  import { formatError, normalizeBrowserDOMRef, type BackendClient } from './backend';
  import type {
    BrowserConsoleEntry,
    BrowserDOMRef,
    BrowserInputEvent,
    BrowserInputMode,
    BrowserNetworkEntry,
    BrowserTabInfo,
  } from './types';

  interface Props {
    client: BackendClient;
    tabId: string;
    focused?: boolean;
    onLabelChange?: (label: string) => void;
    onReopenTab?: (newTab: BrowserTabInfo) => void;
  }

  let {
    client,
    tabId,
    focused = false,
    onLabelChange,
    onReopenTab,
  }: Props = $props();

  type DrawerTab = 'refs' | 'network' | 'console';
  type StreamStatus = 'connecting' | 'live' | 'disconnected' | 'error';

  let tab = $state<BrowserTabInfo | null>(null);
  let urlDraft = $state('');
  let urlFocused = $state(false);
  let navigating = $state(false);
  let actionBusy = $state(false);
  let paneError = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let noticeTimer: ReturnType<typeof setTimeout> | null = null;
  let tabNotFound = $state(false);

  // Human handoff state (kept in sync with tab.state + onBrowserHumanRequired)
  let humanBannerReason = $state('');
  let agentModePromptVisible = $state(false);

  // Overlays & controls
  let showRefsOverlay = $state(false);
  let hoveredRefId = $state<string | null>(null);
  let vaultPopoverOpen = $state(false);
  let vaultPopoverEl = $state<HTMLDivElement | null>(null);
  let drawerOpen = $state(false);
  let drawerTab = $state<DrawerTab>('refs');
  let drawerLoading = $state(false);
  let refSearch = $state('');

  // Inspector data
  let refs = $state<BrowserDOMRef[]>([]);
  let snapshotEpoch = $state(0);
  let networkEntries = $state<BrowserNetworkEntry[]>([]);
  let consoleEntries = $state<BrowserConsoleEntry[]>([]);

  // Viewport canvas & WebSocket state
  let stageEl = $state<HTMLDivElement | null>(null);
  let canvasEl = $state<HTMLCanvasElement | null>(null);
  let streamStatus = $state<StreamStatus>('connecting');
  let streamError = $state<string | null>(null);
  let hasFrame = $state(false);
  let logicalWidth = $state(1280);
  let logicalHeight = $state(800);
  let activeWs: WebSocket | null = null;
  let lastPointerMoveMs = 0;

  let effectiveUrl = $derived(tab?.committedUrl || tab?.url || '');
  let inputMode = $derived<BrowserInputMode>(tab?.inputMode ?? 'agent');
  let isAwaitingHuman = $derived(tab?.state === 'awaiting_human' || Boolean(humanBannerReason));
  let activeHumanReason = $derived(
    tab?.humanReason || humanBannerReason || 'Verification or SSO required',
  );
  let vaultMatches = $derived(tab?.vaultMatches ?? []);
  let passwordMatches = $derived(vaultMatches.filter((m) => m.kind === 'password'));
  let authCodeMatches = $derived(vaultMatches.filter((m) => m.kind === 'auth_code'));
  let nativeOpen = $derived(Boolean(tab?.nativeWindowOpen));

  let engineLabel = $derived.by(() => {
    const raw = (tab?.engine || '').toLowerCase();
    if (raw.includes('servo')) return 'Servo';
    if (raw.includes('gecko') || raw.includes('firefox')) return 'Gecko';
    if (raw.includes('mock')) return 'Mock';
    return tab?.engine ? tab.engine : 'Mozilla';
  });

  let urlSecurity = $derived.by((): { glyph: string; kind: 'https' | 'local' | 'http' | 'blank'; title: string } => {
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
    return { glyph: '⚠', kind: 'http', title: 'Insecure HTTP origin (Vault autofill disabled)' };
  });

  let filteredRefs = $derived.by(() => {
    const q = refSearch.trim().toLowerCase();
    if (!q) return refs;
    return refs.filter((r) => {
      const hay = [r.ref, r.role, r.tag, r.name ?? '', r.label ?? '', r.text ?? '', r.placeholder ?? '']
        .join(' ')
        .toLowerCase();
      return hay.includes(q);
    });
  });

  let visibleOverlayRefs = $derived(
    refs.filter((r) => r.rect && r.rect.width > 0 && r.rect.height > 0),
  );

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

  function applyTabInfo(next: BrowserTabInfo): void {
    tab = next;
    tabNotFound = false;
    if (next.width > 0 && next.height > 0) {
      logicalWidth = next.width;
      logicalHeight = next.height;
    }
    if (next.snapshotEpoch > 0) {
      snapshotEpoch = next.snapshotEpoch;
    }
    if (!urlFocused) {
      urlDraft = next.committedUrl || next.url || '';
    }
    if (next.state === 'awaiting_human') {
      humanBannerReason = next.humanReason || humanBannerReason || 'Verification required';
    } else {
      humanBannerReason = '';
    }
    const label = next.title || next.committedUrl || next.url || 'Browser';
    onLabelChange?.(label);
  }

  async function refreshTabMeta(): Promise<void> {
    try {
      const list = await client.listTabs();
      const found = list.find((t) => t.tabId === tabId);
      if (found) {
        applyTabInfo(found);
      } else {
        tabNotFound = true;
      }
    } catch (err) {
      paneError = formatError(err);
    }
  }

  async function refreshSnapshot(): Promise<void> {
    if (!tabId || tabNotFound) return;
    drawerLoading = true;
    try {
      const snap = await client.getSnapshot(tabId, 'interactive');
      refs = snap.refs;
      if (snap.snapshotEpoch > 0) snapshotEpoch = snap.snapshotEpoch;
      if (snap.humanRequired) {
        humanBannerReason = snap.humanReason || 'Human verification required';
      }
    } catch (err) {
      paneError = formatError(err);
    } finally {
      drawerLoading = false;
    }
  }

  async function refreshDrawerData(targetTab: DrawerTab = drawerTab): Promise<void> {
    if (!tabId || tabNotFound) return;
    drawerLoading = true;
    try {
      if (targetTab === 'refs') {
        const snap = await client.getSnapshot(tabId, 'interactive');
        refs = snap.refs;
        if (snap.snapshotEpoch > 0) snapshotEpoch = snap.snapshotEpoch;
      } else if (targetTab === 'network') {
        networkEntries = await client.getNetwork(tabId, 200);
      } else {
        consoleEntries = await client.getConsole(tabId, 200);
      }
    } catch (err) {
      paneError = formatError(err);
    } finally {
      drawerLoading = false;
    }
  }

  // Subscribe to backend browser events + hydrate tab info for this tabId.
  $effect(() => {
    const currentTabId = tabId;
    tab = null;
    tabNotFound = false;
    paneError = null;
    humanBannerReason = '';
    refs = [];
    networkEntries = [];
    consoleEntries = [];
    hasFrame = false;

    const offChanged = client.onBrowserChanged((tabs) => {
      const match = tabs.find((t) => t.tabId === currentTabId);
      if (match) {
        applyTabInfo(match);
      }
    });
    const offHuman = client.onBrowserHumanRequired((ev) => {
      if (ev.tabId !== currentTabId) return;
      humanBannerReason = ev.reason || 'Human verification required';
      if (tab) {
        tab = { ...tab, state: 'awaiting_human', inputMode: 'human', humanReason: humanBannerReason };
      }
    });

    void refreshTabMeta();

    return () => {
      offChanged();
      offHuman();
    };
  });

  // Refresh drawer data when opened or switched.
  $effect(() => {
    if (!drawerOpen || tabNotFound) return;
    void refreshDrawerData(drawerTab);
  });

  // Fetch refs automatically when toggling Refs overlay ON.
  $effect(() => {
    if (showRefsOverlay && refs.length === 0 && !tabNotFound) {
      void refreshSnapshot();
    }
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

  // Decode PNG/JPEG payload onto DPR-scaled canvas and immediately close ImageBitmap.
  function extractFrameBytes(
    buf: ArrayBuffer,
  ): { bytes: Uint8Array; mime: 'image/png' | 'image/jpeg'; width?: number; height?: number } | null {
    const bytes = new Uint8Array(buf);
    if (bytes.length < 8) return null;
    // Direct PNG magic header
    if (bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47) {
      return { bytes, mime: 'image/png' };
    }
    // Direct JPEG magic header
    if (bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) {
      return { bytes, mime: 'image/jpeg' };
    }
    // stream.go 13-byte binary packet: [1B kind=1|2][4B seq][2B x][2B y][2B w][2B h][payload...]
    if (bytes.length > 13 && (bytes[0] === 1 || bytes[0] === 2)) {
      const view = new DataView(buf);
      const w = view.getUint16(9, false);
      const h = view.getUint16(11, false);
      const payload = bytes.subarray(13);
      if (bytes[0] === 1 && payload.length >= 8 && payload[0] === 0x89 && payload[1] === 0x50) {
        return { bytes: payload, mime: 'image/png', width: w > 0 ? w : undefined, height: h > 0 ? h : undefined };
      }
      if (bytes[0] === 2 && payload.length >= 3 && payload[0] === 0xff && payload[1] === 0xd8 && payload[2] === 0xff) {
        return { bytes: payload, mime: 'image/jpeg', width: w > 0 ? w : undefined, height: h > 0 ? h : undefined };
      }
    }
    return null;
  }

  function buildWsUrl(baseUrl: string, targetTabId: string, token: string): string {
    try {
      const u = new URL(baseUrl);
      if (!u.searchParams.has('tab')) u.searchParams.set('tab', targetTabId);
      if (token && !u.searchParams.has('token')) u.searchParams.set('token', token);
      return u.toString();
    } catch {
      const sep = baseUrl.includes('?') ? '&' : '?';
      return `${baseUrl}${sep}tab=${encodeURIComponent(targetTabId)}&token=${encodeURIComponent(token)}`;
    }
  }

  // Authenticated loopback WebSocket frame & input stream with strict lifecycle cleanup.
  $effect(() => {
    const currentTabId = tabId;
    if (!currentTabId) return;

    let disposed = false;
    let reconnectAttempt = 0;
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
    let ws: WebSocket | null = null;
    let decoding = false;
    let pendingBuf: ArrayBuffer | null = null;

    const drawBuffer = async (buf: ArrayBuffer): Promise<void> => {
      if (disposed) return;
      const extracted = extractFrameBytes(buf);
      if (!extracted) return;

      let bitmap: ImageBitmap | null = null;
      try {
        const copy = new Uint8Array(extracted.bytes.byteLength);
        copy.set(extracted.bytes);
        const blob = new Blob([copy], { type: extracted.mime });
        bitmap = await createImageBitmap(blob);
        if (disposed) return;

        const targetW = extracted.width || bitmap.width || logicalWidth;
        const targetH = extracted.height || bitmap.height || logicalHeight;
        if (targetW > 0 && targetH > 0) {
          logicalWidth = targetW;
          logicalHeight = targetH;
        }

        const canvas = canvasEl;
        if (canvas) {
          const dpr = Math.min(window.devicePixelRatio || 1, 3);
          const cssW = Math.max(1, Math.round(canvas.clientWidth || targetW));
          const cssH = Math.max(1, Math.round(canvas.clientHeight || targetH));
          const backingW = Math.max(1, Math.round(cssW * dpr));
          const backingH = Math.max(1, Math.round(cssH * dpr));
          if (canvas.width !== backingW || canvas.height !== backingH) {
            canvas.width = backingW;
            canvas.height = backingH;
          }
          const ctx = canvas.getContext('2d');
          if (ctx) {
            ctx.setTransform(1, 0, 0, 1, 0, 0);
            ctx.clearRect(0, 0, backingW, backingH);
            ctx.imageSmoothingEnabled = true;
            ctx.imageSmoothingQuality = 'high';
            ctx.drawImage(bitmap, 0, 0, backingW, backingH);
          }
          hasFrame = true;
        }
      } catch {
        // Ignore transient malformed frames
      } finally {
        if (bitmap) {
          bitmap.close();
        }
      }
    };

    const enqueueFrame = (buf: ArrayBuffer): void => {
      if (disposed) return;
      if (decoding) {
        // Drop older queued frame so latency never accumulates.
        pendingBuf = buf;
        return;
      }
      decoding = true;
      void drawBuffer(buf).finally(() => {
        decoding = false;
        const next = pendingBuf;
        pendingBuf = null;
        if (next && !disposed) {
          enqueueFrame(next);
        }
      });
    };

    const scheduleReconnect = (): void => {
      if (disposed || tabNotFound) return;
      const delay = Math.min(5000, 500 * Math.pow(2, reconnectAttempt));
      reconnectAttempt += 1;
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null;
        void connect();
      }, delay);
    };

    const connect = async (): Promise<void> => {
      if (disposed) return;
      streamStatus = 'connecting';
      streamError = null;
      try {
        const ep = await client.getStreamEndpoint(currentTabId);
        if (disposed) return;
        if (!ep.url) {
          streamStatus = 'error';
          streamError = 'Stream endpoint unavailable.';
          scheduleReconnect();
          return;
        }
        const wsUrl = buildWsUrl(ep.url, ep.tabId || currentTabId, ep.token);
        const socket = new WebSocket(wsUrl);
        socket.binaryType = 'arraybuffer';
        ws = socket;
        activeWs = socket;

        socket.onopen = () => {
          if (disposed) {
            socket.close();
            return;
          }
          reconnectAttempt = 0;
          streamStatus = 'live';
          streamError = null;
        };

        socket.onmessage = (event: MessageEvent) => {
          if (disposed) return;
          if (event.data instanceof ArrayBuffer) {
            enqueueFrame(event.data);
            return;
          }
          if (event.data instanceof Blob) {
            void event.data.arrayBuffer().then(enqueueFrame).catch(() => {});
            return;
          }
          if (typeof event.data === 'string') {
            try {
              const msg = JSON.parse(event.data) as Record<string, unknown>;
              if (msg.type === 'refs') {
                if (Array.isArray(msg.refs)) {
                  refs = msg.refs
                    .map(normalizeBrowserDOMRef)
                    .filter((r): r is BrowserDOMRef => r !== null);
                }
                if (typeof msg.width === 'number' && msg.width > 0) logicalWidth = msg.width;
                if (typeof msg.height === 'number' && msg.height > 0) logicalHeight = msg.height;
                if (typeof msg.state === 'string' && tab) {
                  const nextState = msg.state;
                  const nextMode: BrowserInputMode = msg.inputMode === 'human' ? 'human' : 'agent';
                  const nextReason =
                    typeof msg.humanReason === 'string' ? msg.humanReason : tab.humanReason;
                  if (
                    tab.state !== nextState ||
                    tab.inputMode !== nextMode ||
                    tab.humanReason !== nextReason
                  ) {
                    tab = {
                      ...tab,
                      state: nextState,
                      inputMode: nextMode,
                      humanReason: nextReason,
                    };
                  }
                  if (nextState === 'awaiting_human') {
                    humanBannerReason = nextReason || 'Human verification required';
                  }
                }
              }
            } catch {
              // Ignore non-JSON text payloads
            }
          }
        };

        socket.onerror = () => {
          if (disposed) return;
          streamError = 'Frame stream interrupted.';
        };

        socket.onclose = () => {
          if (activeWs === socket) {
            activeWs = null;
          }
          if (disposed) return;
          streamStatus = 'disconnected';
          scheduleReconnect();
        };
      } catch (err) {
        if (disposed) return;
        const msg = formatError(err);
        if (/not found/i.test(msg)) {
          tabNotFound = true;
          streamStatus = 'disconnected';
          streamError = msg;
          return;
        }
        streamStatus = 'error';
        streamError = msg;
        scheduleReconnect();
      }
    };

    void connect();

    return () => {
      disposed = true;
      pendingBuf = null;
      if (reconnectTimer) {
        clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
      if (ws) {
        ws.onopen = null;
        ws.onmessage = null;
        ws.onerror = null;
        ws.onclose = null;
        try {
          ws.close();
        } catch {
          // Ignore close errors
        }
        if (activeWs === ws) {
          activeWs = null;
        }
        ws = null;
      }
    };
  });

  // Notify backend when pane viewport container changes significantly (debounced).
  $effect(() => {
    const el = stageEl;
    const currentTabId = tabId;
    if (!el || !currentTabId || typeof ResizeObserver === 'undefined') return;
    let resizeTimer: ReturnType<typeof setTimeout> | null = null;
    let lastW = 0;
    let lastH = 0;

    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width < 120 || rect.height < 120) return;
      const w = Math.max(320, Math.min(2560, Math.round(rect.width)));
      const h = Math.max(240, Math.min(1600, Math.round(rect.height)));
      if (Math.abs(w - lastW) < 24 && Math.abs(h - lastH) < 24) return;
      if (resizeTimer) clearTimeout(resizeTimer);
      resizeTimer = setTimeout(() => {
        resizeTimer = null;
        if (tabNotFound) return;
        lastW = w;
        lastH = h;
        void client.resizeTab(currentTabId, w, h).catch(() => {});
      }, 280);
    });
    ro.observe(el);

    return () => {
      ro.disconnect();
      if (resizeTimer) {
        clearTimeout(resizeTimer);
        resizeTimer = null;
      }
    };
  });

  // --- Navigation & Controls ---

  async function handleNavigate(action: 'goto' | 'back' | 'forward' | 'reload', targetUrl = ''): Promise<void> {
    if (navigating || tabNotFound) return;
    const cleanUrl = action === 'goto' ? normalizeUserUrl(targetUrl || urlDraft) : '';
    if (action === 'goto' && !cleanUrl) return;
    navigating = true;
    paneError = null;
    try {
      const res = await client.navigate(tabId, action, cleanUrl);
      if (!urlFocused && res.committedUrl) {
        urlDraft = res.committedUrl;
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
          state: res.status === 'human_required' || res.humanChallenge ? 'awaiting_human' : 'active',
          humanReason: res.humanChallenge || undefined,
        };
      }
      if (res.status === 'human_required' || res.humanChallenge) {
        humanBannerReason = res.humanChallenge || 'Verification required';
      } else {
        humanBannerReason = '';
      }
      onLabelChange?.(res.title || res.committedUrl || 'Browser');
      if (showRefsOverlay || (drawerOpen && drawerTab === 'refs')) {
        void refreshSnapshot();
      } else if (drawerOpen) {
        void refreshDrawerData(drawerTab);
      }
    } catch (err) {
      paneError = formatError(err);
    } finally {
      navigating = false;
    }
  }

  async function handleToggleInputMode(nextMode?: BrowserInputMode): Promise<void> {
    if (actionBusy || tabNotFound) return;
    const target: BrowserInputMode = nextMode ?? (inputMode === 'human' ? 'agent' : 'human');
    actionBusy = true;
    paneError = null;
    agentModePromptVisible = false;
    try {
      const updated = await client.setInputMode(tabId, target);
      applyTabInfo(updated);
      if (target === 'human') {
        canvasEl?.focus();
      }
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

  async function handleToggleNativeWindow(): Promise<void> {
    if (actionBusy || tabNotFound) return;
    const next = !nativeOpen;
    actionBusy = true;
    paneError = null;
    try {
      await client.setNativeWindowVisible(tabId, next);
      if (tab) {
        tab = { ...tab, nativeWindowOpen: next };
      }
      showNotice(next ? 'Opened native engine window' : 'Returned to embedded viewport');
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
    } catch (err) {
      paneError = formatError(err);
    } finally {
      actionBusy = false;
    }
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

  // --- Human Input Forwarding (WS primary, RPC fallback) ---

  function sendInput(ev: BrowserInputEvent): void {
    if (tabNotFound) return;
    if (activeWs && activeWs.readyState === WebSocket.OPEN) {
      try {
        activeWs.send(JSON.stringify(ev));
        return;
      } catch {
        // Fall through to RPC
      }
    }
    void client.sendHumanInput(tabId, ev).catch(() => {});
  }

  function pointerButtonName(button: number): 'left' | 'right' | 'middle' {
    if (button === 2) return 'right';
    if (button === 1) return 'middle';
    return 'left';
  }

  function collectModifiers(e: MouseEvent | KeyboardEvent): string[] {
    const mods: string[] = [];
    if (e.altKey) mods.push('Alt');
    if (e.ctrlKey) mods.push('Control');
    if (e.metaKey) mods.push('Meta');
    if (e.shiftKey) mods.push('Shift');
    return mods;
  }

  function mapCanvasCoords(e: PointerEvent | WheelEvent): { x: number; y: number } | null {
    const canvas = canvasEl;
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    const x = Math.max(0, Math.min(logicalWidth, ((e.clientX - rect.left) / rect.width) * logicalWidth));
    const y = Math.max(0, Math.min(logicalHeight, ((e.clientY - rect.top) / rect.height) * logicalHeight));
    return { x: Math.round(x), y: Math.round(y) };
  }

  function handleCanvasPointerDown(e: PointerEvent): void {
    canvasEl?.focus();
    if (inputMode !== 'human') {
      agentModePromptVisible = true;
      return;
    }
    agentModePromptVisible = false;
    const pt = mapCanvasCoords(e);
    if (!pt) return;
    sendInput({
      kind: 'down',
      x: pt.x,
      y: pt.y,
      button: pointerButtonName(e.button),
      clickCount: Math.max(1, e.detail || 1),
      modifiers: collectModifiers(e),
    });
  }

  function handleCanvasPointerMove(e: PointerEvent): void {
    if (inputMode !== 'human') return;
    const canvas = canvasEl;
    if (!canvas) return;
    const rect = canvas.getBoundingClientRect();
    if (
      rect.width <= 0 ||
      rect.height <= 0 ||
      e.clientX < rect.left ||
      e.clientX > rect.right ||
      e.clientY < rect.top ||
      e.clientY > rect.bottom
    ) {
      return;
    }
    const now = performance.now();
    if (now - lastPointerMoveMs < 50) return;
    lastPointerMoveMs = now;
    const pt = mapCanvasCoords(e);
    if (!pt) return;
    sendInput({
      kind: 'move',
      x: pt.x,
      y: pt.y,
      modifiers: collectModifiers(e),
    });
  }

  function handleCanvasPointerUp(e: PointerEvent): void {
    if (inputMode !== 'human') return;
    const pt = mapCanvasCoords(e);
    if (!pt) return;
    sendInput({
      kind: 'up',
      x: pt.x,
      y: pt.y,
      button: pointerButtonName(e.button),
      clickCount: Math.max(1, e.detail || 1),
      modifiers: collectModifiers(e),
    });
  }

  function handleCanvasWheel(e: WheelEvent): void {
    if (inputMode !== 'human') return;
    e.preventDefault();
    const pt = mapCanvasCoords(e);
    if (!pt) return;
    sendInput({
      kind: 'wheel',
      x: pt.x,
      y: pt.y,
      deltaX: Math.round(e.deltaX),
      deltaY: Math.round(e.deltaY),
    });
  }

  function handleCanvasKeydown(e: KeyboardEvent): void {
    if (inputMode !== 'human') return;
    // Allow shell-level shortcuts (Cmd/Ctrl + T/W/D/B/K/,/1-9) to bubble untouched.
    if ((e.metaKey || e.ctrlKey) && !e.altKey) {
      const k = e.key.toLowerCase();
      if (['t', 'w', 'd', 'b', 'k', ',', '=', '-', '0', '[', ']'].includes(k)) {
        return;
      }
    }
    e.preventDefault();
    e.stopPropagation();
    const modifiers = collectModifiers(e);
    if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      sendInput({ kind: 'type', text: e.key, modifiers });
    } else {
      sendInput({ kind: 'key', key: e.key, modifiers });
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

    <form
      class="url-form"
      onsubmit={(e) => {
        e.preventDefault();
        void handleNavigate('goto', urlDraft);
      }}
    >
      <span class="url-scheme scheme-{urlSecurity.kind}" title={urlSecurity.title} aria-label={urlSecurity.title}>
        {urlSecurity.glyph}
      </span>
      <input
        type="text"
        class="url-input"
        bind:value={urlDraft}
        placeholder="https://… (Enter to navigate)"
        aria-label="Browser URL"
        disabled={tabNotFound}
        onfocus={() => (urlFocused = true)}
        onblur={() => (urlFocused = false)}
      />
    </form>

    <div class="chrome-tools">
      <span class="engine-pill" title={`Mozilla engine: ${tab?.engine || 'auto'}`}>
        {engineLabel}
      </span>

      {#if vaultMatches.length > 0}
        <div class="vault-wrap" bind:this={vaultPopoverEl}>
          <button
            type="button"
            class="chrome-btn vault-btn"
            class:active={vaultPopoverOpen}
            title="Blind Vault autofill for this origin"
            onclick={() => (vaultPopoverOpen = !vaultPopoverOpen)}
          >
            🔑 Vault ({vaultMatches.length})
          </button>

          {#if vaultPopoverOpen}
            <div class="vault-popover" role="dialog" aria-label="Vault autofill matches">
              <div class="vault-pop-head">
                <span>VAULT MATCHES · {tab?.origin || 'origin'}</span>
                <span class="vault-pop-note">Blind fill · zero secrets shown</span>
              </div>

              {#if passwordMatches.length > 0}
                <div class="vault-pop-group">
                  <div class="vault-pop-label">LOGINS</div>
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
                  <div class="vault-pop-label">2FA / TOTP</div>
                  {#each authCodeMatches as m (m.id)}
                    <div class="vault-pop-row">
                      <div class="vault-pop-meta">
                        <span class="vault-pop-name truncate">{m.name}</span>
                        {#if m.account || m.issuer}
                          <span class="vault-pop-sub truncate">
                            {[m.issuer, m.account].filter(Boolean).join(' · ')}
                          </span>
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
            </div>
          {/if}
        </div>
      {/if}

      <button
        type="button"
        class="chrome-btn mode-pill"
        class:mode-agent={inputMode === 'agent'}
        class:mode-human={inputMode === 'human'}
        title={inputMode === 'agent' ? 'Agent controls input — click to take over (Human Mode)' : 'Human controls input — click to hand back to Agent'}
        disabled={actionBusy || tabNotFound}
        onclick={() => void handleToggleInputMode()}
      >
        {inputMode === 'agent' ? '● Agent' : '○ Human'}
      </button>

      <button
        type="button"
        class="chrome-btn"
        class:active={showRefsOverlay}
        title="Toggle @eN DOM/AX bounding-box overlay"
        disabled={tabNotFound}
        onclick={() => {
          showRefsOverlay = !showRefsOverlay;
          if (showRefsOverlay) void refreshSnapshot();
        }}
      >
        @e Refs
      </button>

      <button
        type="button"
        class="chrome-btn"
        class:active={drawerOpen}
        title="Toggle Refs / Network / Console inspector drawer"
        disabled={tabNotFound}
        onclick={() => (drawerOpen = !drawerOpen)}
      >
        Drawer
      </button>

      <button
        type="button"
        class="chrome-btn"
        class:active={nativeOpen}
        title="Toggle native Mozilla engine window"
        disabled={actionBusy || tabNotFound}
        onclick={() => void handleToggleNativeWindow()}
      >
        ⊞ Native
      </button>
    </div>
  </header>

  <!-- Human Handoff Banner -->
  {#if isAwaitingHuman}
    <div class="human-banner" role="alert">
      <div class="human-banner-text">
        <span class="human-tag">[HUMAN ACTION REQUIRED]</span>
        <span>
          {activeHumanReason} — Complete verification/SSO below, then click Resume Agent
        </span>
      </div>
      <div class="human-banner-actions">
        {#if inputMode !== 'human'}
          <button
            type="button"
            class="chrome-btn"
            disabled={actionBusy}
            onclick={() => void handleToggleInputMode('human')}
          >
            Take Control
          </button>
        {/if}
        <button
          type="button"
          class="chrome-btn resume-btn"
          disabled={actionBusy}
          onclick={() => void handleResumeAgent()}
        >
          Resume Agent
        </button>
      </div>
    </div>
  {/if}

  {#if paneError}
    <div class="status-strip err" role="alert">
      <span class="truncate">[err] {paneError}</span>
      <button type="button" class="strip-dismiss" onclick={() => (paneError = null)}>×</button>
    </div>
  {:else if notice}
    <div class="status-strip ok" role="status">
      <span class="truncate">{notice}</span>
      <button type="button" class="strip-dismiss" onclick={() => (notice = null)}>×</button>
    </div>
  {/if}

  <!-- Interactive Viewport -->
  <div class="viewport-stage" bind:this={stageEl}>
    {#if tabNotFound}
      <div class="viewport-fallback">
        <div class="fallback-title">Browser session closed</div>
        <div class="fallback-sub">
          Tab <code>{tabId}</code> is no longer running in the Mozilla browser worker.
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
      <div class="viewport-fallback">
        <div class="fallback-title err-text">Renderer crashed</div>
        <div class="fallback-sub">
          {tab.error || 'The browser worker exited unexpectedly.'} Click Reload to recover.
        </div>
        <button
          type="button"
          class="chrome-btn primary"
          disabled={navigating}
          onclick={() => void handleNavigate('reload')}
        >
          ↻ Reload Tab
        </button>
      </div>
    {:else}
      <div
        class="viewport-frame"
        style="aspect-ratio: {logicalWidth} / {logicalHeight};"
      >
        <canvas
          bind:this={canvasEl}
          class="viewport-canvas"
          class:human-cursor={inputMode === 'human'}
          tabindex="0"
          aria-label="Mozilla Agentic Browser viewport"
          onpointerdown={handleCanvasPointerDown}
          onpointermove={handleCanvasPointerMove}
          onpointerup={handleCanvasPointerUp}
          onwheel={handleCanvasWheel}
          onkeydown={handleCanvasKeydown}
          oncontextmenu={(e) => {
            if (inputMode === 'human') e.preventDefault();
          }}
        ></canvas>

        {#if showRefsOverlay && visibleOverlayRefs.length > 0}
          <div class="refs-overlay" aria-hidden="true">
            {#each visibleOverlayRefs as r (r.ref)}
              {@const rect = r.rect!}
              {@const leftPct = Math.max(0, Math.min(100, (rect.x / logicalWidth) * 100))}
              {@const topPct = Math.max(0, Math.min(100, (rect.y / logicalHeight) * 100))}
              {@const widthPct = Math.max(0.5, Math.min(100 - leftPct, (rect.width / logicalWidth) * 100))}
              {@const heightPct = Math.max(0.5, Math.min(100 - topPct, (rect.height / logicalHeight) * 100))}
              <div
                class="ref-box"
                class:tainted={r.tainted}
                class:highlighted={hoveredRefId === r.ref}
                style="left:{leftPct}%;top:{topPct}%;width:{widthPct}%;height:{heightPct}%;"
              >
                <span class="ref-tag">{r.ref}</span>
              </div>
            {/each}
          </div>
        {/if}

        {#if !hasFrame}
          <div class="viewport-empty-overlay">
            {#if streamStatus === 'connecting'}
              <span class="fallback-title">Connecting to {engineLabel} engine…</span>
              <span class="fallback-sub">
                {effectiveUrl || 'Enter a URL above or let an agent navigate via apexcode-browser.'}
              </span>
            {:else if streamStatus === 'error'}
              <span class="fallback-title err-text">Stream unavailable</span>
              <span class="fallback-sub">{streamError || 'Retrying connection…'}</span>
            {:else}
              <span class="fallback-title">{engineLabel} ready</span>
              <span class="fallback-sub">Enter a URL above to start browsing.</span>
            {/if}
          </div>
        {/if}

        {#if agentModePromptVisible && inputMode === 'agent'}
          <div class="agent-mode-toast">
            <span>Agent mode active</span>
            <button
              type="button"
              class="chrome-btn primary"
              disabled={actionBusy}
              onclick={() => void handleToggleInputMode('human')}
            >
              Switch to Human Mode
            </button>
            <button
              type="button"
              class="strip-dismiss"
              aria-label="Dismiss"
              onclick={() => (agentModePromptVisible = false)}
            >
              ×
            </button>
          </div>
        {/if}
      </div>
    {/if}
  </div>

  <!-- Collapsible Bottom Inspector Drawer -->
  {#if drawerOpen}
    <section class="drawer" aria-label="Browser inspector drawer">
      <div class="drawer-bar">
        <div class="drawer-tabs" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={drawerTab === 'refs'}
            class="drawer-tab"
            class:selected={drawerTab === 'refs'}
            onclick={() => {
              drawerTab = 'refs';
              void refreshDrawerData('refs');
            }}
          >
            Refs ({refs.length})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={drawerTab === 'network'}
            class="drawer-tab"
            class:selected={drawerTab === 'network'}
            onclick={() => {
              drawerTab = 'network';
              void refreshDrawerData('network');
            }}
          >
            Network ({networkEntries.length})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={drawerTab === 'console'}
            class="drawer-tab"
            class:selected={drawerTab === 'console'}
            onclick={() => {
              drawerTab = 'console';
              void refreshDrawerData('console');
            }}
          >
            Console ({consoleEntries.length})
          </button>
        </div>

        <div class="drawer-controls">
          {#if drawerTab === 'refs'}
            <input
              type="text"
              class="drawer-search"
              bind:value={refSearch}
              placeholder="Filter @e refs…"
              aria-label="Filter DOM refs"
            />
            <span class="epoch-badge" title="Current snapshot epoch">epoch:{snapshotEpoch}</span>
          {/if}
          <button
            type="button"
            class="chrome-btn"
            disabled={drawerLoading}
            onclick={() => void refreshDrawerData(drawerTab)}
          >
            {drawerLoading ? '…' : '↻'}
          </button>
          <button
            type="button"
            class="chrome-btn"
            aria-label="Close drawer"
            onclick={() => (drawerOpen = false)}
          >
            ×
          </button>
        </div>
      </div>

      <div class="drawer-body">
        {#if drawerTab === 'refs'}
          {#if filteredRefs.length === 0}
            <div class="drawer-empty">No interactive DOM/AX refs captured yet.</div>
          {:else}
            <ul class="drawer-list">
              {#each filteredRefs as r (r.ref)}
                <li
                  class="drawer-row ref-row"
                  onmouseenter={() => (hoveredRefId = r.ref)}
                  onmouseleave={() => {
                    if (hoveredRefId === r.ref) hoveredRefId = null;
                  }}
                >
                  <code class="ref-id">{r.ref}</code>
                  <span class="ref-role">{r.role}{r.inputType ? `[${r.inputType}]` : ''}</span>
                  <span class="ref-label truncate">
                    {r.label || r.name || r.text || r.placeholder || r.tag}
                  </span>
                  {#if r.tainted || r.inputType === 'password'}
                    <span class="badge-tainted">[REDACTED:vault]</span>
                  {:else if r.value}
                    <span class="ref-val truncate">="{r.value}"</span>
                  {/if}
                  {#if r.disabled}
                    <span class="badge-muted">disabled</span>
                  {/if}
                </li>
              {/each}
            </ul>
          {/if}
        {:else if drawerTab === 'network'}
          {#if networkEntries.length === 0}
            <div class="drawer-empty">No network requests recorded.</div>
          {:else}
            <ul class="drawer-list">
              {#each networkEntries as n (n.requestId)}
                <li class="drawer-row net-row">
                  <span class="net-method">{n.method}</span>
                  <span class="net-status {formatStatusClass(n.status, n.blocked)}">
                    {n.blocked ? 'BLK' : n.status || '—'}
                  </span>
                  <span class="net-url truncate" title={n.url}>{n.url}</span>
                  {#if n.blocked}
                    <span class="badge-blocked" title={n.blockReason || 'Blocked by policy'}>
                      BLOCKED{n.blockReason ? ` · ${n.blockReason}` : ''}
                    </span>
                  {:else if n.contentType}
                    <span class="badge-muted truncate">{n.contentType}</span>
                  {/if}
                </li>
              {/each}
            </ul>
          {/if}
        {:else}
          {#if consoleEntries.length === 0}
            <div class="drawer-empty">No console output recorded.</div>
          {:else}
            <ul class="drawer-list">
              {#each consoleEntries as c (`${c.seq}-${c.timestamp}`)}
                <li class="drawer-row console-row">
                  <span class="con-level level-{c.level.toLowerCase()}">{c.level}</span>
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
        {/if}
      </div>
    </section>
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

  .chrome-bar {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 4px 8px;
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
    padding: 2px 7px;
    line-height: 1.35;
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
    background: color-mix(in srgb, var(--accent) 10%, var(--bg));
  }

  .chrome-btn.mode-agent {
    border-color: var(--ok);
    color: var(--ok);
  }

  .chrome-btn.mode-human {
    border-color: var(--warn);
    color: var(--warn);
  }

  .chrome-btn.vault-btn {
    border-color: var(--accent);
    color: var(--fg);
  }

  .vault-wrap {
    position: relative;
  }

  .vault-popover {
    position: absolute;
    top: calc(100% + 4px);
    right: 0;
    z-index: 40;
    width: 300px;
    max-width: 85vw;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    padding: 8px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.45);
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
    padding: 4px 6px;
    border: 1px solid var(--border);
    background: var(--bg);
  }

  .vault-pop-meta {
    display: flex;
    flex-direction: column;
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

  .human-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 6px 10px;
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
    font-weight: 600;
  }

  .status-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 3px 10px;
    font-size: 11px;
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .status-strip.err {
    color: var(--err);
    background: color-mix(in srgb, var(--err) 10%, var(--bg));
  }

  .status-strip.ok {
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

  .viewport-stage {
    position: relative;
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    background: var(--bg-code);
    overflow: hidden;
    padding: 4px;
  }

  .viewport-frame {
    position: relative;
    max-width: 100%;
    max-height: 100%;
    width: 100%;
    height: auto;
    border: 1px solid var(--border);
    background: var(--bg);
    overflow: hidden;
  }

  .viewport-canvas {
    display: block;
    width: 100%;
    height: 100%;
    outline: none;
    cursor: default;
  }

  .viewport-canvas.human-cursor {
    cursor: crosshair;
  }

  .viewport-canvas:focus-visible {
    outline: 1px solid var(--accent);
    outline-offset: -1px;
  }

  .refs-overlay {
    position: absolute;
    inset: 0;
    pointer-events: none;
    overflow: hidden;
  }

  .ref-box {
    position: absolute;
    border: 1px solid var(--accent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
    box-sizing: border-box;
  }

  .ref-box.tainted {
    border-color: var(--err);
    background: color-mix(in srgb, var(--err) 14%, transparent);
  }

  .ref-box.highlighted {
    border-width: 2px;
    border-color: var(--warn);
    background: color-mix(in srgb, var(--warn) 18%, transparent);
    z-index: 2;
  }

  .ref-tag {
    position: absolute;
    top: -1px;
    left: -1px;
    font-size: 9.5px;
    line-height: 1.2;
    padding: 0 3px;
    background: var(--bg-elevated);
    color: var(--accent);
    border: 1px solid var(--accent);
    white-space: nowrap;
  }

  .ref-box.tainted .ref-tag {
    color: var(--err);
    border-color: var(--err);
  }

  .viewport-empty-overlay,
  .viewport-fallback {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 8px;
    padding: 20px;
    text-align: center;
  }

  .viewport-empty-overlay {
    position: absolute;
    inset: 0;
    background: color-mix(in srgb, var(--bg) 88%, transparent);
    pointer-events: none;
  }

  .fallback-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
  }

  .fallback-sub {
    font-size: 11px;
    color: var(--fg-muted);
    max-width: 440px;
  }

  .err-text {
    color: var(--err);
  }

  .agent-mode-toast {
    position: absolute;
    bottom: 10px;
    right: 10px;
    z-index: 20;
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 5px 8px;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    color: var(--fg);
    font-size: 11px;
    box-shadow: 0 6px 16px rgba(0, 0, 0, 0.4);
  }

  /* Bottom Collapsible Inspector Drawer */

  .drawer {
    display: flex;
    flex-direction: column;
    height: 210px;
    min-height: 120px;
    max-height: 45%;
    border-top: 1px solid var(--border-strong);
    background: var(--bg-elevated);
    flex-shrink: 0;
  }

  .drawer-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 3px 8px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
    flex-shrink: 0;
  }

  .drawer-tabs,
  .drawer-controls {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .drawer-tab {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    font-family: var(--font-mono);
    font-size: 11px;
    padding: 2px 7px;
    cursor: pointer;
  }

  .drawer-tab:hover {
    color: var(--fg);
  }

  .drawer-tab.selected {
    color: var(--accent);
    border-color: var(--border-strong);
    background: var(--bg-elevated);
  }

  .drawer-search {
    width: 140px;
    padding: 2px 6px;
    border: 1px solid var(--border);
    background: var(--bg-code);
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11px;
    outline: none;
  }

  .drawer-search:focus {
    border-color: var(--accent);
  }

  .epoch-badge {
    font-size: 10px;
    color: var(--fg-dim);
    padding: 0 4px;
  }

  .drawer-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: 4px 8px;
  }

  .drawer-empty {
    padding: 14px 4px;
    color: var(--fg-dim);
    font-size: 11px;
  }

  .drawer-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .drawer-row {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 2px 4px;
    font-size: 11px;
    border-bottom: 1px solid color-mix(in srgb, var(--border) 45%, transparent);
    min-width: 0;
  }

  .drawer-row:hover {
    background: var(--bg-hover);
  }

  .ref-id {
    color: var(--accent);
    font-weight: 600;
    flex-shrink: 0;
    min-width: 38px;
  }

  .ref-role {
    color: var(--fg-muted);
    flex-shrink: 0;
  }

  .ref-label {
    color: var(--fg);
    flex: 1;
    min-width: 0;
  }

  .ref-val {
    color: var(--fg-dim);
    max-width: 160px;
  }

  .badge-tainted,
  .badge-blocked {
    font-size: 9.5px;
    padding: 0 4px;
    border: 1px solid var(--err);
    color: var(--err);
    flex-shrink: 0;
  }

  .badge-muted {
    font-size: 9.5px;
    padding: 0 4px;
    border: 1px solid var(--border);
    color: var(--fg-dim);
    flex-shrink: 0;
    max-width: 140px;
  }

  .net-method {
    color: var(--accent);
    font-weight: 600;
    min-width: 44px;
    flex-shrink: 0;
  }

  .net-status {
    min-width: 32px;
    font-weight: 600;
    flex-shrink: 0;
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

  .net-url {
    flex: 1;
    min-width: 0;
    color: var(--fg);
  }

  .con-level {
    min-width: 46px;
    text-transform: uppercase;
    font-size: 10px;
    font-weight: 600;
    flex-shrink: 0;
    color: var(--fg-muted);
  }

  .con-level.level-error {
    color: var(--err);
  }

  .con-level.level-warn,
  .con-level.level-warning {
    color: var(--warn);
  }

  .con-level.level-info {
    color: var(--accent);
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
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
