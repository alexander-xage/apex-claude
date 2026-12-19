//! `apex-servo-worker` — Out-of-process Mozilla-lineage engine worker (libservo + SpiderMonkey + Stylo + WebRender).
//!
//! Speaks length-prefixed (`u32` big-endian) JSON-RPC 2.0 over a `0600` Unix Domain Socket
//! matching `app/internal/browser/servo_driver.go`.
//!
//! Build real engine:
//!   cargo build --release --features servo-engine
//!
//! Flags:
//!   --socket <path>       Unix domain socket path to bind (chmod 0600)
//!   --lifeline-fd <fd>    Optional lifeline pipe fd from parent; exits immediately on EOF
//!   --profile <name>      "ephemeral" (default) or "workspace"

use std::env;
use std::fs;
use std::io::{self, Read, Write};
use std::os::unix::fs::PermissionsExt;
use std::os::unix::net::{UnixListener, UnixStream};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread;

const MAX_RPC_BYTES: usize = 64 * 1024 * 1024;

fn parse_args() -> (String, Option<i32>, String) {
    let args: Vec<String> = env::args().collect();
    let mut socket_path = String::new();
    let mut lifeline_fd: Option<i32> = None;
    let mut profile = String::from("ephemeral");

    let mut i = 1;
    while i < args.len() {
        match args[i].as_str() {
            "--socket" if i + 1 < args.len() => {
                socket_path = args[i + 1].clone();
                i += 2;
            }
            "--lifeline-fd" if i + 1 < args.len() => {
                lifeline_fd = args[i + 1].parse::<i32>().ok();
                i += 2;
            }
            "--profile" if i + 1 < args.len() => {
                profile = args[i + 1].clone();
                i += 2;
            }
            _ => i += 1,
        }
    }
    (socket_path, lifeline_fd, profile)
}

#[cfg(unix)]
fn spawn_lifeline_watcher(fd: i32, shutdown: Arc<AtomicBool>) {
    use std::os::unix::io::FromRawFd;
    thread::spawn(move || {
        // Safety: parent passes a dedicated read-end pipe fd for lifeline EOF detection.
        let mut f = unsafe { fs::File::from_raw_fd(fd) };
        let mut buf = [0u8; 16];
        loop {
            match f.read(&mut buf) {
                Ok(0) | Err(_) => {
                    shutdown.store(true, Ordering::SeqCst);
                    std::process::exit(0);
                }
                Ok(_) => continue,
            }
        }
    });
}

fn read_frame(stream: &mut UnixStream) -> io::Result<Option<Vec<u8>>> {
    let mut hdr = [0u8; 4];
    match stream.read_exact(&mut hdr) {
        Ok(()) => {}
        Err(e) if e.kind() == io::ErrorKind::UnexpectedEof => return Ok(None),
        Err(e) => return Err(e),
    }
    let len = u32::from_be_bytes(hdr) as usize;
    if len > MAX_RPC_BYTES {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            format!("frame too large: {len} bytes"),
        ));
    }
    let mut payload = vec![0u8; len];
    stream.read_exact(&mut payload)?;
    Ok(Some(payload))
}

fn write_frame(stream: &mut UnixStream, payload: &[u8]) -> io::Result<()> {
    let len = payload.len() as u32;
    stream.write_all(&len.to_be_bytes())?;
    stream.write_all(payload)?;
    stream.flush()
}

// ============================================================================
// REAL LIBSERVO ENGINE (--features servo-engine)
// ============================================================================

#[cfg(feature = "servo-engine")]
mod engine {
    use super::*;
    use base64::Engine as _;
    use dpi::PhysicalSize;
    use image::codecs::jpeg::JpegEncoder;
    use image::codecs::png::PngEncoder;
    use image::{ColorType, ImageEncoder, RgbaImage};
    use serde::Deserialize;
    use serde_json::{json, Value};
    use servo::{
        ConsoleLogLevel, DeviceIntRect, DeviceIntSize, DevicePoint, EventLoopWaker, InputEvent,
        InputEventId, InputEventResult, JSValue, Key, KeyState, KeyboardEvent, LoadStatus,
        Modifiers, MouseButton, MouseButtonAction, MouseButtonEvent, MouseMoveEvent, NamedKey,
        NavigationRequest, Preferences, RenderingContext, Servo, ServoBuilder,
        SoftwareRenderingContext, WebResourceLoad, WebResourceResponse, WebView, WebViewBuilder,
        WebViewDelegate, WheelDelta, WheelEvent, WheelMode,
    };
    use std::cell::{Cell, RefCell};
    use std::collections::HashMap;
    use std::net::IpAddr;
    use std::rc::Rc;
    use std::sync::mpsc::{self, Receiver, Sender};
    use std::sync::Mutex;
    use std::time::{Duration, Instant};
    use url::Url;

    #[derive(Clone)]
    struct AtomicWaker(Arc<AtomicBool>);

    impl EventLoopWaker for AtomicWaker {
        fn clone_box(&self) -> Box<dyn EventLoopWaker> {
            Box::new(self.clone())
        }
        fn wake(&self) {
            self.0.store(true, Ordering::Release);
        }
    }

    #[derive(Debug, Deserialize)]
    struct RpcRequest {
        #[serde(default)]
        id: u64,
        method: String,
        #[serde(default)]
        params: Value,
    }

    struct PendingRpc {
        req: RpcRequest,
        reply: Sender<String>,
    }

    #[derive(Clone, Default)]
    struct TabPolicy {
        block_patterns: Vec<String>,
    }

    struct TabDelegate {
        tab_id: String,
        url_changed: Cell<bool>,
        last_input_handled: Cell<Option<InputEventId>>,
        frame_dirty: Cell<bool>,
        frame_seq: Cell<u64>,
        load_status: Cell<LoadStatus>,
        title: RefCell<String>,
        url: RefCell<String>,
        policy: RefCell<TabPolicy>,
        notif_tx: Sender<String>,
    }

    impl TabDelegate {
        fn new(tab_id: String, notif_tx: Sender<String>) -> Self {
            Self {
                tab_id,
                url_changed: Cell::new(false),
                last_input_handled: Cell::new(None),
                frame_dirty: Cell::new(true),
                frame_seq: Cell::new(0),
                load_status: Cell::new(LoadStatus::Complete),
                title: RefCell::new(String::new()),
                url: RefCell::new("about:blank".to_string()),
                policy: RefCell::new(TabPolicy::default()),
                notif_tx,
            }
        }

