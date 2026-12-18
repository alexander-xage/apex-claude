# ApexCode Phase 2 — Agentic Browser Engine Architecture

**Status:** Phase 2 Design Specification  
**Target:** `apex/app` (Go 1.26 + Wails v3, primary `darwin/arm64`, plus `linux` & `windows`)  
**Integrations:** Phase 1 `apexcode-vault` (`app/internal/vault/`) + togglable `apexcode-browser` MCP (`app/internal/browsermcp/`) + `BrowserPane.svelte`

---

## 1. Executive Summary & Design Thesis

### Operator Requirement
ApexCode Phase 2 requires a built-in **Agentic Browser** that is:
1. **Mozilla-family / non-Chromium** — does **not** embed Blink/CEF, does **not** rebuild V8, and does **not** merely wrap stock desktop Firefox as an opaque black box.
2. **Lower-level and hackable ("the abilities of Go")** — if stock Firefox is like Python (high-level monolith that fights you the moment you leave standard automation paths) and hacking inside a 30M-LoC C++/Rust browser repo for every feature feels like fighting low-level compiler plumbing, ApexCode needs **clean, lower-level engine primitives** paired with a **fast-compiling Go control plane** where 90% of browser behavior can be inspected and modified in seconds.
3. **Vault-native & MCP-togglable** — integrates directly with Phase 1 `apexcode-vault` for domain-verified blind login (`password`) and TOTP (`auth_code`) autofill with **zero secret leakage** into DOM snapshots, console logs, network traces, JS eval, or screenshots, exposed through a togglable `apexcode-browser` MCP server (internal per-thread + external localhost port).

### Architectural Recommendation
Build a **Two-Layer Split Browser**:

1. **Thin Out-of-Process Mozilla-Lineage Engine Worker (`cmd/apex-servo-worker`, ~1,200 LoC Rust)**  
   Embeds **`libservo`** (**Mozilla SpiderMonkey** JS/Wasm VM via prebuilt `mozjs` archives + **Stylo** CSS engine + **WebRender** GPU display-list compositor + **AccessKit** accessibility tree). Zero Firefox XUL/XPCOM/`omni.ja` chrome, zero V8/JS-VM source rebuilds, native `darwin/arm64` offscreen rendering, and direct Rust hooks into navigation, `Fetch`/network threads, SpiderMonkey isolated compartments, and trusted input dispatch (`event.isTrusted === true`).
2. **Pure-Go Browser Control Plane (`app/internal/browser/` + `app/internal/browsermcp/`)**  
   Talks to the engine worker over a `0600` Unix Domain Socket (Windows Named Pipe) + double-buffered POSIX shared-memory (`mmap`) framebuffer behind a 14-method Go `EngineDriver` interface. **90% of the agentic browser**—semantic DOM/AX ref indexing (`@e1..@eN`), HTTP/HTTPS header & request interception, cookie/profile persistence, `apexcode-vault` origin-verified secret injection, multi-layer secret taint scrubbing, 60 fps WebSocket frame streaming to `BrowserPane.svelte`, and all 12 MCP tools—lives in **pure Go** (`< 2s` `go build` / `go test -race`, zero `cgo` linked into `apexcode`).
3. **Pluggable `GeckoBiDiDriver` Escape Hatch (Same Go Control Plane)**  
   Because Servo's 2026 web compatibility (~61.6% overall WPT tests / 93.4% tracked subtests) still trails Gecko on ~15–20% of legacy enterprise SPAs, the `EngineDriver` Go seam supports an optional secondary backend driving a stripped, custom-patched headless Gecko runtime (WebDriver BiDi + preload realm) with zero changes to `apexcode-vault`, `apexcode-browser` MCP, or `BrowserPane.svelte`.

---

## 2. Engine Candidate Comparison (Verified 2026 Reality)

