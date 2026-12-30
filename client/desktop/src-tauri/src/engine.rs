use serde_json::{json, Value};
use std::{
    collections::HashMap,
    io::{BufRead, BufReader, Read, Write},
    net::TcpListener,
    process::{Child, ChildStdin, Command, Stdio},
    sync::{
        atomic::{AtomicBool, AtomicU64, Ordering},
        Arc, Mutex,
    },
    time::Duration,
};
use tauri::{AppHandle, Emitter};
use tokio::sync::oneshot;

type Reply = oneshot::Sender<Result<Value, String>>;

// Protect the transition between the last check and installer handoff.
// Request admission checks this flag under the same pending-request lock.
fn with_idle_helper(
    pending: &Mutex<HashMap<String, Reply>>,
    installing: &AtomicBool,
    install: impl FnOnce() -> Result<(), String>,
) -> Result<(), String> {
    {
        let pending = pending.lock().unwrap();
        if !pending.is_empty() || installing.swap(true, Ordering::SeqCst) {
            return Err("请等待当前操作完成，再更新接上AI。".into());
        }
    }
    let result = install();
    installing.store(false, Ordering::SeqCst);
    result
}

fn encode_request(request: Value) -> Result<Vec<u8>, String> {
    let mut frame = serde_json::to_vec(&request).map_err(|_| "请求无效")?;
    if frame.len() > 256 * 1024 {
        return Err("请求过大（上限 256 KiB），请缩减内容。".into());
    }
    frame.push(b'\n');
    Ok(frame)
}

pub struct Engine {
    app: AppHandle,
    cache: Mutex<Value>,
    input: Mutex<Option<ChildStdin>>,
    child: Mutex<Option<Child>>,
    pending: Mutex<HashMap<String, Reply>>,
    sequence: AtomicU64,
    revision: AtomicU64,
    generation: Mutex<u64>,
    exiting: AtomicBool,
    installing: AtomicBool,
    alive: AtomicBool,
    ready: AtomicBool,
}

impl Engine {
    pub fn new(app: AppHandle) -> Arc<Self> {
        Arc::new(Self {
            app,
            cache: Mutex::new(
                json!({"os":std::env::consts::OS,"view":{"screen":"home"}, "statuses":[], "version":env!("JIESHANGAI_COMPILED_VERSION"), "authorized":false, "support":false, "engineReady":false}),
            ),
            input: Mutex::new(None),
            child: Mutex::new(None),
            pending: Mutex::new(HashMap::new()),
            sequence: AtomicU64::new(1),
            revision: AtomicU64::new(1),
            generation: Mutex::new(0),
            exiting: AtomicBool::new(false),
            installing: AtomicBool::new(false),
            alive: AtomicBool::new(false),
            ready: AtomicBool::new(false),
        })
    }

    pub fn state(&self) -> Value {
        self.cache.lock().unwrap().clone()
    }

    fn fail(&self, message: &str) {
        self.ready.store(false, Ordering::SeqCst);
        let mut cache = self.cache.lock().unwrap();
        cache["revision"] = json!(self.revision.fetch_add(1, Ordering::SeqCst));
        cache["engineReady"] = json!(false);
        cache["engineError"] = json!(message);
        let _ = self.app.emit("desktop_progress", cache.clone());
        drop(cache);
        for (_, reply) in self.pending.lock().unwrap().drain() {
            let _ = reply.send(Err(message.to_string()));
        }
    }

    pub fn start(self: &Arc<Self>) {
        // The web page's presence hint only. Without the port (an old client or any
        // other program) deep links and every local feature still work.
        if let Some(listener) = bind_probe("127.0.0.1:47391") {
            self.start_probe(listener);
        }
        self.start_helper();
    }

