//! The thread that carries voice. It has the UDP socket to itself and never waits for a tick.

use std::{
    io::{Error, ErrorKind},
    net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, UdpSocket},
    panic::{AssertUnwindSafe, catch_unwind},
    sync::{
        Arc, Mutex, MutexGuard, PoisonError,
        atomic::{AtomicBool, Ordering::Relaxed},
    },
    thread::JoinHandle,
    time::{Duration, Instant},
};

use socket2::{Domain, Protocol, Socket, Type};

use crate::{
    hub::{Hub, Outgoing},
    wire::{self, MAX_DATAGRAM, OUTSIDE_PING, Reader},
};

/// How often the thread looks at the clock, and while a connection is tested.
const STEP: Duration = Duration::from_millis(100);
const TEST_STEP: Duration = Duration::from_millis(10);
/// How long it waits before it tries a port again that's taken, as by the server this one replaces
/// in a hot restart.
const RETRY: Duration = Duration::from_millis(500);
/// Room for what arrives while the system is busy with something else.
const BUFFER: usize = 1 << 20;

/// Locks the hub. A panic while it was locked leaves nothing half done that matters more than the
/// voice chat going on.
pub fn lock(hub: &Mutex<Hub>) -> MutexGuard<'_, Hub> {
    hub.lock().unwrap_or_else(PoisonError::into_inner)
}

pub struct Voice {
    stop: Arc<AtomicBool>,
    thread: Mutex<Option<JoinHandle<()>>>,
}

impl Voice {
    pub fn start(hub: Arc<Mutex<Hub>>) -> std::io::Result<Voice> {
        let stop = Arc::new(AtomicBool::new(false));
        let stopped = stop.clone();
        let thread = std::thread::Builder::new().name("voicechat".into()).spawn(move || {
            if let Some(socket) = open(&hub, &stopped) {
                carry(&socket, &hub, &stopped);
            }
        })?;
        Ok(Voice { stop, thread: Mutex::new(Some(thread)) })
    }

    /// Ends the thread and frees the port, within one [`STEP`].
    pub fn stop(&self) {
        self.stop.store(true, Relaxed);
        let thread = self.thread.lock().unwrap_or_else(PoisonError::into_inner).take();
        if let Some(thread) = thread {
            thread.thread().unpark();
            let _ = thread.join();
        }
    }
}

impl Drop for Voice {
    fn drop(&mut self) {
        self.stop();
    }
}

/// Opens the socket, however long that takes.
fn open(hub: &Mutex<Hub>, stop: &AtomicBool) -> Option<UdpSocket> {
    let (address, port) = {
        let hub = lock(hub);
        (hub.config.address().unwrap_or_default(), hub.config.port)
    };
    let mut told = false;
    while !stop.load(Relaxed) {
        match bind(address, port) {
            Ok(socket) => {
                lock(hub).log.push((false, format!("Voice chat listens on UDP port {port}")));
                return Some(socket);
            }
            Err(error) if !told => {
                told = true;
                lock(hub).log.push((true, format!("Voice chat can't use UDP port {port} yet: {error}. It keeps trying")));
            }
            Err(_) => {}
        }
        std::thread::park_timeout(RETRY);
    }
    None
}

fn bind(address: Option<IpAddr>, port: u16) -> std::io::Result<UdpSocket> {
    let on = |ip: IpAddr| {
        let socket = Socket::new(if ip.is_ipv6() { Domain::IPV6 } else { Domain::IPV4 }, Type::DGRAM, Some(Protocol::UDP))?;
        if ip == IpAddr::V6(Ipv6Addr::UNSPECIFIED) && address.is_none() {
            // One socket for IPv4 and IPv6.
            socket.set_only_v6(false)?;
        }
        // A smaller buffer still works.
        let _ = socket.set_recv_buffer_size(BUFFER);
        let _ = socket.set_send_buffer_size(BUFFER);
        socket.bind(&SocketAddr::new(ip, port).into())?;
        Ok::<UdpSocket, Error>(socket.into())
    };
    match address {
        Some(ip) => on(ip),
        // A machine without IPv6 has only the second.
        None => on(Ipv6Addr::UNSPECIFIED.into()).or_else(|error| if error.kind() == ErrorKind::AddrInUse { Err(error) } else { on(Ipv4Addr::UNSPECIFIED.into()) }),
    }
}

fn carry(socket: &UdpSocket, hub: &Mutex<Hub>, stop: &AtomicBool) {
    let mut buffer = [0; MAX_DATAGRAM];
    let mut last = Instant::now();
    let mut step = Duration::ZERO;
    while !stop.load(Relaxed) {
        let want = if lock(hub).is_testing() { TEST_STEP } else { STEP };
        if step != want && socket.set_read_timeout(Some(want)).is_ok() {
            step = want;
        }
        let got = socket.recv_from(&mut buffer);
        let now = Instant::now();
        // A panic costs the one datagram that set it off.
        let _ = catch_unwind(AssertUnwindSafe(|| match got {
            Ok((len, from)) => receive(socket, hub, &buffer[..len], from, now),
            // On Windows, a client that's gone fails the next read.
            Err(error) if matches!(error.kind(), ErrorKind::WouldBlock | ErrorKind::TimedOut | ErrorKind::Interrupted | ErrorKind::ConnectionReset) => {}
            Err(_) => std::thread::sleep(TEST_STEP),
        }));
        if now.saturating_duration_since(last) >= TEST_STEP {
            last = now;
            let _ = catch_unwind(AssertUnwindSafe(|| {
                let due = lock(hub).tick(now);
                send(socket, due);
            }));
        }
    }
}

fn receive(socket: &UdpSocket, hub: &Mutex<Hub>, datagram: &[u8], from: SocketAddr, now: Instant) {
    if datagram.starts_with(&crate::plasmo::MAGIC) {
        if let Some((id, packet)) = crate::plasmo::read_udp(datagram) {
            let out = lock(hub).hear_plasmo(id, from, packet, now);
            send(socket, out);
        }
        return;
    }
    let Some((session, sealed)) = wire::open_envelope(datagram) else { return };
    if session == OUTSIDE_PING {
        // An ID and a time, which go back as they came: less than was sent, so it's of no use to
        // flood somebody else with.
        if sealed.len() == 24 && Reader(sealed).uuid().is_some() && lock(hub).config.allow_pings {
            let _ = socket.send_to(sealed, from);
        }
        return;
    }
    let Some(cipher) = lock(hub).cipher(session) else { return };
    let Some(text) = cipher.open(sealed) else { return };
    let out = lock(hub).hear(session, &cipher, from, &text, now);
    send(socket, out);
}

fn send(socket: &UdpSocket, all: Vec<Outgoing>) {
    for one in all {
        // UDP may lose any of them, so one the system won't take is only one more.
        let _ = socket.send_to(&one.cipher.datagram(&one.text), one.to);
    }
}
