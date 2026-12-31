mod abi;
mod calx;
mod config;
mod process;
mod wire;

use abi::Ctx;
use serde_json::json;
use std::{
    cell::Cell,
    fs, io,
    os::unix::{fs::FileTypeExt, net::UnixStream},
    panic::catch_unwind,
    path::Path,
    sync::{
        Mutex,
        mpsc::{self, Receiver, RecvTimeoutError, SyncSender},
    },
    thread,
    time::{Duration, Instant},
};

const VERSION: &str = env!("CARGO_PKG_VERSION");
const INFO: u32 = 2;
const WARN: u32 = 3;
const HEARTBEAT: Duration = Duration::from_millis(500);

enum Command {
    Resume,
    Idle,
    Stop,
}

struct Worker {
    commands: mpsc::Sender<Command>,
    logs: Receiver<(u32, String)>,
}
static WORKER: Mutex<Option<Worker>> = Mutex::new(None);

fn detach(stopping: bool) {
    let mut slot = WORKER.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(worker) = slot.as_ref() {
        let _ = worker.commands.send(if stopping {
            Command::Stop
        } else {
            Command::Idle
        });
    }
    if stopping {
        slot.take();
    }
}

fn start(ctx: Ctx) {
    let mut slot = WORKER.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(worker) = slot.as_ref()
        && worker.commands.send(Command::Resume).is_ok()
    {
        return;
    }
    let text = ctx.config();
    let (send, commands) = mpsc::channel();
    let (logs, receive) = mpsc::sync_channel(64);
    if thread::Builder::new()
        .name("isthmus-control".into())
        .spawn(move || Supervisor { commands, logs }.run(text))
        .is_err()
    {
        ctx.log(WARN, "Cannot start the Bedrock control thread");
        return;
    }
    *slot = Some(Worker {
        commands: send,
        logs: receive,
    });
}

enum Next {
    Idle,
    Stop,
    Upgrade,
}

#[derive(PartialEq, Debug)]
enum Upgrade {
    Normal,
    Legacy,
    Force,
}

struct Supervisor {
    commands: Receiver<Command>,
    logs: SyncSender<(u32, String)>,
}

fn connect() -> io::Result<UnixStream> {
    if !fs::symlink_metadata(process::SOCKET)?
        .file_type()
        .is_socket()
    {
        return Err(io::ErrorKind::PermissionDenied.into());
    }
    wire::connect()
}

fn retry(delay: Duration) -> Duration {
    (delay * 2).min(Duration::from_secs(30))
}

impl Supervisor {
    fn log(&self, level: u32, line: impl Into<String>) {
        let _ = self.logs.try_send((level, line.into()));
    }

    fn bridge_log(&self, line: String) {
        let level = if line.starts_with("Warning: ") {
            WARN
        } else {
            INFO
        };
        self.log(level, line);
    }

    fn exchange(&self, sock: &UnixStream, data: &[u8]) -> io::Result<wire::Status> {
        // Every reply drains the bridge log, including keepalives during a handoff.
        let mut status = wire::exchange(sock, data)?;
        for line in status.logs.take().into_iter().flatten() {
            self.bridge_log(line);
        }
        Ok(status)
    }

    fn run(&self, mut text: Option<String>) {
        // Only a reload in this same process can retire us. A different process
        // can still lose the handoff, even after its plugin has started.
        let Ok(owner) = fs::File::open("/proc/self") else {
            self.log(WARN, "Cannot open /proc/self for the Bedrock worker");
            return;
        };
        let mut idle = false;
        let mut delay = HEARTBEAT;
        let mut failed = false;
        loop {
            let began = Instant::now();
            if idle {
                if owner.try_lock().is_err() {
                    return;
                }
                let _ = owner.unlock();
            } else if let Err(e) = owner.try_lock_shared() {
                self.log(WARN, format!("Cannot claim the Bedrock worker: {e}"));
            }
            match self.attach(text.take(), failed, idle) {
                Ok(Next::Stop) => return,
                Ok(Next::Upgrade) => {
                    failed = false;
                    delay = HEARTBEAT;
                }
                Ok(Next::Idle) => {
                    idle = true;
                    let _ = owner.unlock();
                    delay = HEARTBEAT;
                }
                Err(e) => {
                    if idle || began.elapsed() >= Duration::from_secs(30) {
                        delay = HEARTBEAT
                    }
                    failed = true;
                    self.log(
                        WARN,
                        format!(
                            "Bedrock bridge unavailable ({e}). Retrying in {} ms",
                            delay.as_millis()
                        ),
                    );
                }
            }
            match self.commands.recv_timeout(delay) {
                Ok(Command::Resume) => {
                    idle = false;
                    delay = HEARTBEAT;
                }
                Ok(Command::Stop) => {
                    if let Ok(sock) = connect()
                        && self.exchange(&sock, wire::HELLO).is_ok()
                    {
                        wire::stop(&sock)
                    }
                    return;
                }
                Ok(Command::Idle) => {
                    idle = true;
                    let _ = owner.unlock();
                    delay = HEARTBEAT;
                }
                Err(RecvTimeoutError::Disconnected) => return,
                Err(RecvTimeoutError::Timeout) => delay = retry(delay),
            }
        }
    }

