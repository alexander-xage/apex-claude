//! `apex-servo-worker` — Out-of-process Mozilla-lineage engine worker skeleton.
//!
//! Speaks length-prefixed (`u32` big-endian) JSON-RPC 2.0 over a `0600` Unix Domain Socket
//! matching `app/internal/browser/servo_driver.go`.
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

fn main() -> io::Result<()> {
    let (socket_path, lifeline_fd, profile) = parse_args();
    if socket_path.is_empty() {
        eprintln!("apex-servo-worker: --socket <path> is required");
        std::process::exit(2);
    }

    let shutdown = Arc::new(AtomicBool::new(false));
    if let Some(fd) = lifeline_fd {
        spawn_lifeline_watcher(fd, Arc::clone(&shutdown));
    }

    let _ = fs::remove_file(&socket_path);
    let listener = UnixListener::bind(&socket_path)?;
    fs::set_permissions(&socket_path, fs::Permissions::from_mode(0o600))?;
    eprintln!("apex-servo-worker listening on {socket_path} (profile={profile})");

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