        fn should_block_url(&self, raw: &Url) -> Option<&'static str> {
            let scheme = raw.scheme();
            if scheme == "data" || scheme == "blob" || scheme == "about" {
                if raw.as_str() == "about:blank" || scheme == "data" || scheme == "blob" {
                    return None;
                }
                return Some("ssrf_policy");
            }
            if scheme != "http" && scheme != "https" {
                return Some("ssrf_policy");
            }
            if !raw.username().is_empty() || raw.password().is_some() {
                return Some("ssrf_policy");
            }
            if let Some(host) = raw.host_str() {
                let lower = host.to_ascii_lowercase();
                if lower == "metadata.google.internal"
                    || lower == "metadata.goog"
                    || lower == "metadata"
                    || lower == "instance-data"
                    || lower == "169.254.169.254"
                    || lower == "100.100.100.200"
                    || lower == "[fd00:ec2::254]"
                    || lower == "fd00:ec2::254"
                {
                    return Some("ssrf_policy");
                }
                let trimmed = lower.trim_start_matches('[').trim_end_matches(']');
                if let Ok(ip) = trimmed.parse::<IpAddr>() {
                    match ip {
                        IpAddr::V4(v4) => {
                            let o = v4.octets();
                            if o[0] == 169 && o[1] == 254 {
                                return Some("ssrf_policy");
                            }
                            if o[0] == 100 && o[1] == 100 && o[2] == 100 && o[3] == 200 {
                                return Some("ssrf_policy");
                            }
                            if v4.is_unspecified() {
                                return Some("ssrf_policy");
                            }
                        }
                        IpAddr::V6(v6) => {
                            if v6.is_unspecified()
                                || (v6.segments()[0] & 0xffc0) == 0xfe80
                                || v6.to_string() == "fd00:ec2::254"
                            {
                                return Some("ssrf_policy");
                            }
                        }
                    }
                }
            }
            let url_str = raw.as_str();
            let pol = self.policy.borrow();
            for pat in &pol.block_patterns {
                if !pat.is_empty() && wildcard_match(pat, url_str) {
                    return Some("block_pattern");
                }
            }
            None
        }