    fn settings(&self, text: Option<String>) -> io::Result<(config::Settings, String)> {
        process::directory(Path::new(process::DATA)).map_err(|_| {
            io::Error::other("Cannot make plugins/isthmus private. Check its owner and permissions")
        })?;
        let text = text.or_else(config::reread).ok_or_else(|| {
            io::Error::other("Cannot read Bedrock config.toml. Limit it to 16 KiB")
        })?;
        config::Settings::load(&text, |line| self.log(WARN, line)).map_err(io::Error::other)
    }

    fn attach(&self, text: Option<String>, failed: bool, idle: bool) -> io::Result<Next> {
        // A live listener needs neither a writable install directory nor a new image.
        let (sock, peer, mut settings) = match connect() {
            Ok(sock) => {
                let peer = self.exchange(&sock, wire::HELLO)?;
                if idle && peer.keep_settings == Some(true) {
                    // Yield the socket after every beat so a new child can take over.
                    self.exchange(&sock, wire::BEAT)?;
                    return Ok(Next::Idle);
                }
                (sock, peer, self.settings(text))
            }
            Err(e)
                if matches!(
                    e.kind(),
                    io::ErrorKind::ConnectionRefused | io::ErrorKind::NotFound
                ) =>
            {
                let settings = self.settings(text)?;
                let sock = self.launch(failed, &settings.1)?;
                let peer = self.exchange(&sock, wire::HELLO)?;
                (sock, peer, Ok(settings))
            }
            Err(e) => return Err(e),
        };
        let mut delay = HEARTBEAT;
        let (data, upgrade) = loop {
            match settings.and_then(|(settings, secret)| self.encode(settings, secret, &peer)) {
                Ok(data) => break data,
                Err(e) if peer.keep_settings == Some(true) => {
                    self.log(
                        WARN,
                        format!(
                            "{e}. Keeping current Bedrock settings and retrying in {} ms",
                            delay.as_millis()
                        ),
                    );
                    let end = Instant::now() + delay;
                    while Instant::now() < end {
                        if let Some(stop) = self.wait(&sock) {
                            return Ok(stop);
                        }
                        self.exchange(&sock, wire::BEAT)?;
                    }
                    delay = retry(delay);
                    settings = self.settings(None);
                }
                Err(e) => return Err(e),
            }
        };
        let mut status = self.exchange(&sock, &data)?;
        self.log(
            INFO,
            format!(
                "Bedrock bridge {} connected with {} players",
                status.version, status.players
            ),
        );
        let mut waiting = None;
        loop {
            if status.draining || upgrade == Upgrade::Legacy {
                if status.players == 0 || upgrade == Upgrade::Force {
                    if upgrade == Upgrade::Legacy {
                        wire::stop(&sock)
                    }
                    return Ok(Next::Upgrade);
                }
                if waiting.is_none_or(|t: Instant| t.elapsed() >= Duration::from_secs(60)) {
                    self.log(WARN, format!(
                        "Bedrock {VERSION} is waiting for {} players to leave before replacing {}",
                        status.players, status.version
                    ));
                    waiting = Some(Instant::now());
                }
            }
            if idle {
                return Ok(Next::Idle);
            }
            if let Some(stop) = self.wait(&sock) {
                return Ok(stop);
            }
            status = self.exchange(&sock, wire::BEAT)?;
        }
    }

    fn wait(&self, sock: &UnixStream) -> Option<Next> {
        match self.commands.recv_timeout(HEARTBEAT) {
            Ok(Command::Stop) => {
                wire::stop(sock);
                Some(Next::Stop)
            }
            Ok(Command::Idle) => Some(Next::Idle),
            Ok(Command::Resume) | Err(RecvTimeoutError::Timeout) => None,
            Err(RecvTimeoutError::Disconnected) => Some(Next::Stop),
        }
    }

    fn encode(
        &self,
        settings: config::Settings,
        secret: String,
        peer: &wire::Status,
    ) -> io::Result<(Vec<u8>, Upgrade)> {
        let upgrade = if peer.version == VERSION {
            Upgrade::Normal
        } else if settings.force_upgrade {
            self.log(
                WARN,
                format!(
                    "Forced Bedrock upgrade from {} to {VERSION} will disconnect online players",
                    peer.version
                ),
            );
            Upgrade::Force
        } else if peer.keep_settings.is_none() {
            // Original protocol 1 bridges refused logins on a version mismatch.
            Upgrade::Legacy
        } else {
            Upgrade::Normal
        };
        let version = if upgrade == Upgrade::Legacy {
            &peer.version
        } else {
            VERSION
        };
        let message = json!({
            "Type":"settings","Version":version,"Settings":settings,
            "Secret":secret,"Force":upgrade==Upgrade::Force
        });
        let data = serde_json::to_vec(&message)?;
        if data.len() > 32768 {
            return Err(io::Error::other("Bedrock settings exceed 32 KiB"));
        }
        Ok((data, upgrade))
    }