| Dimension | **Servo (`libservo`)** *(Recommended Primary)* | **Patched Headless Gecko (`libxul` + C++ / Juggler / BiDi)** *(Optional Fallback Driver)* | **Ladybird (`LibWeb` + `LibJS`)** *(Not Recommended)* |
| :--- | :--- | :--- | :--- |
| **Lineage & Core Stack** | Mozilla-born (Linux Foundation Europe / Igalia): **SpiderMonkey** (SM 153+) + **Stylo** + **WebRender** | Mozilla `mozilla-central`: **Gecko** C++/Rust + **SpiderMonkey** + **WebRender** + XUL/XPCOM | SerenityOS-born independent engine: custom **LibWeb** + **LibJS** (dual **C++ + Rust** as of Feb 2026) |
| **JS Engine Build Cost** | **Prebuilt `mozjs` static archives** (`MOZJS_ARCHIVE`) — **0 min JS VM rebuild** | Full SpiderMonkey + `libxul` C++/Rust build whenever C++ patches change | Custom `LibJS` (ported ~25k LoC C++ → Rust in Feb 2026; ~40% of Chromium Speedometer 3.1) |
| **2026 Web Compatibility** | **Good & fast-rising** (Servo 0.7–0.9+): **61.6% WPT tests / 93.4% of 1.99M tracked subtests**; CSS Grid, Shadow DOM/Custom Elements, SVG, WebGL2/WebGPU. Breaks on ~15–20% complex legacy SPAs / WebRTC / DRM | **Production-complete (~99.5%)**: passes complex OAuth/SAML SSO, heavy React/Next/Figma SPAs, WebRTC, and quirk-mode enterprise apps | **Early Alpha** (first macOS/Linux Alpha shipped Nov 23, 2026): rapid WPT gains, higher RAM usage, long-tail layout/DOM gaps |
| **Desktop Embedding API** | **First-class `libservo` API**: `Servo`, `WebView`, `WebViewBuilder`, `WebViewDelegate`, `RenderingContext` (no C-ABI; Rust crate) | **None on desktop**: `GeckoView` is Android-only; `XULRunner` dead. Must run whole `firefox-bin`/`libxul` over BiDi or Juggler XPCOM | **Browser-first, not embedder-first**: `LibWebView` tightly coupled to Ladybird's Qt/AppKit multi-process UI |
| **Go Integration Model** | Out-of-process ~1.2k-LoC Rust worker over Unix socket + POSIX `shm` (keeps `apexcode` 100% `CGO_ENABLED=0`-friendly) | Out-of-process headless runtime driven by Go WebDriver BiDi / Juggler WebSocket client | Would require custom C++/Rust IPC fork of `WebContent` / `WebDriver` processes |
| **macOS `darwin/arm64` Build Time** | **~3–5 min clean** (with prebuilt `mozjs`), **~4–8 sec incremental** on worker crate | **20–40 min clean** (`./mach build`, ~40 GB disk), **1–4 min incremental** `libxul.dylib` relink | ~10–20 min CMake/Ninja + Cargo dual C++23/Rust build |
| **macOS `arm64` Footprint** | **~75–86 MB** stripped single binary (~28–35 MB compressed) | **~95–130 MB** `libxul.dylib` alone; **~180–250 MB** full runtime (`omni.ja`, NSS, codecs) | ~120–160 MB multi-binary bundle + resource packs |
| **Platform Support (2026)** | **macOS `arm64` (Tier-1 CI)**, Linux (`x64`/`arm64`), Windows (`x64`) | **macOS `arm64`**, Linux, Windows | macOS `arm64` & Linux only (**full Windows desktop deferred past Alpha**) |
| **Low-Level Hackability** | **High**: ~400k LoC modular crates (`script`, `net`, `layout`, `servo`); clean traits for fetch, rendering, delegates, input | **Medium-Hard**: C++ patches work (proven by Camoufox & Playwright Juggler) but fight 25M+ LoC XPCOM/IPDL & rebase churn | **Medium**: readable codebase, but active C++ → Rust migration churn across core crates |