    pub(crate) fn start_helper(self: &Arc<Self>) {
        let generation = self.generation.lock().unwrap();
        if self.exiting.load(Ordering::SeqCst) || self.alive.load(Ordering::SeqCst) {
            return;
        }
        let current = *generation;
        let name = if cfg!(windows) {
            "jieshangai-engine.exe"
        } else {
            "jieshangai-engine"
        };
        let packaged = match std::env::current_exe()
            .ok()
            .and_then(|p| p.parent().map(|dir| dir.join(name)))
        {
            Some(path) => path,
            None => {
                self.fail("找不到客户端服务，请重新安装接上AI。");
                return;
            }
        };
        let binary = if packaged.is_file() {
            packaged
        } else if cfg!(debug_assertions) {
            let suffix = if cfg!(windows) { ".exe" } else { "" };
            std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("binaries")
                .join(format!(
                    "jieshangai-engine-{}{}",
                    env!("JIESHANGAI_TARGET"),
                    suffix
                ))
        } else {
            packaged
        };
        let mut command = Command::new(binary);
        command
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null());
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            command.creation_flags(0x08000000);
        }
        let mut child = match command.spawn() {
            Ok(child) => child,
            Err(_) => {
                self.fail("客户端服务没能启动，请重新安装或联系客服。");
                return;
            }
        };
        let stdout = child.stdout.take().unwrap();
        *self.input.lock().unwrap() = child.stdin.take();
        *self.child.lock().unwrap() = Some(child);
        self.alive.store(true, Ordering::SeqCst);
        let engine = Arc::clone(self);
        std::thread::spawn(move || {
            let mut reader = BufReader::new(stdout);
            loop {
                // Bound a protocol frame before allocating; never forward raw output.
                let mut bytes = Vec::new();
                let read = reader
                    .by_ref()
                    .take(512 * 1024)
                    .read_until(b'\n', &mut bytes);
                if !matches!(read, Ok(n) if n > 0) || bytes.last() != Some(&b'\n') {
                    break;
                }
                let reply: Value = match serde_json::from_slice(&bytes) {
                    Ok(value) => value,
                    Err(_) => break,
                };
                // A late reply or EOF from a stopped helper must not invalidate
                // its replacement after an installer failed to start.
                let generation = engine.generation.lock().unwrap();
                if *generation != current {
                    return;
                }
                if let Some(state) = reply.get("state").filter(|s| s.is_object()) {
                    let mut state = state.clone();
                    state["revision"] = json!(engine.revision.fetch_add(1, Ordering::SeqCst));
                    state["engineReady"] = json!(true);
                    *engine.cache.lock().unwrap() = state.clone();
                    engine.ready.store(true, Ordering::SeqCst);
                    let _ = engine.app.emit("desktop_progress", state);
                }
                if let Some(id) = reply.get("id").and_then(Value::as_str) {
                    if let Some(sender) = engine.pending.lock().unwrap().remove(id) {
                        let error = reply.get("error").and_then(Value::as_str).unwrap_or("");
                        let result = if !error.is_empty() {
                            Err(error.to_string())
                        } else if let Some(detail) =
                            reply.get("mcpDetail").filter(|d| d.is_object())
                        {
                            Ok(detail.clone())
                        } else {
                            Ok(engine.state())
                        };
                        let _ = sender.send(result);
                    }
                }
            }
            let generation = engine.generation.lock().unwrap();
            if *generation != current {
                return;
            }
            engine.alive.store(false, Ordering::SeqCst);
            engine.fail("客户端服务已停止。请在菜单栏（Windows 在右下角托盘）选择「完全退出接上AI」，再重新打开；未完成的操作不会自动重试。");
        });
    }

    fn start_probe(self: &Arc<Self>, listener: TcpListener) {
        let engine = Arc::clone(self);
        let _ = listener.set_nonblocking(true);
        std::thread::spawn(move || {
            while !engine.exiting.load(Ordering::SeqCst) {
                if let Ok((mut stream, _)) = listener.accept() {
                    let _ = stream.set_read_timeout(Some(Duration::from_secs(1)));
                    let _ = stream.set_write_timeout(Some(Duration::from_secs(1)));
                    let mut buf = [0; 4096];
                    if let Ok(n) = stream.read(&mut buf) {
                        let request = String::from_utf8_lossy(&buf[..n]);
                        let (status, cors) = probe_response(
                            &request,
                            env!("JIESHANGAI_COMPILED_ORIGIN"),
                            engine.ready.load(Ordering::SeqCst),
                        );
                        let _ = write!(stream,"HTTP/1.1 {status}\r\n{cors}Cache-Control: no-store\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
                    }
                } else {
                    std::thread::sleep(Duration::from_millis(40));
                }
            }
        });
    }

    pub async fn request(&self, mut request: Value) -> Result<Value, String> {
        if !self.alive.load(Ordering::SeqCst) {
            return Err("客户端服务不可用，请关闭后重新打开。".into());
        }
        let id = self.sequence.fetch_add(1, Ordering::Relaxed).to_string();
        request["id"] = json!(id);
        let (sender, receiver) = oneshot::channel();
        let frame = encode_request(request)?;
        {
            let mut pending = self.pending.lock().unwrap();
            if self.installing.load(Ordering::SeqCst) || !self.alive.load(Ordering::SeqCst) {
                return Err("客户端正在切换，请稍后重试。".into());
            }
            pending.insert(id.clone(), sender);
        }
        let written = self
            .input
            .lock()
            .unwrap()
            .as_mut()
            .map(|input| input.write_all(&frame));
        if !matches!(written, Some(Ok(()))) {
            self.pending.lock().unwrap().remove(&id);
            return Err("客户端服务不可用，请关闭后重新打开。".into());
        }
        match tokio::time::timeout(Duration::from_secs(12 * 60), receiver).await {
            Ok(Ok(result)) => result,
            _ => {
                self.pending.lock().unwrap().remove(&id);
                Err("操作没有完成，请检查助手状态后再试。".into())
            }
        }
    }

    // Reserve the final install step only. Assistant actions can still run
    // during the download. Never cancel or replay an outstanding request.
    pub(crate) fn install_when_idle(
        &self,
        install: impl FnOnce() -> Result<(), String>,
    ) -> Result<(), String> {
        with_idle_helper(&self.pending, &self.installing, install)
    }

    pub fn stop(&self) {
        self.exiting.store(true, Ordering::SeqCst);
        self.stop_helper();
    }

    pub(crate) fn stop_helper(&self) {
        let mut generation = self.generation.lock().unwrap();
        *generation += 1;
        self.alive.store(false, Ordering::SeqCst);
        self.ready.store(false, Ordering::SeqCst);
        // A blocked write must not keep quit waiting for the child to
        // consume its pipe. The bounded shutdown below also releases it.
        if let Ok(mut input) = self.input.try_lock() {
            input.take();
        }
        for (_, reply) in self.pending.lock().unwrap().drain() {
            let _ = reply.send(Err("客户端服务正在退出。".into()));
        }
        let child = self.child.lock().unwrap().take();
        drop(generation);
        if let Some(mut child) = child {
            // Let the helper cancel and reap its own installer process groups.
            for _ in 0..40 {
                if matches!(child.try_wait(), Ok(Some(_))) {
                    return;
                }
                std::thread::sleep(Duration::from_millis(50));
            }
            let _ = child.kill();
            let _ = child.wait();
        }
    }
}