        fn emit_notif(&self, method: &str, params: Value) {
            let msg = json!({
                "jsonrpc": "2.0",
                "method": method,
                "params": params,
            });
            let _ = self.notif_tx.send(msg.to_string());
        }
    }

    fn wildcard_match(pattern: &str, text: &str) -> bool {
        if !pattern.contains('*') {
            return text.contains(pattern);
        }
        let parts: Vec<&str> = pattern.split('*').collect();
        let mut rem = text;
        for (idx, part) in parts.iter().enumerate() {
            if part.is_empty() {
                continue;
            }
            if idx == 0 && !pattern.starts_with('*') {
                if let Some(rest) = rem.strip_prefix(part) {
                    rem = rest;
                } else {
                    return false;
                }
            } else if let Some(pos) = rem.find(part) {
                rem = &rem[pos + part.len()..];
            } else {
                return false;
            }
        }
        if !pattern.ends_with('*') {
            if let Some(last) = parts.last() {
                if !last.is_empty() && !text.ends_with(last) {
                    return false;
                }
            }
        }
        true
    }

    impl WebViewDelegate for TabDelegate {
        fn notify_new_frame_ready(&self, webview: WebView) {
            webview.paint();
            self.frame_dirty.set(true);
            let next = self.frame_seq.get().wrapping_add(1);
            self.frame_seq.set(next);
        }

        fn notify_url_changed(&self, _webview: WebView, url: Url) {
            let u = url.to_string();
            self.url_changed.set(true);
            *self.url.borrow_mut() = u.clone();
            self.emit_notif(
                "NavigationCommitted",
                json!({
                    "kind": "navigation",
                    "tabId": self.tab_id,
                    "url": u,
                    "title": self.title.borrow().clone(),
                }),
            );
        }

        fn notify_page_title_changed(&self, _webview: WebView, title: Option<String>) {
            *self.title.borrow_mut() = title.unwrap_or_default();
        }

        fn notify_load_status_changed(&self, _webview: WebView, status: LoadStatus) {
            self.load_status.set(status);
            if status == LoadStatus::Complete {
                self.frame_dirty.set(true);
                self.frame_seq.set(self.frame_seq.get().wrapping_add(1));
            }
        }

        fn notify_input_event_handled(
            &self,
            _webview: WebView,
            id: InputEventId,
            _result: InputEventResult,
        ) {
            self.last_input_handled.set(Some(id));
        }

        fn request_navigation(&self, _webview: WebView, nav: NavigationRequest) {
            if self.should_block_url(&nav.url).is_some() {
                nav.deny();
            } else {
                nav.allow();
            }
        }

        fn load_web_resource(&self, _webview: WebView, load: WebResourceLoad) {
            let url: Url = load.request().url.clone().into_url();
            let method = load.request().method.to_string();
            if let Some(reason) = self.should_block_url(&url) {
                self.emit_notif(
                    "NetworkRequestPaused",
                    json!({
                        "kind": "network_request",
                        "tabId": self.tab_id,
                        "method": method,
                        "url": url.to_string(),
                        "blocked": true,
                        "blockReason": reason,
                    }),
                );
                load.intercept(WebResourceResponse::new(url)).cancel();
                return;
            }
            self.emit_notif(
                "NetworkRequestPaused",
                json!({
                    "kind": "network_request",
                    "tabId": self.tab_id,
                    "method": method,
                    "url": url.to_string(),
                    "blocked": false,
                }),
            );
        }

        fn show_console_message(&self, _webview: WebView, level: ConsoleLogLevel, message: String) {
            let lvl = match level {
                ConsoleLogLevel::Error => "error",
                ConsoleLogLevel::Warn => "warn",
                ConsoleLogLevel::Info => "info",
                ConsoleLogLevel::Debug => "debug",
                _ => "log",
            };
            self.emit_notif(
                "ConsoleEntry",
                json!({
                    "kind": "console",
                    "tabId": self.tab_id,
                    "level": lvl,
                    "text": message,
                }),
            );
        }
    }

    struct TabEntry {
        webview: WebView,
        rc: Rc<SoftwareRenderingContext>,
        delegate: Rc<TabDelegate>,
        width: u32,
        height: u32,
        last_jpeg: Vec<u8>,
        last_jpeg_seq: u64,
        last_jpeg_quality: u8,
        last_png: Vec<u8>,
        last_png_seq: u64,
        mouse_x: f32,
        mouse_y: f32,
    }

    impl TabEntry {
        fn capture_rgba(&self) -> Option<RgbaImage> {
            let _ = self.rc.make_current();
            self.webview.paint();
            self.rc.present();
            let rect = DeviceIntRect::from_size(DeviceIntSize::new(
                self.width as i32,
                self.height as i32,
            ));
            self.rc.read_to_image(rect)
        }
    }

    fn encode_jpeg(img: &RgbaImage, quality: u8) -> Result<Vec<u8>, String> {
        let w = img.width();
        let h = img.height();
        let rgba = img.as_raw();
        let mut rgb = Vec::with_capacity((w * h * 3) as usize);
        for px in rgba.chunks_exact(4) {
            rgb.push(px[0]);
            rgb.push(px[1]);
            rgb.push(px[2]);
        }
        let mut out = Vec::with_capacity((w * h / 4) as usize);
        let mut enc = JpegEncoder::new_with_quality(&mut out, quality.clamp(30, 95));
        enc.encode(&rgb, w, h, ColorType::Rgb8.into())
            .map_err(|e| e.to_string())?;
        Ok(out)
    }

    fn encode_png(img: &RgbaImage) -> Result<Vec<u8>, String> {
        let mut out = Vec::with_capacity((img.width() * img.height() / 2) as usize);
        let enc = PngEncoder::new(&mut out);
        enc.write_image(img.as_raw(), img.width(), img.height(), ColorType::Rgba8.into())
            .map_err(|e| e.to_string())?;
        Ok(out)
    }

    fn js_value_to_json(v: &JSValue) -> (Value, &'static str) {
        match v {
            JSValue::Undefined => (Value::Null, "undefined"),
            JSValue::Null => (Value::Null, "null"),
            JSValue::Boolean(b) => (Value::Bool(*b), "boolean"),
            JSValue::Number(n) => (json!(n), "number"),
            JSValue::String(s) => (Value::String(s.clone()), "string"),
            JSValue::Array(arr) => (
                Value::Array(arr.iter().map(|x| js_value_to_json(x).0).collect()),
                "array",
            ),
            JSValue::Object(map) => {
                let mut m = serde_json::Map::new();
                for (k, val) in map {
                    m.insert(k.clone(), js_value_to_json(val).0);
                }
                (Value::Object(m), "object")
            }
            JSValue::Element(s)
            | JSValue::ShadowRoot(s)
            | JSValue::Frame(s)
            | JSValue::Window(s) => (Value::String(s.clone()), "object"),
        }
    }

    fn eval_js_sync(
        servo: &Servo,
        webview: &WebView,
        script: &str,
        timeout: Duration,
    ) -> Result<JSValue, String> {
        let result: Rc<RefCell<Option<Result<JSValue, String>>>> = Rc::new(RefCell::new(None));
        let slot = result.clone();
        webview.evaluate_javascript(script, move |res| {
            let mapped = res.map_err(|e| format!("{e:?}"));
            *slot.borrow_mut() = Some(mapped);
        });
        let deadline = Instant::now() + timeout;
        loop {
            servo.spin_event_loop();
            if let Some(res) = result.borrow_mut().take() {
                return res;
            }
            if Instant::now() >= deadline {
                return Err("javascript evaluation timed out".to_string());
            }
            thread::sleep(Duration::from_millis(1));
        }
    }

    fn origin_of(url_str: &str) -> String {
        if let Ok(u) = Url::parse(url_str) {
            if u.scheme() == "http" || u.scheme() == "https" {
                return u.origin().ascii_serialization();
            }
        }
        String::new()
    }

    const DOM_INIT_JS: &str = r#"(() => {
        const g = globalThis;
        if (!g.__apexNodes) {
            g.__apexNodes = new Map();
            g.__apexIds = new WeakMap();
            g.__apexNextId = 1;
        }
        if (!g.__apexTainted) {
            g.__apexTainted = new WeakSet();
        }
        if (!g.__apexValHooked) {
            g.__apexValHooked = true;
            g.__apexInputValDesc = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value');
            g.__apexAreaValDesc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
            if (g.__apexInputValDesc && g.__apexInputValDesc.get && g.__apexInputValDesc.set) {
                const origGet = g.__apexInputValDesc.get;
                const origSet = g.__apexInputValDesc.set;
                try {
                    Object.defineProperty(HTMLInputElement.prototype, 'value', {
                        configurable: true,
                        enumerable: true,
                        get() {
                            if (g.__apexTainted && g.__apexTainted.has(this)) return '[REDACTED:vault]';
                            return origGet.call(this);
                        },
                        set(v) { return origSet.call(this, v); }
                    });
                } catch (_) {}
            }
            if (g.__apexAreaValDesc && g.__apexAreaValDesc.get && g.__apexAreaValDesc.set) {
                const origGet = g.__apexAreaValDesc.get;
                const origSet = g.__apexAreaValDesc.set;
                try {
                    Object.defineProperty(HTMLTextAreaElement.prototype, 'value', {
                        configurable: true,
                        enumerable: true,
                        get() {
                            if (g.__apexTainted && g.__apexTainted.has(this)) return '[REDACTED:vault]';
                            return origGet.call(this);
                        },
                        set(v) { return origSet.call(this, v); }
                    });
                } catch (_) {}
            }
        }
    })()"#;

    const CAPTURE_DOM_JS: &str = r#"(() => {
        const g = globalThis;
        const nodes = [];
        const getId = (el) => {
            let id = g.__apexIds.get(el);
            if (!id) { id = g.__apexNextId++; g.__apexIds.set(el, id); g.__apexNodes.set(id, el); }
            return id;
        };
        const selector = 'a[href],button,input,textarea,select,[role="button"],[role="link"],[role="textbox"],[role="checkbox"],[role="radio"],[role="tab"],[tabindex]:not([tabindex="-1"]),h1,h2,h3';
        const els = document.querySelectorAll(selector);
        for (const el of els) {
            if (nodes.length >= 600) break;
            const rect = el.getBoundingClientRect();
            const cs = getComputedStyle(el);
            const visible = cs.display !== 'none' && cs.visibility !== 'hidden' && (rect.width > 0 || rect.height > 0);
            if (!visible) continue;
            const tag = (el.tagName || '').toLowerCase();
            const inputType = tag === 'input' ? (el.getAttribute('type') || 'text').toLowerCase() : '';
            const tainted = g.__apexTainted.has(el) || inputType === 'password';
            let val = '';
            if (tag === 'input' || tag === 'textarea' || tag === 'select') {
                if (tainted) {
                    val = '[REDACTED:vault]';
                } else {
                    const desc = tag === 'textarea' ? g.__apexAreaValDesc : g.__apexInputValDesc;
                    try { val = String(desc && desc.get ? desc.get.call(el) : (el.value || '')).slice(0, 200); } catch (_) { val = ''; }
                }
            }
            let label = el.getAttribute('aria-label') || '';
            if (!label && el.id) {
                const lbl = document.querySelector('label[for="' + CSS.escape(el.id) + '"]');
                if (lbl) label = (lbl.textContent || '').trim();
            }
            if (!label) label = el.getAttribute('placeholder') || el.getAttribute('title') || '';
            nodes.push({
                backendNodeId: getId(el),
                role: el.getAttribute('role') || '',
                tag,
                name: el.getAttribute('name') || el.id || '',
                label: label.slice(0, 120),
                text: (el.textContent || '').trim().slice(0, 120),
                inputType,
                autocomplete: el.getAttribute('autocomplete') || '',
                placeholder: (el.getAttribute('placeholder') || '').slice(0, 120),
                value: val,
                interactive: !['h1','h2','h3'].includes(tag),
                disabled: !!el.disabled,
                checked: !!el.checked,
                focused: document.activeElement === el,
                visible: true,
                tainted,
                frameOrigin: location.origin || '',
                rect: { x: rect.x, y: rect.y, width: rect.width, height: rect.height }
            });
        }
        const html = (document.documentElement && document.documentElement.innerHTML || '').toLowerCase();
        const text = (document.body && document.body.innerText || '').slice(0, 4000);
        return JSON.stringify({
            url: location.href,
            origin: location.origin || '',
            title: document.title || '',
            nodes,
            textContent: text,
            hasTurnstile: html.includes('challenges.cloudflare.com/turnstile') || html.includes('cf-turnstile'),
            hasRecaptcha: html.includes('google.com/recaptcha') || html.includes('g-recaptcha'),
            hasHcaptcha: html.includes('hcaptcha.com') || html.includes('h-captcha'),
            hasArkose: html.includes('arkoselabs.com') || html.includes('funcaptcha'),
            hasAwsWaf: html.includes('awswaf.com/captcha') || html.includes('aws-waf-captcha'),
            scrollX: window.scrollX || 0,
            scrollY: window.scrollY || 0,
            maxScrollY: Math.max(0, (document.documentElement.scrollHeight || 0) - window.innerHeight),
            viewportWidth: window.innerWidth || 0,
            viewportHeight: window.innerHeight || 0
        });
    })()"#;

    const SENSITIVE_RECTS_JS: &str = r#"(() => {
        const g = globalThis;
        const tainted = g.__apexTainted || new WeakSet();
        const rects = [];
        for (const el of document.querySelectorAll('input,textarea')) {
            const isPw = el.tagName === 'INPUT' && (el.getAttribute('type') || '').toLowerCase() === 'password';
            if (isPw || tainted.has(el)) {
                const r = el.getBoundingClientRect();
                if (r.width > 0 && r.height > 0) {
                    rects.push({ x: r.x, y: r.y, width: r.width, height: r.height });
                }
            }
        }
        return JSON.stringify(rects);
    })()"#;

    fn map_key_name(key: &str) -> Key {
        match key {
            "Enter" | "Return" => Key::Named(NamedKey::Enter),
            "Backspace" => Key::Named(NamedKey::Backspace),
            "Tab" => Key::Named(NamedKey::Tab),
            "Escape" | "Esc" => Key::Named(NamedKey::Escape),
            "ArrowUp" => Key::Named(NamedKey::ArrowUp),
            "ArrowDown" => Key::Named(NamedKey::ArrowDown),
            "ArrowLeft" => Key::Named(NamedKey::ArrowLeft),
            "ArrowRight" => Key::Named(NamedKey::ArrowRight),
            "Home" => Key::Named(NamedKey::Home),
            "End" => Key::Named(NamedKey::End),
            "PageUp" => Key::Named(NamedKey::PageUp),
            "PageDown" => Key::Named(NamedKey::PageDown),
            "Delete" => Key::Named(NamedKey::Delete),
            " " | "Space" => Key::Character(" ".to_string()),
            other => Key::Character(other.to_string()),
        }
    }

    fn map_modifiers(mods: &[String]) -> Modifiers {
        let mut m = Modifiers::empty();
        for s in mods {
            match s.to_ascii_lowercase().as_str() {
                "shift" => m |= Modifiers::SHIFT,
                "control" | "ctrl" => m |= Modifiers::CONTROL,
                "alt" | "option" => m |= Modifiers::ALT,
                "meta" | "cmd" | "command" | "super" => m |= Modifiers::META,
                _ => {}
            }
        }
        m
    }

    fn map_button(name: &str) -> MouseButton {
        match name.to_ascii_lowercase().as_str() {
            "middle" => MouseButton::Auxiliary,
            "right" => MouseButton::Secondary,
            _ => MouseButton::Primary,
        }
    }

    fn ok_resp(id: u64, result: Value) -> String {
        json!({ "jsonrpc": "2.0", "id": id, "result": result }).to_string()
    }

    fn err_resp(id: u64, code: i32, msg: impl Into<String>) -> String {
        json!({ "jsonrpc": "2.0", "id": id, "error": { "code": code, "message": msg.into() } })
            .to_string()
    }

    pub fn run(socket_path: String, lifeline_fd: Option<i32>, profile: String) -> io::Result<()> {
        let shutdown = Arc::new(AtomicBool::new(false));
        if let Some(fd) = lifeline_fd {
            spawn_lifeline_watcher(fd, Arc::clone(&shutdown));
        }

        let _ = fs::remove_file(&socket_path);
        let listener = UnixListener::bind(&socket_path)?;
        fs::set_permissions(&socket_path, fs::Permissions::from_mode(0o600))?;
        eprintln!("apex-servo-worker (libservo) listening on {socket_path} (profile={profile})");

        let (rpc_tx, rpc_rx): (Sender<PendingRpc>, Receiver<PendingRpc>) = mpsc::channel();
        let (notif_tx, notif_rx): (Sender<String>, Receiver<String>) = mpsc::channel();
        let waker_flag = Arc::new(AtomicBool::new(false));

        let shutdown_net = Arc::clone(&shutdown);
        let waker_net = Arc::clone(&waker_flag);
        thread::spawn(move || {
            let notif_rx = Arc::new(Mutex::new(notif_rx));
            for incoming in listener.incoming() {
                if shutdown_net.load(Ordering::SeqCst) {
                    break;
                }
                let mut stream = match incoming {
                    Ok(s) => s,
                    Err(_) => continue,
                };
                let write_stream = match stream.try_clone() {
                    Ok(s) => Arc::new(Mutex::new(s)),
                    Err(_) => continue,
                };

                // Forward async Servo notifications to the connected Go client.
                let ws_notif = Arc::clone(&write_stream);
                let nrx = Arc::clone(&notif_rx);
                let conn_alive = Arc::new(AtomicBool::new(true));
                let alive_notif = Arc::clone(&conn_alive);
                thread::spawn(move || {
                    while alive_notif.load(Ordering::Relaxed) {
                        let maybe_msg = {
                            let guard = nrx.lock().unwrap();
                            guard.recv_timeout(Duration::from_millis(50)).ok()
                        };
                        if let Some(msg) = maybe_msg {
                            if let Ok(mut w) = ws_notif.lock() {
                                if write_frame(&mut w, msg.as_bytes()).is_err() {
                                    break;
                                }
                            }
                        }
                    }
                });

                while let Ok(Some(frame)) = read_frame(&mut stream) {
                    let req: RpcRequest = match serde_json::from_slice(&frame) {
                        Ok(r) => r,
                        Err(e) => {
                            let resp = err_resp(0, -32700, format!("parse error: {e}"));
                            if let Ok(mut w) = write_stream.lock() {
                                let _ = write_frame(&mut w, resp.as_bytes());
                            }
                            continue;
                        }
                    };
                    let (reply_tx, reply_rx) = mpsc::channel();
                    if rpc_tx.send(PendingRpc { req, reply: reply_tx }).is_err() {
                        break;
                    }
                    waker_net.store(true, Ordering::Release);
                    let resp = reply_rx
                        .recv_timeout(Duration::from_secs(30))
                        .unwrap_or_else(|_| err_resp(0, -32000, "servo engine timeout"));
                    if let Ok(mut w) = write_stream.lock() {
                        if write_frame(&mut w, resp.as_bytes()).is_err() {
                            break;
                        }
                    }
                }
                conn_alive.store(false, Ordering::Relaxed);
            }
        });

        let mut prefs = Preferences::default();
        prefs.network_http_proxy_uri = String::new();
        prefs.network_https_proxy_uri = String::new();
        let servo = ServoBuilder::default()
            .preferences(prefs)
            .event_loop_waker(Box::new(AtomicWaker(Arc::clone(&waker_flag))))
            .build();

        let mut tabs: HashMap<String, TabEntry> = HashMap::new();
        let mut next_tab_num: u64 = 1;

        while !shutdown.load(Ordering::SeqCst) {
            servo.spin_event_loop();

            let mut handled = 0usize;
            while let Ok(pending) = rpc_rx.try_recv() {
                handled += 1;
                let resp = dispatch_rpc(
                    &servo,
                    &mut tabs,
                    &mut next_tab_num,
                    &notif_tx,
                    pending.req,
                );
                let _ = pending.reply.send(resp);
                servo.spin_event_loop();
            }

            if handled == 0 && !waker_flag.swap(false, Ordering::AcqRel) {
                thread::sleep(Duration::from_millis(2));
            }
        }

        let _ = fs::remove_file(&socket_path);
        Ok(())
    }

    fn dispatch_rpc(
        servo: &Servo,
        tabs: &mut HashMap<String, TabEntry>,
        next_tab_num: &mut u64,
        notif_tx: &Sender<String>,
        req: RpcRequest,
    ) -> String {
        let id = req.id;
        let p = &req.params;

        match req.method.as_str() {
            "tab.create" => {
                let requested = p
                    .get("tabId")
                    .and_then(|v| v.as_str())
                    .unwrap_or("")
                    .to_string();
                let tab_id = if requested.is_empty() {
                    let n = *next_tab_num;
                    *next_tab_num += 1;
                    format!("servo-tab-{n}")
                } else {
                    requested
                };
                let width = p.get("width").and_then(|v| v.as_u64()).unwrap_or(1280).clamp(320, 2560) as u32;
                let height = p.get("height").and_then(|v| v.as_u64()).unwrap_or(800).clamp(240, 1600) as u32;

                let rc = match SoftwareRenderingContext::new(PhysicalSize { width, height }) {
                    Ok(c) => Rc::new(c),
                    Err(e) => return err_resp(id, -32000, format!("create rendering context: {e:?}")),
                };
                let _ = rc.make_current();
                let delegate = Rc::new(TabDelegate::new(tab_id.clone(), notif_tx.clone()));
                let webview = WebViewBuilder::new(servo, rc.clone())
                    .delegate(delegate.clone())
                    .build();
                webview.show();
                webview.set_focused(true);
                // Spin until the initial pipeline commits about:blank so subsequent webview.load() calls succeed.
                let init_start = Instant::now();
                while init_start.elapsed() < Duration::from_secs(3) {
                    servo.spin_event_loop();
                    if delegate.url_changed.get()
                        && matches!(webview.load_status(), LoadStatus::Complete | LoadStatus::Stopped)
                    {
                        break;
                    }
                    thread::sleep(Duration::from_millis(2));
                }
                delegate.url_changed.set(false);

                tabs.insert(
                    tab_id.clone(),
                    TabEntry {
                        webview,
                        rc,
                        delegate,
                        width,
                        height,
                        last_jpeg: Vec::new(),
                        last_jpeg_seq: 0,
                        last_jpeg_quality: 75,
                        last_png: Vec::new(),
                        last_png_seq: 0,
                        mouse_x: 0.0,
                        mouse_y: 0.0,
                    },
                );
                ok_resp(id, json!({ "id": tab_id, "context": tab_id }))
            }

            "tab.close" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                tabs.remove(tab_id);
                servo.spin_event_loop();
                ok_resp(id, Value::Null)
            }

            "tab.resize" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let Some(tab) = tabs.get_mut(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };
                let width = p.get("width").and_then(|v| v.as_u64()).unwrap_or(tab.width as u64).clamp(320, 2560) as u32;
                let height = p.get("height").and_then(|v| v.as_u64()).unwrap_or(tab.height as u64).clamp(240, 1600) as u32;
                if width != tab.width || height != tab.height {
                    tab.width = width;
                    tab.height = height;
                    tab.webview.resize(PhysicalSize { width, height });
                    tab.delegate.frame_dirty.set(true);
                    tab.delegate.frame_seq.set(tab.delegate.frame_seq.get().wrapping_add(1));
                    tab.last_jpeg_seq = 0;
                    tab.last_png_seq = 0;
                    servo.spin_event_loop();
                }
                ok_resp(id, Value::Null)
            }

            "tab.navigate" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let action = p.get("action").and_then(|v| v.as_str()).unwrap_or("goto");
                let raw_url = p.get("url").and_then(|v| v.as_str()).unwrap_or("");
                let wait = p.get("waitUntil").and_then(|v| v.as_str()).unwrap_or("domcontentloaded");
                let Some(tab) = tabs.get_mut(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };

                let expect_non_blank = action == "goto" && !raw_url.is_empty() && raw_url != "about:blank";
                let prev_url = tab
                    .webview
                    .url()
                    .map(|u| u.to_string())
                    .unwrap_or_default();
                let mut saw_started_or_url_change = false;
                tab.delegate.load_status.set(LoadStatus::Started);
                match action {
                    "back" => {
                        if tab.webview.can_go_back() {
                            tab.webview.go_back(1);
                        }
                    }
                    "forward" => {
                        if tab.webview.can_go_forward() {
                            tab.webview.go_forward(1);
                        }
                    }
                    "reload" => {
                        tab.webview.reload();
                    }
                    _ => {
                        let parsed = match Url::parse(raw_url) {
                            Ok(u) => u,
                            Err(e) => return err_resp(id, -32602, format!("invalid url: {e}")),
                        };
                        tab.webview.load(parsed);
                    }
                }

                let max_wait = match wait {
                    "commit" => Duration::from_secs(2),
                    "networkidle" => Duration::from_secs(12),
                    _ => Duration::from_secs(8),
                };
                let start = Instant::now();
                while start.elapsed() < max_wait {
                    servo.spin_event_loop();
                    let cur = tab
                        .webview
                        .url()
                        .map(|u| u.to_string())
                        .unwrap_or_else(|| tab.delegate.url.borrow().clone());
                    let st = tab.webview.load_status();
                    if cur != prev_url && !cur.is_empty() && cur != "about:blank" {
                        saw_started_or_url_change = true;
                    }
                    if st == LoadStatus::Started || st == LoadStatus::HeadParsed {
                        if !expect_non_blank || (cur != "about:blank" && !cur.is_empty()) {
                            saw_started_or_url_change = true;
                        }
                    }
                    if expect_non_blank && (cur.is_empty() || cur == "about:blank") {
                        thread::sleep(Duration::from_millis(5));
                        continue;
                    }
                    if wait == "commit"
                        && saw_started_or_url_change
                        && (st == LoadStatus::HeadParsed || st == LoadStatus::Complete)
                    {
                        break;
                    }
                    if saw_started_or_url_change
                        && (st == LoadStatus::Complete || st == LoadStatus::Stopped)
                    {
                        break;
                    }
                    // For reload/same-URL goto after brief settle, accept Complete.
                    if (!expect_non_blank || cur == raw_url)
                        && start.elapsed() > Duration::from_millis(120)
                        && st == LoadStatus::Complete
                    {
                        break;
                    }
                    thread::sleep(Duration::from_millis(5));
                }
                // Let WebRender flush the first painted frame for the loaded document.
                for _ in 0..5 {
                    servo.spin_event_loop();
                    thread::sleep(Duration::from_millis(4));
                }
                tab.webview.paint();
                tab.delegate.frame_dirty.set(true);
                tab.delegate.frame_seq.set(tab.delegate.frame_seq.get().wrapping_add(1));

                let cur_url = tab
                    .webview
                    .url()
                    .map(|u| u.to_string())
                    .unwrap_or_else(|| tab.delegate.url.borrow().clone());
                let title = tab
                    .webview
                    .page_title()
                    .unwrap_or_else(|| tab.delegate.title.borrow().clone());
                let origin = origin_of(&cur_url);
                ok_resp(
                    id,
                    json!({
                        "url": cur_url,
                        "origin": origin,
                        "title": title,
                        "status": 200,
                    }),
                )
            }

            "tab.committedState" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let Some(tab) = tabs.get(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };
                let cur_url = tab
                    .webview
                    .url()
                    .map(|u| u.to_string())
                    .unwrap_or_else(|| tab.delegate.url.borrow().clone());
                let title = tab
                    .webview
                    .page_title()
                    .unwrap_or_else(|| tab.delegate.title.borrow().clone());
                let origin = origin_of(&cur_url);
                ok_resp(
                    id,
                    json!({
                        "topUrl": cur_url,
                        "topOrigin": origin,
                        "targetFrameOrigin": origin,
                        "title": title,
                        "opaque": origin.is_empty(),
                    }),
                )
            }

            "tab.captureDOMAndAX" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let Some(tab) = tabs.get(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };
                let _ = eval_js_sync(servo, &tab.webview, DOM_INIT_JS, Duration::from_secs(3));
                match eval_js_sync(servo, &tab.webview, CAPTURE_DOM_JS, Duration::from_secs(6)) {
                    Ok(JSValue::String(s)) => {
                        if let Ok(mut parsed) = serde_json::from_str::<Value>(&s) {
                            // Override URL/origin with engine-authoritative WebView state.
                            if let Some(u) = tab.webview.url() {
                                let us = u.to_string();
                                let orig = origin_of(&us);
                                if let Some(obj) = parsed.as_object_mut() {
                                    obj.insert("url".to_string(), Value::String(us));
                                    obj.insert("origin".to_string(), Value::String(orig));
                                }
                            }
                            ok_resp(id, parsed)
                        } else {
                            err_resp(id, -32000, "failed to parse DOM snapshot JSON")
                        }
                    }
                    Ok(_) => err_resp(id, -32000, "unexpected non-string DOM snapshot result"),
                    Err(e) => err_resp(id, -32000, format!("captureDOMAndAX failed: {e}")),
                }
            }

            "tab.dispatchInput" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let Some(tab) = tabs.get_mut(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };
                let ev = p.get("event").cloned().unwrap_or(Value::Null);
                let kind = ev.get("kind").and_then(|v| v.as_str()).unwrap_or("");
                let x = ev.get("x").and_then(|v| v.as_f64()).unwrap_or(tab.mouse_x as f64) as f32;
                let y = ev.get("y").and_then(|v| v.as_f64()).unwrap_or(tab.mouse_y as f64) as f32;
                let btn = map_button(ev.get("button").and_then(|v| v.as_str()).unwrap_or("left"));
                let mods: Vec<String> = ev
                    .get("modifiers")
                    .and_then(|v| v.as_array())
                    .map(|a| a.iter().filter_map(|x| x.as_str().map(str::to_string)).collect())
                    .unwrap_or_default();
                let mod_flags = map_modifiers(&mods);

                match kind {
                    "focus" => {
                        let node_id = ev.get("nodeId").and_then(|v| v.as_u64()).unwrap_or(0);
                        if node_id > 0 {
                            let js = format!(
                                "(() => {{ const el = globalThis.__apexNodes && globalThis.__apexNodes.get({node_id}); if (el) {{ el.scrollIntoView({{block:'center',inline:'center'}}); el.focus(); }} }})()"
                            );
                            let _ = eval_js_sync(servo, &tab.webview, &js, Duration::from_secs(2));
                        }
                    }
                    "clear" => {
                        let node_id = ev.get("nodeId").and_then(|v| v.as_u64()).unwrap_or(0);
                        if node_id > 0 {
                            let _ = eval_js_sync(servo, &tab.webview, DOM_INIT_JS, Duration::from_secs(2));
                            let js = format!(
                                "(() => {{ const g=globalThis; const el = g.__apexNodes && g.__apexNodes.get({node_id}); if (el && 'value' in el) {{ const d = el instanceof HTMLTextAreaElement ? g.__apexAreaValDesc : g.__apexInputValDesc; if (d && d.set) d.set.call(el, ''); else el.value = ''; el.dispatchEvent(new Event('input',{{bubbles:true}})); el.dispatchEvent(new Event('change',{{bubbles:true}})); }} }})()"
                            );
                            let _ = eval_js_sync(servo, &tab.webview, &js, Duration::from_secs(2));
                        }
                    }
                    "move" => {
                        tab.mouse_x = x;
                        tab.mouse_y = y;
                        tab.webview.notify_input_event(InputEvent::MouseMove(MouseMoveEvent::new(
                            DevicePoint::new(x, y).into(),
                        )));
                    }
                    "down" => {
                        tab.mouse_x = x;
                        tab.mouse_y = y;
                        tab.webview.set_focused(true);
                        tab.webview.notify_input_event(InputEvent::MouseMove(MouseMoveEvent::new(
                            DevicePoint::new(x, y).into(),
                        )));
                        tab.webview.notify_input_event(InputEvent::MouseButton(MouseButtonEvent::new(
                            MouseButtonAction::Down,
                            btn,
                            DevicePoint::new(x, y).into(),
                        )));
                    }
                    "up" => {
                        tab.mouse_x = x;
                        tab.mouse_y = y;
                        tab.webview.notify_input_event(InputEvent::MouseButton(MouseButtonEvent::new(
                            MouseButtonAction::Up,
                            btn,
                            DevicePoint::new(x, y).into(),
                        )));
                    }
                    "click" => {
                        tab.mouse_x = x;
                        tab.mouse_y = y;
                        let count = ev.get("clickCount").and_then(|v| v.as_u64()).unwrap_or(1).max(1);
                        tab.webview.set_focused(true);
                        tab.webview.notify_input_event(InputEvent::MouseMove(MouseMoveEvent::new(
                            DevicePoint::new(x, y).into(),
                        )));
                        let mut last_id = None;
                        for _ in 0..count {
                            tab.webview.notify_input_event(InputEvent::MouseButton(
                                MouseButtonEvent::new(
                                    MouseButtonAction::Down,
                                    btn,
                                    DevicePoint::new(x, y).into(),
                                ),
                            ));
                            last_id = Some(tab.webview.notify_input_event(InputEvent::MouseButton(
                                MouseButtonEvent::new(
                                    MouseButtonAction::Up,
                                    btn,
                                    DevicePoint::new(x, y).into(),
                                ),
                            )));
                        }
                        if let Some(target_id) = last_id {
                            let start = Instant::now();
                            while start.elapsed() < Duration::from_millis(250) {
                                servo.spin_event_loop();
                                if tab.delegate.last_input_handled.get() == Some(target_id) {
                                    break;
                                }
                                thread::sleep(Duration::from_millis(1));
                            }
                        }
                    }
                    "wheel" => {
                        let dx = ev.get("deltaX").and_then(|v| v.as_f64()).unwrap_or(0.0);
                        let dy = ev.get("deltaY").and_then(|v| v.as_f64()).unwrap_or(0.0);
                        tab.webview.notify_input_event(InputEvent::Wheel(WheelEvent::new(
                            WheelDelta {
                                x: -dx,
                                y: -dy,
                                z: 0.0,
                                mode: WheelMode::DeltaPixel,
                            },
                            DevicePoint::new(x, y).into(),
                            mod_flags,
                        )));
                    }
                    "key" => {
                        let k = ev.get("key").and_then(|v| v.as_str()).unwrap_or("");
                        if !k.is_empty() {
                            let mapped = map_key_name(k);
                            tab.webview.notify_input_event(InputEvent::Keyboard(
                                KeyboardEvent::from_state_and_key(KeyState::Down, mapped.clone()),
                            ));
                            let target_id = tab.webview.notify_input_event(InputEvent::Keyboard(
                                KeyboardEvent::from_state_and_key(KeyState::Up, mapped),
                            ));
                            let start = Instant::now();
                            while start.elapsed() < Duration::from_millis(250) {
                                servo.spin_event_loop();
                                if tab.delegate.last_input_handled.get() == Some(target_id) {
                                    break;
                                }
                                thread::sleep(Duration::from_millis(1));
                            }
                        }
                    }
                    "type" => {
                        let text = ev.get("text").and_then(|v| v.as_str()).unwrap_or("");
                        let mut last_id = None;
                        for ch in text.chars() {
                            let k = Key::Character(ch.to_string());
                            tab.webview.notify_input_event(InputEvent::Keyboard(
                                KeyboardEvent::from_state_and_key(KeyState::Down, k.clone()),
                            ));
                            last_id = Some(tab.webview.notify_input_event(InputEvent::Keyboard(
                                KeyboardEvent::from_state_and_key(KeyState::Up, k),
                            )));
                        }
                        if let Some(target_id) = last_id {
                            let start = Instant::now();
                            while start.elapsed() < Duration::from_millis(500) {
                                servo.spin_event_loop();
                                if tab.delegate.last_input_handled.get() == Some(target_id) {
                                    break;
                                }
                                thread::sleep(Duration::from_millis(1));
                            }
                        }
                    }
                    _ => {}
                }
                servo.spin_event_loop();
                ok_resp(id, Value::Null)
            }

            "tab.fillSecretField" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let node_id = p.get("backendNodeId").and_then(|v| v.as_u64()).unwrap_or(0);
                let secret = p.get("secret").and_then(|v| v.as_str()).unwrap_or("");
                let submit = p.get("submit").and_then(|v| v.as_bool()).unwrap_or(false);
                let Some(tab) = tabs.get(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };
                let _ = eval_js_sync(servo, &tab.webview, DOM_INIT_JS, Duration::from_secs(3));
                let secret_json = serde_json::to_string(secret).unwrap_or_else(|_| "\"\"".to_string());
                let js = format!(
                    r#"(() => {{
                        const g = globalThis;
                        const el = g.__apexNodes && g.__apexNodes.get({node_id});
                        if (!el) return 'ERR_NODE_NOT_FOUND';
                        g.__apexTainted.add(el);
                        el.focus();
                        const d = el instanceof HTMLTextAreaElement ? g.__apexAreaValDesc : g.__apexInputValDesc;
                        if (d && d.set) d.set.call(el, {secret_json});
                        else el.value = {secret_json};
                        el.dispatchEvent(new Event('input', {{ bubbles: true }}));
                        el.dispatchEvent(new Event('change', {{ bubbles: true }}));
                        if ({submit}) {{
                            if (el.form && typeof el.form.requestSubmit === 'function') el.form.requestSubmit();
                            else if (el.form) el.form.submit();
                        }}
                        return 'OK';
                    }})()"#
                );
                match eval_js_sync(servo, &tab.webview, &js, Duration::from_secs(4)) {
                    Ok(JSValue::String(ref s)) if s == "OK" => ok_resp(id, Value::Null),
                    Ok(JSValue::String(s)) => err_resp(id, -32002, s),
                    Ok(_) => ok_resp(id, Value::Null),
                    Err(e) => err_resp(id, -32000, format!("fillSecretField failed: {e}")),
                }
            }

            "tab.evalJS" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let expr = p.get("expression").and_then(|v| v.as_str()).unwrap_or("");
                let isolated = p.get("isolatedWorld").and_then(|v| v.as_bool()).unwrap_or(true);
                let Some(tab) = tabs.get(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };
                let _ = eval_js_sync(servo, &tab.webview, DOM_INIT_JS, Duration::from_secs(2));
                match eval_js_sync(servo, &tab.webview, expr, Duration::from_secs(8)) {
                    Ok(val) => {
                        let (jv, ty) = js_value_to_json(&val);
                        ok_resp(
                            id,
                            json!({
                                "value": jv,
                                "type": ty,
                                "isolatedWorld": isolated,
                            }),
                        )
                    }
                    Err(e) => ok_resp(
                        id,
                        json!({
                            "value": Value::Null,
                            "type": "error",
                            "exception": e,
                            "isolatedWorld": isolated,
                        }),
                    ),
                }
            }

            "tab.readFrame" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let format = p.get("format").and_then(|v| v.as_str()).unwrap_or("png");
                let quality = p.get("quality").and_then(|v| v.as_u64()).unwrap_or(75).clamp(30, 95) as u8;
                let last_seq = p.get("lastSeq").and_then(|v| v.as_u64()).unwrap_or(0);
                let include_rects = p.get("includeRects").and_then(|v| v.as_bool()).unwrap_or(format == "png");

                let Some(tab) = tabs.get_mut(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };

                servo.spin_event_loop();
                let cur_seq = tab.delegate.frame_seq.get().max(1);

                // Fast zero-work short-circuit for live viewport streaming when no WebRender frame changed!
                if format == "jpeg" && last_seq > 0 && last_seq == cur_seq && !tab.delegate.frame_dirty.get() {
                    return ok_resp(
                        id,
                        json!({
                            "unchanged": true,
                            "format": "jpeg",
                            "width": tab.width,
                            "height": tab.height,
                            "dpr": 1.0,
                            "seq": cur_seq,
                        }),
                    );
                }

                let mut sensitive_rects = Value::Array(Vec::new());
                if include_rects {
                    if let Ok(JSValue::String(s)) =
                        eval_js_sync(servo, &tab.webview, SENSITIVE_RECTS_JS, Duration::from_secs(2))
                    {
                        if let Ok(v) = serde_json::from_str::<Value>(&s) {
                            sensitive_rects = v;
                        }
                    }
                }

                if format == "jpeg" {
                    if tab.last_jpeg_seq != cur_seq
                        || tab.last_jpeg_quality != quality
                        || tab.last_jpeg.is_empty()
                        || tab.delegate.frame_dirty.get()
                    {
                        let img = match tab.capture_rgba() {
                            Some(i) => i,
                            None => RgbaImage::from_pixel(
                                tab.width,
                                tab.height,
                                image::Rgba([17, 19, 24, 255]),
                            ),
                        };
                        match encode_jpeg(&img, quality) {
                            Ok(bytes) => {
                                tab.last_jpeg = bytes;
                                tab.last_jpeg_seq = cur_seq;
                                tab.last_jpeg_quality = quality;
                                tab.delegate.frame_dirty.set(false);
                            }
                            Err(e) => return err_resp(id, -32000, format!("encode jpeg: {e}")),
                        }
                    }
                    let b64 = base64::engine::general_purpose::STANDARD.encode(&tab.last_jpeg);
                    return ok_resp(
                        id,
                        json!({
                            "format": "jpeg",
                            "jpegBase64": b64,
                            "width": tab.width,
                            "height": tab.height,
                            "dpr": 1.0,
                            "seq": cur_seq,
                            "sensitiveRects": sensitive_rects,
                        }),
                    );
                }

                // Lossless PNG path (agent browser_screenshot & fallback)
                if tab.last_png_seq != cur_seq || tab.last_png.is_empty() || tab.delegate.frame_dirty.get() {
                    let img = match tab.capture_rgba() {
                        Some(i) => i,
                        None => RgbaImage::from_pixel(
                            tab.width,
                            tab.height,
                            image::Rgba([17, 19, 24, 255]),
                        ),
                    };
                    match encode_png(&img) {
                        Ok(bytes) => {
                            tab.last_png = bytes;
                            tab.last_png_seq = cur_seq;
                            tab.delegate.frame_dirty.set(false);
                        }
                        Err(e) => return err_resp(id, -32000, format!("encode png: {e}")),
                    }
                }
                let b64 = base64::engine::general_purpose::STANDARD.encode(&tab.last_png);
                ok_resp(
                    id,
                    json!({
                        "format": "png",
                        "pngBase64": b64,
                        "width": tab.width,
                        "height": tab.height,
                        "dpr": 1.0,
                        "seq": cur_seq,
                        "sensitiveRects": sensitive_rects,
                    }),
                )
            }

            "tab.configureNetwork" => {
                let tab_id = p.get("tabId").and_then(|v| v.as_str()).unwrap_or("");
                let Some(tab) = tabs.get(tab_id) else {
                    return err_resp(id, -32001, format!("tab not found: {tab_id}"));
                };
                if let Some(rules) = p.get("rules") {
                    let pats: Vec<String> = rules
                        .get("blockPatterns")
                        .and_then(|v| v.as_array())
                        .map(|a| a.iter().filter_map(|x| x.as_str().map(str::to_string)).collect())
                        .unwrap_or_default();
                    tab.delegate.policy.borrow_mut().block_patterns = pats;
                }
                ok_resp(id, Value::Null)
            }

            "tab.setNativeWindowVisible" => ok_resp(id, Value::Null),

            other => err_resp(id, -32601, format!("method not found: {other}")),
        }
    }
}