### 2.1 Deep Dive: Servo (`libservo` / SpiderMonkey + WebRender) in 2026
- **Why SpiderMonkey avoids "rebuilding V8":** Servo delegates all ECMAScript and WebAssembly execution/JIT/GC to Mozilla's production **SpiderMonkey** engine via [`servo/mozjs`](https://github.com/servo/mozjs). Crucially, `mozjs-sys` downloads precompiled target archives (`aarch64-apple-darwin`, `x86_64-unknown-linux-gnu`, `x86_64-pc-windows-msvc`) automatically, so building or modifying `apex-servo-worker` never compiles a C++ JS engine from source unless an operator explicitly points `MOZJS_FROM_SOURCE` at a patched SpiderMonkey checkout.
- **Verified 2025–2026 Web Compatibility:** Under Linux Foundation Europe and Igalia ([servo.org](https://servo.org/)), Servo's tracked Web Platform Tests (WPT) pass rate climbed from **48.2% to 61.6%** in 2025, with **1.86M of 1.99M tracked subtests (93.4%) passing** ([Igalia Servo 2025 Stats](https://blogs.igalia.com/mrego/servo-2025-stats/)). Milestones across Servo 0.7–0.9+ ([Phoronix Servo 0.7](https://www.phoronix.com/news/Servo-0.7-Changes), [June 2026 in Servo](https://servo.org/blog/2026/07/31/june-in-servo/)) added CSS Grid, inline SVG, variable fonts, `CustomElementRegistry` and Shadow DOM upgrades, `CompressionStream`, WebGL2 conformance, WebGPU, and post-quantum `SubtleCrypto` (`ML-KEM`/`ML-DSA`). Documentation portals, GitHub workflows, localhost dev apps (` Vite`/`Svelte`/`React`), REST/admin dashboards, and standard HTML login + TOTP forms work cleanly; ultra-heavy legacy enterprise SPAs and WebRTC/DRM remain the gap.
- **C-ABI & Go FFI Reality (`cgo` / `purego` vs Out-of-Process IPC):**
  - Servo deleted its unmaintained C wrapper `libsimpleservo` (`servo#31172`, [Servo Feb 2024 update](https://servo.org/blog/2024/02/28/gamepads-font-fallback-space-jam/)) and replaced it in 2025–2026 with a clean Rust embedding API in [`components/servo/lib.rs`](https://github.com/servo/servo/blob/master/components/servo/lib.rs) (`Servo`, `WebView`, `WebViewBuilder`, `WebViewDelegate`, `RenderingContext`) plus native [`AccessKit`](https://github.com/AccessKit/accesskit) accessibility tree generation and `components/webdriver_server`.
  - **Why in-process `cgo` or `purego` (`dlopen`) inside `apexcode` is an architectural mistake:**
    1. *Signal & Runloop Collision:* SpiderMonkey's JIT/Wasm relies on `SIGSEGV`/`SIGBUS` Mach exception traps for bounds checks, which conflict violently with Go's `SA_ONSTACK` signal handlers and macOS `WKWebView` (JavaScriptCore JIT) inside Wails v3's main Cocoa process.
    2. *Build & Test Velocity:* `app/` currently compiles and runs `go test -race ./...` in seconds with pure Go + Wails v3 (`app/go.mod` already includes `github.com/coder/websocket` and `purego` solely for Wails). Linking an ~80–86 MB `libservo` archive ([servo#49095](https://github.com/servo/servo/issues/49095)) into `apexcode` would slow every Go build and take down the entire ApexCode IDE on any renderer panic.

### 2.2 Deep Dive: Patched Gecko Runtime (Custom C++ / Juggler / Camoufox-Style + BiDi)
- **Desktop Embedding Reality:** Mozilla has **no desktop equivalent to CEF**. `GeckoView` is Android-only, and `XULRunner` is defunct. Embedding Gecko on macOS/Linux/Windows means shipping a headless or chromeless `libxul` runtime.
- **Automation & Stealth Precedent:** Microsoft Playwright drives Firefox via **Juggler** (a custom C++/JS XPCOM component compiled into `libxul`), and [**Camoufox**](https://camoufox.com/introduction/) proves that C++-level Gecko patches (`dom/`, `netwerk/`, `juggler/`) can isolate automation JS realms (zero `window.__playwright__` / prototype traces) and control hardware/network fingerprints natively. Meanwhile, upstream Firefox now defaults to [**WebDriver BiDi**](https://wiki.mozilla.org/WebDriver/RemoteProtocol/WebDriver_BiDi), supporting native `network.beforeRequestSent` interception, `script.addPreloadScript` isolated sandboxes, and `axNode` accessibility inspection.
- **Verdict:** Unmatched 99.5% web compatibility, **but** modifying C++ invalidates Mozilla's `--enable-artifact-builds` shortcut—forcing 20–40 minute `./mach build` cycles on Apple Silicon and 25M-LoC XPCOM maintenance. Keep it as an **optional secondary `EngineDriver` backend**, not the primary tinkering engine.

### 2.3 Deep Dive: Ladybird (`LibWeb` + `LibJS`)
- **2026 Status:** Reached its first public **Alpha on November 23, 2026** on macOS (`arm64`) and Linux ([Ladybird Alpha overview](https://medium.com/@yfrans/a-new-web-engine-has-arrived-be5849a0d1ee)), after purging Swift in February 2026 and pivoting to **Rust** alongside C++ (starting with a ~25,000-LoC port of `LibJS`, [Ladybird: Adopting Rust](https://ladybird.org/posts/adopting-rust/)).
- **Verdict:** Impressive from-scratch engineering, **but disqualified for ApexCode Phase 2**: not Mozilla-family, builds its own lower-speed `LibJS` instead of SpiderMonkey, defers full Windows desktop support past Alpha, and offers no embeddable library boundary separate from its Qt/AppKit browser shell.

---

## 3. Recommended Architecture: Thin Engine Host + Go Control Plane

### 3.1 Giving the Operator "The Abilities of Go"
To make the browser feel like a native Go system that compiles in `< 2 seconds` and can be rewired at will, we strictly separate **pixel/DOM/JS execution** from **browser intelligence, networking policy, storage, Vault autofill, and MCP orchestration**:

```mermaid
flowchart LR
  subgraph AGENTS["ACP Harnesses & External Clients"]
    A1["agy / claude / codex ACP Thread"]
    A2["External MCP Client (127.0.0.1:18791)"]
  end

  subgraph APEX["ApexCode Go Process (app/)"]
    BMCP["browsermcp.Server (apexcode-browser)"]
    CTRL["browser.Manager (Go Control Plane)"]
    REF["DOM + AX Ref Indexer (@e1..@eN)"]
    SCRUB["Vault Taint & BBox Scrubber"]
    VAULT["vault.Store (AES-256-GCM)"]
    WS["Loopback Binary Frame WS"]
  end

  subgraph UI["Wails v3 WKWebView"]
    PANE["BrowserPane.svelte (<canvas> + HUD)"]
  end

  subgraph WORKER["Out-of-Process Engine Worker"]
    SERVO["apex-servo-worker (~1.2k LoC Rust)\nlibservo: SpiderMonkey + Stylo + WebRender"]
  end

  A1 -- "Bearer per-thread HTTP MCP" --> BMCP
  A2 -- "Bearer external HTTP MCP" --> BMCP
  BMCP --> CTRL
  CTRL --> REF
  CTRL --> SCRUB
  CTRL -- "in-memory Go call\n(origin-checked)" --> VAULT
  CTRL <-->|"0600 Unix Socket JSON-RPC\n+ POSIX mmap Frame Ring"| SERVO
  CTRL --> WS
  WS <-->|"WebP/RGBA frames +\npointer/key input"| PANE
```

| Layer | Language | Recompile Time | What Lives Here |
| :--- | :--- | :--- | :--- |
| **`app/internal/browser/`** (Control Plane) | **Pure Go** | **`< 2s`** | Tab/profile lifecycle, semantic DOM+AX pruning & `@e1` ref indexing, stale-epoch guards, request/header/cookie policy, cloud-metadata SSRF blocking, `apexcode-vault` origin check & autofill orchestration, 5-layer secret taint & screenshot bbox scrubbing, HAR/console ring buffers, CAPTCHA/SSO human-handoff state machine, frame streaming |
| **`app/internal/browsermcp/`** (MCP Server) | **Pure Go** | **`< 1s`** | Togglable internal + external Streamable HTTP MCP server (`apexcode-browser`), per-thread token binding, 12 agentic browser tools |
| **`engine/servo-worker/`** (`apex-servo-worker`) | **Rust (`libservo`)** | **~5s incr.** (~4m clean) | Thin `Servo` + `WebViewDelegate` + `OffscreenRenderingContext` loop, `AccessKit` + DOM layout rect extractor, `Fetch` interceptor hook, isolated SpiderMonkey eval compartment, native `isTrusted` input dispatch, `mmap` frame writer |

### 3.2 Process Boundary, Lifecycle & Crash Isolation
- **Lazy On-Demand Spawn:** When no browser tab is open, `apex-servo-worker` is **not running (0 MB RAM)**. Opening the first tab via `browser_open` or `BrowserPane.svelte` spawns one worker process per active browser profile (`ephemeral` default, or workspace-scoped `<stateDir>/browser/profiles/<workspaceId>/`).
- **Private Transport:**
  1. **Control Pipe:** `0600` Unix Domain Socket at `<stateDir>/run/browser-<workerId>.sock` (`\\.\pipe\apexcode-browser-<workerId>` on Windows) carrying length-prefixed (`uint32` big-endian) JSON-RPC 2.0 requests and async engine notifications (`FrameReady`, `NavigationCommitted`, `NetworkRequestPaused`, `ConsoleEntry`, `HumanChallengeDetected`).
  2. **Zero-Copy Frame Ring:** Double-buffered POSIX `shm_open` / `mmap` region (`16 MiB`, sufficient for `2560×1600` BGRA8) + dirty-rect metadata `{seq, width, height, dirtyX, dirtyY, dirtyW, dirtyH, passwordRects[]}`. No multi-megabyte base64 copies cross the RPC pipe.
- **Crash Supervision & Clean Shutdown:** `apex-servo-worker` polls `EOF` on a dedicated lifeline pipe (`fd 3`) from `apexcode`, guaranteeing immediate self-termination even if `apexcode` receives `SIGKILL`. If the engine worker crashes on an untrusted page, `browser.Manager` catches process exit, preserves tab URLs/cookies in Go, marks affected panes `[Renderer crashed — click or call browser_navigate(reload) to recover]`, and respawns in `< 150 ms`.

### 3.3 The Go `EngineDriver` Seam (`app/internal/browser/driver.go`)
```go
type EngineDriver interface {
	CreateTab(ctx context.Context, opts TabOptions) (TabHandle, error)
	CloseTab(ctx context.Context, tab TabHandle) error
	Navigate(ctx context.Context, tab TabHandle, act NavAction, rawURL string, wait WaitUntil) (CommittedNav, error)
	// CommittedState returns the engine-authoritative top-frame and target-frame origins (never spoofable by page JS).
	CommittedState(ctx context.Context, tab TabHandle) (FrameOriginState, error)
	CaptureDOMAndAX(ctx context.Context, tab TabHandle, opts SnapshotOpts) (RawDOMSnapshot, error)
	DispatchInput(ctx context.Context, tab TabHandle, ev TrustedInputEvent) error
	// FillSecretField sets an <input> value via native engine C++/Rust setter and marks the DOM node ID vault-tainted.
	FillSecretField(ctx context.Context, tab TabHandle, backendNodeID uint64, secret string, submit bool) error
	EvalJS(ctx context.Context, tab TabHandle, expr string, isolatedWorld bool) (EvalOutcome, error)
	ReadFrame(ctx context.Context, tab TabHandle) (FrameBufferView, error) // includes tainted/password layout bboxes
	SetNativeWindowVisible(ctx context.Context, tab TabHandle, visible bool) error
	ConfigureNetwork(ctx context.Context, tab TabHandle, rules NetworkPolicy) error
	Events() <-chan EngineEvent
	Close() error
}
```
`ServoDriver` is the primary implementation; `GeckoBiDiDriver` implements the exact same 14 methods over WebDriver BiDi.

---

## 4. `apexcode-browser` MCP Server & `apexcode-vault` Integration

### 4.1 Dual-Mode Togglable MCP Server (`app/internal/browsermcp/`)
Modeled directly on `app/internal/mcpbroker/broker.go` and Phase 1's `app/internal/vaultmcp/`:
- **Reserved Built-in Name:** `"apexcode-browser"` (reserved alongside `"apexcode"` and `"apexcode-vault"` in `app/internal/shell/mcp_config.go`).
- **Config Integration (`<stateDir>/vault_mcp.json`):** Activates the Phase 1 toggle fields `BrowserInternalEnabled` (default `false`, toggled live in Settings / Sidebar) and `BrowserExternalEnabled` (default `false`, binding `127.0.0.1:<BrowserExternalPort>`, default `18791`, authenticated with a `0600` persistent rotatable 256-bit Bearer token using `crypto/subtle.ConstantTimeCompare`).
- **Internal Per-Thread Injection:** When `BrowserInternalEnabled == true`, `SessionManager` calls `browserMgr.MCPServerForThread(threadID)` during ACP `session/new` / `session/load`, issuing a unique per-thread Bearer token and revoking it in `Stop()` / `CloseThread()`.

### 4.2 Exact `apexcode-browser` MCP Tool Surface (12 Tools)

| Tool | Arguments (JSON camelCase) | Behavior & Return Shape |
| :--- | :--- | :--- |
| **`browser_open`** | `{url?, profile?: "ephemeral"\|"workspace", width?: 1280, height?: 800, openPane?: true}` | Lazily starts worker if needed, opens tab, optionally opens/focuses `BrowserPane.svelte` (`EventBrowserOpen`), navigates if `url` set. Returns `{tabId, title, committedUrl, origin, snapshotEpoch, vaultMatches}`. |
| **`browser_navigate`** | `{tabId, action: "goto"\|"back"\|"forward"\|"reload", url?, waitUntil?: "commit"\|"domcontentloaded"\|"networkidle"}` | Blocks `file://`, `javascript:`, and cloud metadata SSRF IPs (`169.254.169.254`, `fd00:ec2::254`, `metadata.google.internal`). Increments `snapshotEpoch`; returns `{tabId, status, committedUrl, origin, title, snapshotEpoch, vaultMatches, humanChallenge?}`. |
| **`browser_snapshot`** | `{tabId, mode?: "interactive"\|"full"\|"text", scopeRef?, maxNodes?: 400}` | Prunes Servo's DOM + `AccessKit` tree in Go into token-dense refs (`@e1 button "Sign in"`, `@e2 input[email] name="login"`, `@e3 input[password] value="[REDACTED]"`). Returns `{tabId, committedUrl, snapshotEpoch, refs[], treeText}`. |
| **`browser_click`** | `{tabId, ref, snapshotEpoch, button?: "left"\|"right"\|"middle", clickCount?: 1, modifiers?: []}` | Verifies `snapshotEpoch` matches current DOM generation (fails fast with `ERR_STALE_SNAPSHOT` if page navigated/mutated), scrolls `@eN` into view, dispatches native trusted pointer press/release (`isTrusted: true`). |
| **`browser_type`** | `{tabId, ref, snapshotEpoch, text, clearFirst?: true, submit?: false}` | Verifies `snapshotEpoch`, focuses `@eN`, dispatches trusted key/IME text insertion (and `Enter` if `submit: true`). Rejects typing raw secrets if value matches a known Vault secret warning heuristic. |
| **`browser_scroll`** | `{tabId, direction?: "down"\|"up"\|"left"\|"right", amountPx?: 600, ref?}` | Scrolls viewport or target scrollable container `@eN` via native wheel event; returns `{scrollX, scrollY, maxScrollY}`. |
| **`browser_screenshot`** | `{tabId, ref?, fullPage?: false, maskSecrets?: true}` | Reads current WebRender offscreen buffer in Go, composites solid masking boxes over all `input[type=password]` and `vault-tainted` layout rects (always enforced for agent calls!), returns MCP `image/webp` (or `image/png`) + viewport dimensions. |
| **`browser_console`** | `{tabId, level?: "all"\|"warn"\|"error", sinceSeq?: 0, limit?: 100, clear?: false}` | Reads Go-side ring buffer (max 500 entries/tab) of page `console.*` and uncaught JS exceptions, passed through the **Vault Taint Scrubber**. |
| **`browser_network`** | `{tabId, action: "list"\|"detail"\|"set_headers"\|"block_patterns", requestId?, headers?, patterns?, limit?: 100}` | Inspects Go-side sanitized HAR ring buffer (headers/bodies scrubbed of Vault secrets & `Authorization`/`Cookie` redacted by default) or configures per-tab extra headers / URL blocklists. |
| **`browser_eval`** | `{tabId, expression, isolatedWorld?: true}` | Evaluates JS inside an isolated SpiderMonkey compartment (`isolatedWorld: true` leaves zero `window.*` globals on page). Tainted DOM nodes mask `.value` reads in the agent world, and output passes through the Vault Taint Scrubber. |
| **`browser_fill_login`** | `{tabId, usernameRef, passwordRef, snapshotEpoch, credential?, submitRef?}` | **Blind Vault Login Autofill:** verifies engine-committed origin against `apexcode-vault`, injects `username` + `password` directly into Servo DOM nodes, optionally clicks `submitRef`. Returns `{filled: true, credentialId, matchedDomain, submitted}` — **never returns the password**. |
| **`browser_fill_auth_code`** | `{tabId, codeRef, snapshotEpoch, credential?, minRemainingSeconds?: 5, submitRef?}` | **Blind Vault TOTP Autofill:** verifies engine-committed origin (or linked `linkedAuthCodeId` from last login on same tab/origin), generates fresh RFC 6238 code (waiting up to 5s if expiring), injects directly into `codeRef`, optionally clicks `submitRef`. Returns `{filled: true, credentialId, expiresInSeconds}` — **never returns seed or code**. |

### 4.3 Zero-Leak `apexcode-vault` Integration Contract

```mermaid
sequenceDiagram
  participant Agent as ACP Agent Thread
  participant BMCP as browsermcp (Go)
  participant Ctrl as browser.Manager (Go)
  participant Servo as apex-servo-worker (Rust)
  participant Vault as vault.Store (Go)

  Agent->>BMCP: browser_fill_login(tabId, usernameRef="@e2", passwordRef="@e3", epoch=4)
  BMCP->>Ctrl: FillLogin(callerThreadId, args)
  Ctrl->>Servo: CommittedState(tabId) + ResolveRef("@e2","@e3", epoch=4)
  Servo-->>Ctrl: topOrigin="https://github.com", frameOrigin="https://github.com", nodeIds=[42, 43]
  Note over Ctrl: Reject if topOrigin != frameOrigin, non-HTTPS (unless localhost), or opaque origin
  Ctrl->>Vault: ResolveLoginForAutofill(ctx, credential="", verifiedOrigin="https://github.com", caller)
  Note over Vault: Calls DomainMatchesURL(cred.Domains, "https://github.com")<br/>Works even when allowAgentRead == false!<br/>Appends audit entry to vault_audit.jsonl
  Vault-->>Ctrl: {CredentialID, Username, Password, LinkedAuthCodeID} (in Go RAM only)
  Ctrl->>Ctrl: RegisterTabTaint(tabId, Password)
  Ctrl->>Servo: FillSecretField(nodeId=43, Password) over 0600 Unix socket
  Servo-->>Ctrl: ok (node 43 flagged VAULT_TAINTED in DOM)
  Ctrl-->>BMCP: {filled: true, credentialId: "cred-1", matchedDomain: "github.com"}
  BMCP-->>Agent: JSON result (ZERO secret material in LLM context)
```

#### Required Phase 2 Addition to `app/internal/vault/` (1 Method)
Phase 1's `Store.GetPasswordForAgent` rightly fails closed when `allowAgentRead == false` so `vault_get_password` can never hand raw passwords to an LLM. Phase 2 adds a package-internal/trusted Go method on `*vault.Store`:
```go
// ResolveLoginForAutofill is called ONLY by app/internal/browser with an engine-verified committed HTTPS origin.
// Unlike GetPasswordForAgent, it succeeds when allowAgentRead == false because the secret never leaves Go/Engine IPC.
func (s *Store) ResolveLoginForAutofill(idOrNameOrDomain, verifiedOriginURL, caller string) (AutofillLogin, error)
```

#### Five-Layer Secret Exfiltration Defense
1. **Engine-Authoritative Origin Check (Zero Trust in LLM Args):** `browser_fill_login` and `browser_fill_auth_code` **do not accept a `url` parameter from the agent**. They query `EngineDriver.CommittedState(tabId)` directly from Servo's `Constellation`, require `topFrameOrigin == targetFrameOrigin` (blocking cross-origin iframe traps), enforce `https://` (allowing `http://` only for `127.0.0.1` / `localhost` / `[::1]`), and validate via `vault.DomainMatchesURL` (which already defeats `https://github.com@evil.com` userinfo spoofing).
2. **DOM Snapshot & Agent-World Eval Tainting:** Inside `apex-servo-worker`, `FillSecretField` sets a non-script-clearing `VAULT_TAINTED` bit on the `HTMLInputElement`. Even if hostile or user-clicked page JS toggles `input.type = "text"` ("show password"), `CaptureDOMAndAX` always serializes tainted nodes as `value="[REDACTED:vault]"`, and `EvalJS(..., isolatedWorld: true)` intercepts `.value` / `FormData` reads on tainted nodes before returning to Go.
3. **Screenshot Bounding-Box Redaction:** Whenever `apex-servo-worker` presents a frame to the `mmap` ring, it attaches the layout bounding boxes (`Rect`) of every `input[type=password]` and `VAULT_TAINTED` element. `browser.Manager` paints opaque `[••• VAULT •••]` rectangles over those coordinates before encoding any `browser_screenshot` response, defeating vision-model password scraping.
4. **Multi-Encoding Output Scrubber:** Every secret injected into a tab is registered in that tab's in-memory `TaintSet`. All outputs of `browser_snapshot`, `browser_eval`, `browser_console`, and `browser_network` pass through Phase 1 `vault`'s multi-encoding scrubber (raw, `url.QueryEscape`, `base64.StdEncoding`, `base64.RawStdEncoding`).
5. **Cross-Origin Exfiltration Tripwire:** While a tab's `TaintSet` is non-empty, the Go network policy monitors outbound requests; if a script attempts to send any tainted secret substring (raw/URL/base64) to a destination host that fails `vault.DomainMatchesURL` for that credential (and is not an explicitly linked SSO domain), the request is aborted before transmission and logged to `vault_audit.jsonl` as `denied_exfil`.

---

## 5. Viewport & UX inside Wails v3 (`BrowserPane.svelte`)

### 5.1 Tiling Pane Integration (`layout.ts` & `Pane.svelte`)
ApexCode's split-pane workspace (`app/frontend/src/lib/layout.ts` and `Pane.svelte`) already hosts non-thread inspectable tabs (`'ledger' | 'worker-diff' | 'settings' | 'files' | 'swarm'`). Phase 2 adds `'browser'`:
- **`BrowserPaneTab` in `layout.ts`:** `{ kind: 'browser', id: string, tabId: string, label?: string }`.
- **TUI-Consistent Chrome (`BrowserPane.svelte`):**
  - Top compact monospace bar: `[←] [→] [↻]` · `[🔒 https://github.com]` · `[🔑 Vault: 1 login, 1 TOTP]` · `[● Agent | ○ Human]` · `[Refs @e]` · `[↗ Pop Out]`.
  - Optional collapsible bottom drawer (`1-line` collapsed, keyboard toggleable) showing live **Network (`200 POST /session`)**, **Console**, and **Agent Action Pulse** (`clicked @e4 "Sign in"`).

### 5.2 Low-Latency Frame Streaming & Interactive Input Forwarding
- **Why Not Wails `app.Event.Emit` for Video Frames?** Wails v3 events JSON-serialize payloads across the bridge; pushing base64 images at 30–60 fps bloats WebView GC and latency.
- **Authenticated Loopback Binary WebSocket:** `app/go.mod` already includes `github.com/coder/websocket`. `BrowserService` exposes `GetStreamEndpoint(tabId)` returning `ws://127.0.0.1:<ephemeral>/ws/browser?tab=<tabId>&token=<256bit-ui-token>`.
  - **Downstream (Go → `<canvas>`):** Binary frame header (`[1B kind][4B seq][2B x][2B y][2B w][2B h][WebP/RGBA payload]`, plus JSON metadata frames for `@eN` ref bounding boxes and cursor shape). `BrowserPane.svelte` decodes via browser-native `createImageBitmap(blob)` onto a HiDPI `<canvas>` (`devicePixelRatio`-scaled) in `< 3 ms` at up to 60 fps when active (throttled to 2 fps when unfocused/backgrounded).
  - **Upstream (`<canvas>` → Go → Servo):** When **Human Mode** (or interactive hover/click) is active, `<canvas>` captures `pointerdown`, `pointermove`, `pointerup`, `wheel`, `keydown`, `keyup`, and clipboard paste, normalizes coordinates to Servo's logical viewport, and sends compact binary input packets over the same WebSocket to `EngineDriver.DispatchInput`.

### 5.3 Pop-Out Windows & Human-in-the-Loop CAPTCHA / SSO Handoff
- **Strict Anti-CAPTCHA / Challenge Boundary:** ApexCode agents **never** solve, click through, wait out, or bypass CAPTCHAs, Cloudflare Turnstile, reCAPTCHA, hCaptcha, proof-of-work gates, or hardware WebAuthn/Passkey prompts.
- **Automated Challenge Detection → Seamless Human Handoff:**
  1. When `browser.Manager` detects a challenge gate (Turnstile/reCAPTCHA/hCaptcha challenge frames, HTTP `403`/`429` challenge headers, or an unrecognized SSO/WebAuthn prompt), it transitions the tab to `StateAwaitingHuman`, emits `EventBrowserHumanRequired`, and returns `{status: "human_required", reason: "captcha_or_sso_gate", tabId}` to the calling MCP tool—instructing the agent to **stop and wait for the operator**.
  2. In the UI, `BrowserPane.svelte` flashes an inline TUI banner: `[HUMAN ACTION REQUIRED: Complete verification / SSO, then click Resume Agent]`, automatically switches the tab from `Agent` to `Human` input mode, and offers two 1-click pop-out options:
     - **Wails Detached Window (`↗ Pop Out Pane`):** Uses `WindowManager.OpenWindow` (`app/wailshost.go`) to float `BrowserPane.svelte` onto another monitor—identical to detached agent threads.
     - **Native Engine Window (`⊞ Native Window`):** Calls `EngineDriver.SetNativeWindowVisible(tabId, true)` so `apex-servo-worker` attaches a direct OS `winit`/AppKit Metal surface for 120 Hz zero-latency interaction or OS-native dialog sheets, re-hiding cleanly back into offscreen streaming when the operator clicks **Hand Back to Agent**.

---

## 6. Low-Level Engine Tinkering Playbook

Because of the Go/Servo split, the operator can tinker at two distinct altitudes without ever touching a 40-minute Firefox build:

1. **2-Second Pure-Go Tinkering (`app/internal/browser/`):**
   - **Custom Network & Auth Pipelines:** Rewrite headers, inject workspace mTLS client certs, record/replay deterministic HTTP fixtures for offline agent evals, or synthesize custom `apex://` local documentation/dashboard responses in Go.
   - **Custom DOM/AX Compression Heuristics:** Experiment with new token-saving DOM distillation formats, vision-free layout spatial maps, or diff-only `browser_snapshot` deltas (`+added` / `-removed` `@eN` nodes since `lastEpoch`).
2. **5-Second Incremental Rust Engine Tinkering (`engine/servo-worker/`):**
   - **Deterministic Time & Entropy:** Hook SpiderMonkey's `Date.now()`, `performance.now()`, `Math.random()`, and `requestAnimationFrame` stepper inside `components/script` for 100% reproducible UI integration tests.
   - **Zero-Trace Preload Intrinsics:** Expose privileged internal DOM/layout observers inside a non-web-visible SpiderMonkey compartment so web pages see a pristine, unmodified `window` prototype chain.
   - **Custom `components/net` TLS / DNS Stack:** Swap or tune Servo's Rust `hyper`/`rustls` connector, custom DNS resolver, or per-tab SOCKS5/WireGuard tunnel per workspace.

---

## 7. Phased Build Plan, Packaging & Risk Matrix

### 7.1 Packaging Strategy (`darwin/arm64` First)
- **`go build` Isolation:** `engine/servo-worker/` is a standalone Cargo workspace (`Cargo.toml` pinned to a verified `servo/servo` revision + prebuilt `mozjs`). Daily Go & Svelte work (`wails3 dev`, `go test -race ./...`) requires **zero Rust compilation**—tests run against an in-process `MockEngineDriver` in `app/internal/browser/mock_driver.go`.
- **Bundle Placement:** Production packaging (`app/Taskfile.yml` → `darwin:package`) places the signed `apex-servo-worker` binary at `ApexCode.app/Contents/Helpers/apex-servo-worker` (~30 MB compressed impact on `.dmg`), or downloads a signed matching-version engine pack into `<stateDir>/engines/servo-<ver>/` on first toggle of `apexcode-browser`.

### 7.2 Milestones & Realistic Effort Estimates

| Phase | Milestone | Scope & Exit Gate | Est. Effort |
| :--- | :--- | :--- | :--- |
| **B0** | **`apex-servo-worker` Spike (`darwin/arm64`)** | Standalone ~1,200-LoC Rust host wrapping `libservo` (`OffscreenRenderingContext`, `WebViewDelegate`, `AccessKit`, `mmap` frame export, Unix socket JSON-RPC). **Gate:** Render live HTTPS sites offscreen at 60 fps & dump AX+DOM refs + PNG on Apple Silicon. | **5–7 eng days** |
| **B1** | **Go Control Plane & `apexcode-browser` MCP** | `app/internal/browser/` (`EngineDriver`, `MockEngineDriver`, ref indexer `@e1..@eN`, `snapshotEpoch`, console/network rings) + `app/internal/browsermcp/` (internal per-thread + external `:18791` MCP toggles, first 10 tools). **Gate:** `go test -race ./internal/browser/... ./internal/browsermcp/...` 100% green; ACP agent navigates & clicks localhost test app. | **5–6 eng days** |
| **B2** | **Zero-Leak `apexcode-vault` Autofill** | Add `Store.ResolveLoginForAutofill`, implement `browser_fill_login` & `browser_fill_auth_code`, `VAULT_TAINTED` node tracking, screenshot bbox masking, multi-encoding scrubber, and exfil tripwire. **Gate:** Adversarial red-team test suite proves zero password/seed leakage across all 12 MCP tools even after `input.type="text"` mutation. | **3–4 eng days** |
| **B3** | **`BrowserPane.svelte` & Human Handoff** | Loopback binary WebSocket frame streamer, HiDPI `<canvas>` viewer, pointer/key/IME forwarding, Wails pop-out window, and `StateAwaitingHuman` CAPTCHA/SSO handoff banner. **Gate:** 60 fps interactive browsing inside split pane + seamless human SSO/challenge handoff & resume. | **4–5 eng days** |
| **B4** | **Cross-Platform & Optional `GeckoBiDiDriver`** | Linux/Windows worker builds (`shm`/Named Pipe abstraction), deep tinkering hooks (custom `apex://` protocol, deterministic clock), and optional `GeckoBiDiDriver` fallback adapter for legacy SPAs. **Gate:** Identical MCP + Vault test suite passes against both `ServoDriver` and `GeckoBiDiDriver`. | **5–7 eng days** |

### 7.3 Key Risks & Concrete Mitigations

| Risk | Likelihood / Impact | Concrete Mitigation |
| :--- | :--- | :--- |
| **Servo 2026 web-compat breaks on a target enterprise OAuth/SPA page** | **Medium / High** | Keep `EngineDriver` narrow (14 methods) from Day 1 so `GeckoBiDiDriver` (Phase B4) can be selected per-domain or per-tab (`engine: "servo" \| "gecko"`) without changing any Vault, MCP, or UI code. |
| **Offscreen GPU context contention across macOS / Linux / Windows** | **Medium / Medium** | Use Servo's `SoftwareRenderingContext` / Surfman headless Metal-backed context on `darwin/arm64` first (verified in Servo CI), with automatic fallback to CPU software rasterization on headless Linux CI or older Windows drivers. |
| **Password leakage via CSS/JS reveal button or `FormData` read** | **Low / Critical** | Enforce engine-level `VAULT_TAINTED` flag on the DOM node itself (survives `type="text"` toggles) + mandatory screenshot bbox masking + Go multi-encoding taint scrubbing + cross-origin POST tripwire. |
| **`libservo` upstream API churn between Servo point releases** | **Medium / Low** | Confine all `libservo` imports to `engine/servo-worker/` (~1,200 LoC) pinned to tagged releases (e.g., Servo 0.9.x), insulating `apex/app` Go code completely from Rust crate API changes. |

---

## 8. Verified References (2026)

1. **Servo Project & Linux Foundation Europe Stewardship:** [https://servo.org/](https://servo.org/)
2. **Servo Embedding API (`Servo`, `WebView`, `WebViewBuilder`, `WebViewDelegate`, `RenderingContext`):** [https://github.com/servo/servo/blob/master/components/servo/lib.rs](https://github.com/servo/servo/blob/master/components/servo/lib.rs)
3. **Servo 2025 WPT Pass-Rate Progression (48.2% → 61.6% tests, 93.4% / 1.86M subtests):** [https://blogs.igalia.com/mrego/servo-2025-stats/](https://blogs.igalia.com/mrego/servo-2025-stats/)
4. **Servo 2026 Engine & WebView API Updates (June 2026 Recap / Post-Quantum Crypto / Custom Elements):** [https://servo.org/blog/2026/07/31/june-in-servo/](https://servo.org/blog/2026/07/31/june-in-servo/)
5. **Servo 0.7 Milestone & SpiderMonkey Upgrades:** [https://www.phoronix.com/news/Servo-0.7-Changes](https://www.phoronix.com/news/Servo-0.7-Changes)
6. **Removal of Legacy `libsimpleservo` C API (`servo#31172`):** [https://servo.org/blog/2024/02/28/gamepads-font-fallback-space-jam/](https://servo.org/blog/2024/02/28/gamepads-font-fallback-space-jam/)
7. **Servo Binary Size Optimization Tracking (~80–86 MB stripped baseline):** [https://github.com/servo/servo/issues/49095](https://github.com/servo/servo/issues/49095)
8. **Prebuilt SpiderMonkey Rust Bindings (`servo/mozjs`):** [https://github.com/servo/mozjs](https://github.com/servo/mozjs)
9. **Mozilla WebDriver BiDi Architecture & Status:** [https://wiki.mozilla.org/WebDriver/RemoteProtocol/WebDriver_BiDi](https://wiki.mozilla.org/WebDriver/RemoteProtocol/WebDriver_BiDi)
10. **Camoufox Custom C++ Gecko Patching & Juggler Isolation:** [https://camoufox.com/introduction/](https://camoufox.com/introduction/)
11. **Ladybird February 2026 Pivot from C++/Swift to Rust (`LibJS` Port):** [https://ladybird.org/posts/adopting-rust/](https://ladybird.org/posts/adopting-rust/)
12. **Ladybird November 2026 macOS/Linux Alpha Overview:** [https://medium.com/@yfrans/a-new-web-engine-has-arrived-be5849a0d1ee](https://medium.com/@yfrans/a-new-web-engine-has-arrived-be5849a0d1ee)
