use crate::process::SOCKET;
use serde::Deserialize;
use socket2::{Domain, SockAddr, Socket, Type};
use std::{
    io::{self, Read, Write},
    os::{fd::AsRawFd, unix::net::UnixStream},
    time::{Duration, Instant},
};

const MAX: usize = 32768;
pub const HELLO: &[u8] = br#"{"Type":"hello","Protocol":1}"#;
pub const BEAT: &[u8] = br#"{"Type":"beat"}"#;
pub const STOP: &[u8] = br#"{"Type":"stop"}"#;

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
pub struct Status {
    protocol: u32,
    pub version: String,
    pub keep_settings: Option<bool>,
    pub players: u32,
    pub draining: bool,
    pub logs: Option<Vec<String>>,
}

pub fn connect() -> io::Result<UnixStream> {
    let sock = Socket::new(Domain::UNIX, Type::STREAM, None)?;
    sock.set_nonblocking(true)?;
    sock.connect(&SockAddr::unix(SOCKET)?)?;
    sock.set_nonblocking(false)?;
    let mut peer = libc::ucred {
        pid: 0,
        uid: 0,
        gid: 0,
    };
    let mut len = size_of::<libc::ucred>() as libc::socklen_t;
    unsafe {
        if libc::getsockopt(
            sock.as_raw_fd(),
            libc::SOL_SOCKET,
            libc::SO_PEERCRED,
            (&raw mut peer).cast(),
            &mut len,
        ) != 0
            || peer.uid != libc::geteuid()
        {
            return Err(io::ErrorKind::PermissionDenied.into());
        }
    }
    Ok(std::os::fd::OwnedFd::from(sock).into())
}

fn send(mut sock: &UnixStream, data: &[u8], end: Instant) -> io::Result<()> {
    if data.is_empty() || data.len() > MAX {
        return Err(io::ErrorKind::InvalidData.into());
    }
    let mut frame = Vec::with_capacity(data.len() + 4);
    frame.extend_from_slice(&(data.len() as u32).to_be_bytes());
    frame.extend_from_slice(data);
    let mut rest = &frame[..];
    while !rest.is_empty() {
        sock.set_write_timeout(Some(end.saturating_duration_since(Instant::now())))?;
        let n = sock.write(rest)?;
        if n == 0 {
            return Err(io::ErrorKind::WriteZero.into());
        }
        rest = &rest[n..];
    }
    Ok(())
}

fn read(mut sock: &UnixStream, mut buf: &mut [u8], end: Instant) -> io::Result<()> {
    while !buf.is_empty() {
        sock.set_read_timeout(Some(end.saturating_duration_since(Instant::now())))?;
        let n = sock.read(buf)?;
        if n == 0 {
            return Err(io::ErrorKind::UnexpectedEof.into());
        }
        buf = &mut buf[n..];
    }
    Ok(())
}

pub fn exchange(sock: &UnixStream, data: &[u8]) -> io::Result<Status> {
    let end = Instant::now() + Duration::from_secs(1);
    send(sock, data, end)?;
    let mut header = [0; 4];
    read(sock, &mut header, end)?;
    let n = u32::from_be_bytes(header) as usize;
    if n == 0 || n > MAX {
        return Err(io::ErrorKind::InvalidData.into());
    }
    let mut buf = vec![0; n];
    read(sock, &mut buf, end)?;
    let s: Status = serde_json::from_slice(&buf).map_err(|_| io::ErrorKind::InvalidData)?;
    if s.protocol != 1
        || s.version.is_empty()
        || s.version.len() > 128
        || s.version.contains(char::is_control)
    {
        return Err(io::ErrorKind::InvalidData.into());
    }
    Ok(s)
}

pub fn stop(sock: &UnixStream) {
    let _ = send(sock, STOP, Instant::now() + Duration::from_millis(250));
}