// ============================================================================
// ZERO-DEPENDENCY SKELETON (default build without --features servo-engine)
// ============================================================================

#[cfg(not(feature = "servo-engine"))]
mod skeleton {
    use super::*;

    fn extract_json_u64(json: &str, key: &str) -> Option<u64> {
        let needle = format!("\"{key}\":");
        let idx = json.find(&needle)?;
        let rest = json[idx + needle.len()..].trim_start();
        let end = rest
            .find(|c: char| !c.is_ascii_digit())
            .unwrap_or(rest.len());
        if end == 0 {
            return None;
        }
        rest[..end].parse::<u64>().ok()
    }

    fn extract_json_str<'a>(json: &'a str, key: &str) -> Option<&'a str> {
        let needle = format!("\"{key}\":\"");
        let idx = json.find(&needle)?;
        let rest = &json[idx + needle.len()..];
        let end = rest.find('"')?;
        Some(&rest[..end])
    }

    fn handle_rpc(msg: &str) -> String {
        let id = extract_json_u64(msg, "id").unwrap_or(0);
        let method = extract_json_str(msg, "method").unwrap_or("");

        match method {
            "tab.create" => format!(
                r#"{{"jsonrpc":"2.0","id":{id},"result":{{"id":"servo-tab-1","context":"servo-tab-1"}}}}"#
            ),
            "tab.close"
            | "tab.resize"
            | "tab.dispatchInput"
            | "tab.fillSecretField"
            | "tab.setNativeWindowVisible"
            | "tab.configureNetwork" => {
                format!(r#"{{"jsonrpc":"2.0","id":{id},"result":null}}"#)
            }
            "tab.committedState" => format!(
                r#"{{"jsonrpc":"2.0","id":{id},"result":{{"topUrl":"about:blank","topOrigin":"","targetFrameOrigin":"","title":"","opaque":true}}}}"#
            ),
            "tab.navigate" => format!(
                r#"{{"jsonrpc":"2.0","id":{id},"result":{{"url":"about:blank","origin":"","title":"Servo Skeleton","status":200}}}}"#
            ),
            "tab.captureDOMAndAX" => format!(
                r#"{{"jsonrpc":"2.0","id":{id},"result":{{"url":"about:blank","origin":"","title":"Servo Skeleton","nodes":[]}}}}"#
            ),
            "tab.evalJS" => format!(
                r#"{{"jsonrpc":"2.0","id":{id},"result":{{"value":null,"type":"null","isolatedWorld":true}}}}"#
            ),
            "tab.readFrame" => format!(
                r#"{{"jsonrpc":"2.0","id":{id},"result":{{"pngBase64":"","width":1280,"height":800,"dpr":1,"seq":1,"sensitiveRects":[]}}}}"#
            ),
            _ => format!(
                r#"{{"jsonrpc":"2.0","id":{id},"error":{{"code":-32601,"message":"method not found: {method}"}}}}"#
            ),
        }
    }

    pub fn run(socket_path: String, lifeline_fd: Option<i32>, profile: String) -> io::Result<()> {
        let shutdown = Arc::new(AtomicBool::new(false));
        if let Some(fd) = lifeline_fd {
            spawn_lifeline_watcher(fd, Arc::clone(&shutdown));
        }

        let _ = fs::remove_file(&socket_path);
        let listener = UnixListener::bind(&socket_path)?;
        fs::set_permissions(&socket_path, fs::Permissions::from_mode(0o600))?;
        eprintln!("apex-servo-worker (skeleton) listening on {socket_path} (profile={profile})");

        for incoming in listener.incoming() {
            if shutdown.load(Ordering::SeqCst) {
                break;
            }
            let mut stream = match incoming {
                Ok(s) => s,
                Err(_) => continue,
            };
            while let Some(frame) = read_frame(&mut stream)? {
                let text = String::from_utf8_lossy(&frame);
                let reply = handle_rpc(&text);
                write_frame(&mut stream, reply.as_bytes())?;
            }
        }

        let _ = fs::remove_file(&socket_path);
        Ok(())
    }
}

fn main() -> io::Result<()> {
    let (socket_path, lifeline_fd, profile) = parse_args();
    if socket_path.is_empty() {
        eprintln!("apex-servo-worker: --socket <path> is required");
        std::process::exit(2);
    }

    #[cfg(feature = "servo-engine")]
    {
        engine::run(socket_path, lifeline_fd, profile)
    }
    #[cfg(not(feature = "servo-engine"))]
    {
        skeleton::run(socket_path, lifeline_fd, profile)
    }
}
