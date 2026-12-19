# `apex-servo-worker`

Standalone out-of-process **Mozilla-lineage Servo** (`libservo`: **SpiderMonkey** + **Stylo** + **WebRender** + **AccessKit**) worker for ApexCode's Agentic Browser (`docs/design/agentic-browser-engine.md`).

## Protocol

Speaks length-prefixed (`u32` big-endian) **JSON-RPC 2.0** over a `0600` Unix Domain Socket matching `app/internal/browser/servo_driver.go`:

- `tab.create` / `tab.close` / `tab.resize`
- `tab.navigate`
- `tab.committedState` (authoritative `WebView` origin — never spoofable by page JS)
- `tab.captureDOMAndAX` (DOM + layout rects + tainted node tracking)
- `tab.dispatchInput` (trusted `isTrusted: true` input events with `notify_input_event_handled` completion wait)
- `tab.fillSecretField` (native `HTMLInputElement.prototype.value` setter + `VAULT_TAINTED` getter redaction)
- `tab.evalJS` (SpiderMonkey JS evaluation)
- `tab.readFrame` (fast 60 fps `format: "jpeg"` with `lastSeq` unchanged-frame short-circuit, plus lossless `format: "png"` + `sensitiveRects` for agent screenshots)
- `tab.setNativeWindowVisible`
- `tab.configureNetwork`

Async notifications emitted without an `id`: `NavigationCommitted`, `ConsoleEntry`, `NetworkRequestPaused`, `HumanChallengeDetected`, `FrameReady`.

Pass `--lifeline-fd 3` so the worker exits immediately if the parent `apexcode` process dies.

## Building

### Protocol Skeleton (Pure Rust std — 1 second)
```sh
cargo build --release
```

### Full `libservo` Engine (Prebuilt `mozjs` — Zero C++ JS VM Rebuild)
`Cargo.toml` is pinned to `servo/servo@396ddcf` (`servo v0.9.0`, Rust `1.99.1`) with `default-features = false, features = ["aws-lc-rs", "bundled", "js_jit"]`. `mozjs-sys` downloads precompiled SpiderMonkey archives (`aarch64-apple-darwin`, `x86_64-unknown-linux-gnu`, `x86_64-pc-windows-msvc`) automatically—no C++ JS VM build required.

```sh
CARGO_NET_GIT_FETCH_WITH_CLI=true cargo build --release --features servo-engine
cp target/release/apex-servo-worker ../../bin/apex-servo-worker.tmp && mv -f ../../bin/apex-servo-worker.tmp ../../bin/apex-servo-worker
```

When `bin/apex-servo-worker` is present, `make app-canary-install` and `make app-active-install` bundle and sign it automatically at `Contents/Helpers/apex-servo-worker`. You can also place it at `<stateDir>/engines/apex-servo-worker` or set `APEXCODE_SERVO_WORKER=/path/to/apex-servo-worker`.

When `apex-servo-worker` is absent, `browser.NewEngineDriver` in `"auto"` mode falls back cleanly to the **Mozilla Gecko WebDriver BiDi** driver (`Firefox Developer Edition.app` / `Firefox.app` / `librewolf` / `waterfox` / `camoufox`).