fn bind_probe(address: &str) -> Option<TcpListener> {
    TcpListener::bind(address).ok()
}

fn probe_response(request: &str, origin: &str, ready: bool) -> (&'static str, String) {
    let first = request.lines().next().unwrap_or("");
    let headers: Vec<_> = request
        .lines()
        .skip(1)
        .filter_map(|line| line.split_once(':'))
        .collect();
    let host = headers
        .iter()
        .find(|(key, _)| key.eq_ignore_ascii_case("host"))
        .map(|(_, value)| value.trim());
    if !matches!(host, Some("127.0.0.1:47391" | "localhost:47391")) {
        return ("403 Forbidden", String::new());
    }
    if !matches!(first, "GET /hello HTTP/1.1" | "OPTIONS /hello HTTP/1.1") {
        return ("404 Not Found", String::new());
    }
    let supplied = headers
        .iter()
        .find(|(key, _)| key.eq_ignore_ascii_case("origin"))
        .map(|(_, value)| value.trim());
    let allowed = supplied.filter(|value| {
        *value == origin
            || (origin == "https://jieshangai.com" && *value == "https://www.jieshangai.com")
    });
    if supplied.is_some() && allowed.is_none() {
        return ("403 Forbidden", String::new());
    }
    let cors = allowed.map(|value| format!("Access-Control-Allow-Origin: {value}\r\nAccess-Control-Allow-Methods: GET, OPTIONS\r\nAccess-Control-Allow-Private-Network: true\r\nVary: Origin\r\n")).unwrap_or_default();
    (
        if ready {
            "204 No Content"
        } else {
            "503 Service Unavailable"
        },
        cors,
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn install_waits_for_requests_and_releases_the_slot_on_failure() {
        let busy = AtomicBool::new(false);
        let pending = Mutex::new(HashMap::new());
        let (tx, _rx) = oneshot::channel();
        pending.lock().unwrap().insert("request".into(), tx);
        assert!(with_idle_helper(&pending, &busy, || panic!("busy")).is_err());
        assert!(!busy.load(Ordering::SeqCst));
        assert!(pending.lock().unwrap().remove("request").is_some());
        let result = with_idle_helper(&pending, &busy, || {
            assert!(busy.load(Ordering::SeqCst));
            assert!(with_idle_helper(&pending, &busy, || panic!("duplicate")).is_err());
            Err("installer failed".into())
        });
        assert_eq!(result.unwrap_err(), "installer failed");
        assert!(!busy.load(Ordering::SeqCst));
        assert!(with_idle_helper(&pending, &busy, || Ok(())).is_ok());
    }

    #[test]
    fn request_limit_counts_json_escaping_before_registration() {
        let at_limit = json!("x".repeat(256 * 1024 - 2));
        let frame = encode_request(at_limit).unwrap();
        assert_eq!(frame.len(), 256 * 1024 + 1);
        assert_eq!(frame.last(), Some(&b'\n'));
        assert!(encode_request(json!("\n".repeat(128 * 1024))).is_err());
    }
    #[test]
    fn occupied_probe_port_is_not_fatal() {
        let held = TcpListener::bind("127.0.0.1:0").unwrap();
        let address = held.local_addr().unwrap().to_string();
        assert!(bind_probe(&address).is_none());
    }

    #[test]
    fn probe_has_no_actions_or_foreign_origins() {
        assert_eq!(
            probe_response(
                "GET /hello HTTP/1.1\r\nHost: 127.0.0.1:47391\r\nOrigin: https://evil.test\r\n",
                "https://jieshangai.com",
                true
            )
            .0,
            "403 Forbidden"
        );
        assert_eq!(
            probe_response(
                "POST /api/act HTTP/1.1\r\nHost: 127.0.0.1:47391\r\n",
                "https://jieshangai.com",
                true
            )
            .0,
            "404 Not Found"
        );
        let good =
            "GET /hello HTTP/1.1\r\nHost: 127.0.0.1:47391\r\nOrigin: https://jieshangai.com\r\n";
        assert_eq!(
            probe_response(good, "https://jieshangai.com", true).0,
            "204 No Content"
        );
        assert_eq!(
            probe_response(good, "https://jieshangai.com", false).0,
            "503 Service Unavailable"
        );
    }
}
