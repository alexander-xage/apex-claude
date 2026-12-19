# `apex-servo-worker`

Standalone out-of-process **Mozilla-lineage Servo** (`libservo`: **SpiderMonkey** + **Stylo** + **WebRender** + **AccessKit**) worker for ApexCode's Agentic Browser (`docs/design/agentic-browser-engine.md`).

## Protocol

Speaks length-prefixed (`u32` big-endian) **JSON-RPC 2.0** over a `0600` Unix Domain Socket matching `app/internal/browser/servo_driver.go`:

- `tab.create` / `tab.close`
- `tab.navigate`
- `tab.committedState` (authoritative `Constellation` origin — never spoofable by page JS)
- `tab.captureDOMAndAX` (DOM + AccessKit tree + tainted node bitmask)
- `tab.dispatchInput` (trusted `isTrusted: true` input events)
- `tab.fillSecretField` (native Rust `HTMLInputElement` value setter + non-script-clearable `VAULT_TAINTED` flag)
- `tab.evalJS` (isolated SpiderMonkey compartment)
- `tab.readFrame` (offscreen WebRender frame + sensitive layout rects)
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
Servo delegates ECMAScript/Wasm to Mozilla **SpiderMonkey** via [`servo/mozjs`](https://github.com/servo/mozjs). By default, `mozjs-sys` downloads precompiled target archives (`aarch64-apple-darwin`, `x86_64-unknown-linux-gnu`, `x86_64-pc-windows-msvc`) automatically—no local C++ SpiderMonkey build is needed.

1. Pin a verified `servo/servo` commit in `Cargo.toml` under `[dependencies]` behind `--features servo-engine`.
2. Build on macOS `arm64`:
   ```sh
   cargo build --release --features servo-engine
   ```
3. Place the signed binary at:
   - `ApexCode.app/Contents/Helpers/apex-servo-worker`, OR
   - `<stateDir>/engines/apex-servo-worker`, OR
   - set `APEXCODE_SERVO_BIN=/path/to/apex-servo-worker`.

When `apex-servo-worker` is not yet built/installed, `browser.NewEngineDriver` in `"auto"` mode automatically uses the real **Mozilla Gecko WebDriver BiDi** driver (`Firefox Developer Edition.app` / `Firefox.app` / `librewolf` / `waterfox` / `camoufox`).