    fn launch(&self, previous_failure: bool, secret: &str) -> io::Result<UnixStream> {
        let dir = process::directory(Path::new(process::DIR))?;
        dir.try_lock().map_err(io::Error::from)?;
        if let Ok(sock) = connect() {
            return Ok(sock);
        }
        if process::running()? {
            return Err(io::Error::other("another bridge is starting"));
        }
        if previous_failure && let Ok(tail) = process::log_tail() {
            for line in tail.lines().rev().take(4) {
                let line = line.replace(secret, "[redacted]");
                self.log(
                    WARN,
                    format!(
                        "Bedrock stderr: {}",
                        line.chars()
                            .filter(|c| !c.is_control())
                            .take(512)
                            .collect::<String>()
                    ),
                );
            }
        }
        let image = process::install(&dir)?;
        process::launch(&image)?;
        let end = Instant::now() + Duration::from_secs(2);
        loop {
            thread::sleep(Duration::from_millis(25));
            if let Ok(sock) = connect() {
                return Ok(sock);
            }
            if Instant::now() >= end {
                return Err(io::Error::other("control socket did not open"));
            }
        }
    }
}

fn guarded(ctx: u64, run: impl FnOnce(Ctx) -> i32 + std::panic::UnwindSafe) -> i32 {
    calx::during(|| catch_unwind(|| run(Ctx(ctx))).unwrap_or(-1))
}

thread_local! {static ROOT:Cell<u64>=const{Cell::new(0)};}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_sdk_frame_root(value: u64) -> u64 {
    ROOT.replace(value)
}

/// # Safety
/// Calcite keeps the bound function table alive for the lifetime of the plugin.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn calcite_v1_bind(table: *const abi::Host) -> u32 {
    unsafe { abi::bind(table) }
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_plugin_abi() -> u32 {
    abi::ABI
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_load(ctx: u64) -> i32 {
    guarded(ctx, |ctx| {
        let result = ctx.load();
        if result == 0 {
            start(ctx)
        }
        result
    })
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_unload(ctx: u64) -> i32 {
    guarded(ctx, |_| {
        detach(false);
        0
    })
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_call(ctx: u64, kind: u32, target: u64, _len: u32) -> i32 {
    const LIVE: u32 = 15;
    guarded(ctx, |ctx| {
        match (kind, target) {
            (0, 43) => detach(true), // Only server_stopping ends the bridge.
            (LIVE, 1) => start(ctx),
            (LIVE, 2) => detach(false),
            (LIVE, 4) => {
                for _ in 0..8 {
                    let line = WORKER
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .as_ref()
                        .and_then(|w| w.logs.try_recv().ok());
                    let Some((level, line)) = line else { break };
                    ctx.log(level, &line);
                }
            }
            _ => {}
        }
        0
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn live_start_resumes_the_existing_worker() {
        let (commands, receive) = mpsc::channel();
        let (_, logs) = mpsc::sync_channel(1);
        *WORKER.lock().unwrap() = Some(Worker { commands, logs });
        detach(false);
        start(Ctx(0));
        detach(true);
        assert!(matches!(receive.try_recv(), Ok(Command::Idle)));
        assert!(matches!(receive.try_recv(), Ok(Command::Resume)));
        assert!(matches!(receive.try_recv(), Ok(Command::Stop)));
    }

    #[test]
    fn only_a_bridge_warning_prefix_changes_the_log_level() {
        let (_, commands) = mpsc::channel();
        let (logs, receive) = mpsc::sync_channel(1);
        let supervisor = Supervisor { commands, logs };
        for (line, level) in [
            ("Warning: Garbage collection is busy", WARN),
            ("Warning:missing space", INFO),
            ("Message contains Warning: text", INFO),
            ("Bedrock ready", INFO),
        ] {
            supervisor.bridge_log(line.into());
            assert_eq!(receive.try_recv().unwrap(), (level, line.into()));
        }
    }

    #[test]
    fn legacy_upgrades_wait_without_refusing_new_logins() {
        let (_, commands) = mpsc::channel();
        let (logs, _) = mpsc::sync_channel(1);
        let supervisor = Supervisor { commands, logs };
        let mut peer: wire::Status = serde_json::from_value(json!({
            "Protocol":1,"Version":"older","Players":1,"Draining":false
        }))
        .unwrap();
        for (capable, force, expected) in [
            (false, false, Upgrade::Legacy),
            (true, false, Upgrade::Normal),
            (true, true, Upgrade::Force),
        ] {
            peer.keep_settings = capable.then_some(true);
            let mut cfg = config::Settings::default();
            cfg.force_upgrade = force;
            let (data, upgrade) = supervisor.encode(cfg, "test".into(), &peer).unwrap();
            let request: serde_json::Value = serde_json::from_slice(&data).unwrap();
            assert_eq!(upgrade, expected);
            assert_eq!(request["Force"], force);
            assert_eq!(request["Version"], if capable { VERSION } else { "older" });
            assert_eq!(request["Settings"]["MemoryLimitMiB"], 512);
            assert_eq!(request["Settings"]["GlobalLinking"], true);
        }
    }
}
