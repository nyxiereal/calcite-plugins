//! What Simple Voice Chat clients and servers send each other: the fields, the payloads on the
//! `voicechat:` channels and the encrypted datagrams. Numbers are big-endian, and a text or a run
//! of bytes has its length before it as a VarInt.

use aes_gcm::{Aes128Gcm, KeyInit, Nonce, aead::AeadInPlace};

use crate::config::Config;

/// The most audio one packet holds, which is the most one Opus frame can take.
pub const MAX_AUDIO: usize = 1275;
/// The most bytes of a datagram that are read. A full microphone packet has under 1,400.
pub const MAX_DATAGRAM: usize = 4096;
pub const MAX_GROUP_NAME: usize = 24;
pub const MAX_PASSWORD: usize = 256;
/// The ID in front of a ping from outside the game, such as a server list's.
pub const OUTSIDE_PING: u128 = 0x58bc9ae9_c7a8_45e4_a11c_efbb67199425;

const MAGIC: u8 = 0xFF;
const IV: usize = 12;
const TAG: usize = 16;

pub const CHANNELS_IN: [&str; 6] = [
    "voicechat:request_secret",
    "voicechat:update_state",
    "voicechat:client_state",
    "voicechat:create_group",
    "voicechat:set_group",
    "voicechat:leave_group",
];
pub const CHANNELS_OUT: [&str; 7] = [
    "voicechat:secret",
    "voicechat:state",
    "voicechat:states",
    "voicechat:remove_state",
    "voicechat:add_group",
    "voicechat:remove_group",
    "voicechat:joined_group",
];

/// The mod's network protocols the plugin speaks.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Protocol {
    /// Simple Voice Chat 2.6.
    V20,
    /// Simple Voice Chat 2.7.
    V21,
}

impl Protocol {
    pub fn of(version: i32) -> Option<Protocol> {
        match version {
            20 => Some(Protocol::V20),
            21 => Some(Protocol::V21),
            _ => None,
        }
    }

    pub fn number(self) -> i32 {
        match self {
            Protocol::V20 => 20,
            Protocol::V21 => 21,
        }
    }
}

/// Reads fields off the front of some bytes. Every read gives nothing where they run out.
pub struct Reader<'a>(pub &'a [u8]);

impl<'a> Reader<'a> {
    pub fn take(&mut self, len: usize) -> Option<&'a [u8]> {
        let (head, rest) = self.0.split_at_checked(len)?;
        self.0 = rest;
        Some(head)
    }

    fn array<const N: usize>(&mut self) -> Option<[u8; N]> {
        self.take(N)?.try_into().ok()
    }

    pub fn u8(&mut self) -> Option<u8> {
        self.array().map(|[byte]| byte)
    }

    pub fn bool(&mut self) -> Option<bool> {
        self.u8().map(|byte| byte != 0)
    }

    pub fn i16(&mut self) -> Option<i16> {
        self.array().map(i16::from_be_bytes)
    }

    pub fn i32(&mut self) -> Option<i32> {
        self.array().map(i32::from_be_bytes)
    }

    pub fn i64(&mut self) -> Option<i64> {
        self.array().map(i64::from_be_bytes)
    }

    pub fn uuid(&mut self) -> Option<u128> {
        self.array().map(u128::from_be_bytes)
    }

    pub fn varint(&mut self) -> Option<i32> {
        let mut value = 0u32;
        for at in 0..5 {
            let byte = self.u8()?;
            value |= u32::from(byte & 127) << (at * 7);
            if byte < 128 {
                return Some(value as i32);
            }
        }
        None
    }

    /// Bytes with their length before them, at most `most`.
    pub fn bytes(&mut self, most: usize) -> Option<&'a [u8]> {
        let len = usize::try_from(self.varint()?).ok().filter(|&len| len <= most)?;
        self.take(len)
    }

    /// Text of at most `most` UTF-16 units, as Java counts them.
    pub fn text(&mut self, most: usize) -> Option<&'a str> {
        let text = std::str::from_utf8(self.bytes(most * 3)?).ok()?;
        (text.encode_utf16().count() <= most).then_some(text)
    }
}

pub fn put_varint(out: &mut Vec<u8>, value: usize) {
    let mut left = value;
    while left > 127 {
        out.push(left as u8 & 127 | 128);
        left >>= 7;
    }
    out.push(left as u8);
}

pub fn put_bytes(out: &mut Vec<u8>, bytes: &[u8]) {
    put_varint(out, bytes.len());
    out.extend(bytes);
}

pub fn put_uuid(out: &mut Vec<u8>, id: u128) {
    out.extend(id.to_be_bytes());
}

/// How a group treats players outside it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum GroupKind {
    /// Members hear players nearby, who don't hear them.
    Normal,
    /// Members and players nearby hear each other.
    Open,
    /// Members hear only each other.
    Isolated,
}

impl GroupKind {
    pub fn of(number: i16) -> GroupKind {
        match number {
            1 => GroupKind::Open,
            2 => GroupKind::Isolated,
            _ => GroupKind::Normal,
        }
    }

    pub fn number(self) -> i16 {
        match self {
            GroupKind::Normal => 0,
            GroupKind::Open => 1,
            GroupKind::Isolated => 2,
        }
    }
}

/// A payload from a client.
#[derive(Debug, PartialEq)]
pub enum Request {
    Secret(i32),
    /// Which parts of voice chat the player turned off.
    State { muted: bool, disabled: bool },
    Create { name: String, password: Option<String>, kind: GroupKind },
    Join { group: u128, password: Option<String> },
    Leave,
}

pub fn read_request(channel: &str, data: &[u8]) -> Option<Request> {
    let mut r = Reader(data);
    let password = |r: &mut Reader| Some(if r.bool()? { Some(r.text(MAX_PASSWORD)?.to_owned()) } else { None });
    let request = match channel {
        "voicechat:request_secret" => Request::Secret(r.i32()?),
        "voicechat:update_state" => Request::State { muted: false, disabled: r.bool()? },
        "voicechat:client_state" => Request::State { muted: r.bool()?, disabled: r.bool()? },
        "voicechat:create_group" => Request::Create { name: r.text(MAX_GROUP_NAME)?.to_owned(), password: password(&mut r)?, kind: GroupKind::of(r.i16()?) },
        "voicechat:set_group" => Request::Join { group: r.uuid()?, password: password(&mut r)? },
        "voicechat:leave_group" => Request::Leave,
        _ => return None,
    };
    r.0.is_empty().then_some(request)
}

/// A player as others see them in the voice chat.
#[derive(Clone, Debug, PartialEq)]
pub struct State {
    pub player: u128,
    pub name: String,
    pub muted: bool,
    pub may_speak: bool,
    pub disabled: bool,
    pub may_listen: bool,
    pub connected: bool,
    pub group: Option<u128>,
}

pub fn put_state(out: &mut Vec<u8>, state: &State, protocol: Protocol) {
    match protocol {
        Protocol::V20 => out.extend([u8::from(state.disabled || !state.may_listen), u8::from(!state.connected)]),
        Protocol::V21 => {
            let flags = [state.muted, !state.may_speak, state.disabled, !state.may_listen, !state.connected, state.group.is_some()];
            out.push(flags.into_iter().enumerate().map(|(bit, on)| u8::from(on) << bit).sum());
        }
    }
    put_uuid(out, state.player);
    put_bytes(out, state.name.as_bytes());
    if protocol == Protocol::V20 {
        out.push(state.group.is_some().into());
    }
    if let Some(group) = state.group {
        put_uuid(out, group);
    }
}

pub fn states(all: &[State], protocol: Protocol) -> Vec<u8> {
    let mut out = (all.len() as i32).to_be_bytes().to_vec();
    all.iter().for_each(|state| put_state(&mut out, state, protocol));
    out
}

pub fn group(id: u128, name: &str, password: bool, persistent: bool, hidden: bool, kind: GroupKind) -> Vec<u8> {
    let mut out = id.to_be_bytes().to_vec();
    put_bytes(&mut out, name.as_bytes());
    // The last two: it stays when it's empty, and it's kept out of the list.
    out.extend([password, persistent, hidden].map(u8::from));
    out.extend(kind.number().to_be_bytes());
    out
}

pub fn joined(group: Option<u128>, wrong_password: bool) -> Vec<u8> {
    let mut out = vec![group.is_some().into()];
    if let Some(id) = group {
        put_uuid(&mut out, id);
    }
    out.push(wrong_password.into());
    out
}

/// What a client needs to reach the voice chat. `session` names it there.
pub fn secret(protocol: Protocol, key: &[u8; 16], session: u128, player: u128, config: &Config) -> Vec<u8> {
    let mut out = key.to_vec();
    if protocol == Protocol::V21 {
        put_uuid(&mut out, session);
    }
    out.extend(i32::from(config.port).to_be_bytes());
    put_uuid(&mut out, player);
    out.push(config.codec as u8);
    out.extend(config.mtu_size.to_be_bytes());
    out.extend(config.max_voice_distance.to_be_bytes());
    out.extend(config.keep_alive.to_be_bytes());
    out.push(config.enable_groups.into());
    put_bytes(&mut out, config.voice_host.as_bytes());
    out.push(config.allow_recording.into());
    out
}

/// A datagram from a client, by the session it names, still encrypted.
pub fn open_envelope(datagram: &[u8]) -> Option<(u128, &[u8])> {
    let mut r = Reader(datagram);
    if r.u8()? != MAGIC {
        return None;
    }
    Some((r.uuid()?, r.bytes(MAX_DATAGRAM)?))
}

/// One session's key.
pub struct Cipher(Aes128Gcm);

impl Cipher {
    pub fn new(key: &[u8; 16]) -> Cipher {
        Cipher(Aes128Gcm::new(key.into()))
    }

    /// The text `sealed` holds, or nothing where it wasn't sealed with this key.
    pub fn open(&self, sealed: &[u8]) -> Option<Vec<u8>> {
        let (iv, rest) = sealed.split_at_checked(IV)?;
        let mut text = rest.to_vec();
        self.0.decrypt_in_place(Nonce::from_slice(iv), b"", &mut text).ok()?;
        Some(text)
    }

    /// `text` under a new random IV, in the envelope the client reads.
    pub fn datagram(&self, text: &[u8]) -> Vec<u8> {
        let mut out = Vec::with_capacity(text.len() + IV + TAG + 3);
        out.push(MAGIC);
        put_varint(&mut out, IV + text.len() + TAG);
        let iv: [u8; IV] = rand::random();
        out.extend(iv);
        let start = out.len();
        out.extend(text);
        let tag = self.0.encrypt_in_place_detached(Nonce::from_slice(&iv), b"", &mut out[start..]).expect("a datagram is far below what AES-GCM takes");
        out.extend(tag);
        out
    }
}

/// What a client's datagram says.
#[derive(Debug, PartialEq)]
pub enum Said<'a> {
    Microphone { audio: &'a [u8], number: i64, whispering: bool },
    Authenticate,
    /// With the nonce it was given, from protocol 21 on.
    Check(&'a [u8]),
    Pong(u128),
    KeepAlive,
}

pub fn read_said(text: &[u8]) -> Option<Said<'_>> {
    let mut r = Reader(text);
    Some(match r.u8()? {
        1 => Said::Microphone { audio: r.bytes(MAX_AUDIO)?, number: r.i64()?, whispering: r.bool()? },
        5 => Said::Authenticate,
        7 => Said::Pong(r.uuid()?),
        8 => Said::KeepAlive,
        9 => Said::Check(r.0),
        _ => return None,
    })
}

pub const KEEP_ALIVE: [u8; 1] = [8];
pub const CHECKED: [u8; 1] = [10];

pub fn authenticated(nonce: &[u8]) -> Vec<u8> {
    [&[6], nonce].concat()
}

pub fn ping(id: u128, sent: i64) -> Vec<u8> {
    let mut out = vec![7];
    put_uuid(&mut out, id);
    out.extend(sent.to_be_bytes());
    out
}

/// How a listener hears somebody.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Heard {
    /// From where they see the speaker.
    Player { distance: f32, whispering: bool },
    /// Everywhere alike.
    Group,
    /// From a place, for a speaker they can't see.
    Place { at: [f64; 3], distance: f32 },
}

pub fn sound(speaker: u128, audio: &[u8], number: i64, heard: Heard) -> Vec<u8> {
    let mut out = Vec::with_capacity(audio.len() + 72);
    out.push(match heard {
        Heard::Player { .. } => 2,
        Heard::Group => 3,
        Heard::Place { .. } => 4,
    });
    // The audio channel, then who speaks on it.
    put_uuid(&mut out, speaker);
    put_uuid(&mut out, speaker);
    if let Heard::Place { at, .. } = heard {
        at.iter().for_each(|v| out.extend(v.to_be_bytes()));
    }
    put_bytes(&mut out, audio);
    out.extend(number.to_be_bytes());
    if let Heard::Player { distance, .. } | Heard::Place { distance, .. } = heard {
        out.extend(distance.to_be_bytes());
    }
    out.push(matches!(heard, Heard::Player { whispering: true, .. }).into());
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn varints_round_trip_and_long_ones_are_refused() {
        for value in [0, 1, 127, 128, 300, 2_097_151, i32::MAX as usize] {
            let mut out = Vec::new();
            put_varint(&mut out, value);
            assert_eq!(Reader(&out).varint(), Some(value as i32));
        }
        assert_eq!(Reader(&[255; 6]).varint(), None);
        assert_eq!(Reader(&[128]).varint(), None);
    }

    #[test]
    fn lengths_that_lie_are_refused() {
        assert_eq!(Reader(&[5, 1, 2]).bytes(10), None);
        assert_eq!(Reader(&[3, 1, 2, 3]).bytes(2), None);
        assert_eq!(Reader(&[255, 255, 255, 255, 15]).bytes(usize::MAX), None);
        assert_eq!(Reader(&[2, 0xC3, 0x28]).text(5), None);
        // Java counts a character outside the first plane twice.
        assert_eq!(Reader(b"\x04\xF0\x9F\x98\x80").text(1), None);
        assert!(Reader(b"\x04\xF0\x9F\x98\x80").text(2).is_some());
    }

    #[test]
    fn requests_are_read_and_cut_ones_refused() {
        let mut create = vec![3];
        create.extend(b"abc\x01\x02pw\x00\x02");
        assert_eq!(read_request("voicechat:create_group", &create), Some(Request::Create { name: "abc".into(), password: Some("pw".into()), kind: GroupKind::Isolated }));
        for len in 0..create.len() {
            assert_eq!(read_request("voicechat:create_group", &create[..len]), None);
        }
        assert_eq!(read_request("voicechat:request_secret", &[0, 0, 0, 20]), Some(Request::Secret(20)));
        assert_eq!(read_request("voicechat:client_state", &[1, 0]), Some(Request::State { muted: true, disabled: false }));
        assert_eq!(read_request("voicechat:update_state", &[1]), Some(Request::State { muted: false, disabled: true }));
        assert_eq!(read_request("voicechat:client_state", &[1, 0, 0]), None);
        assert_eq!(read_request("voicechat:update_state", &[1, 0]), None);
        assert_eq!(read_request("voicechat:nothing", &[]), None);
    }

    #[test]
    fn a_datagram_opens_with_its_own_key_only() {
        let (cipher, other) = (Cipher::new(&[1; 16]), Cipher::new(&[2; 16]));
        let sent = cipher.datagram(b"hello");
        assert_eq!(sent[0], 0xFF);
        let mut r = Reader(&sent[1..]);
        let sealed = r.bytes(MAX_DATAGRAM).unwrap();
        assert!(r.0.is_empty());
        assert_eq!(cipher.open(sealed).as_deref(), Some(&b"hello"[..]));
        assert_eq!(other.open(sealed), None);
        for cut in 0..sealed.len() {
            assert_eq!(cipher.open(&sealed[..cut]), None);
        }
        assert_ne!(cipher.datagram(b"hello"), sent);
    }

    #[test]
    fn what_java_sealed_opens() {
        // From Java's own AES/GCM/NoPadding, with the IV before it as the mod has it.
        let hex = "6465666768696a6b6c6d6e6f6c0d27c6be1cbc312907ed4efbf5d572cae58d2537";
        let sealed: Vec<u8> = (0..hex.len()).step_by(2).map(|at| u8::from_str_radix(&hex[at..at + 2], 16).unwrap()).collect();
        assert_eq!(Cipher::new(&std::array::from_fn(|i| i as u8)).open(&sealed).as_deref(), Some(&b"voice"[..]));
    }

    #[test]
    fn states_have_each_protocols_layout() {
        let state = State { player: 1, name: "Ann".into(), muted: true, may_speak: true, disabled: false, may_listen: false, connected: false, group: Some(2) };
        let mut old = Vec::new();
        put_state(&mut old, &state, Protocol::V20);
        let mut want = vec![1, 1];
        put_uuid(&mut want, 1);
        want.extend(b"\x03Ann\x01");
        put_uuid(&mut want, 2);
        assert_eq!(old, want);
        let mut new = Vec::new();
        put_state(&mut new, &state, Protocol::V21);
        let mut want = vec![0b111001];
        put_uuid(&mut want, 1);
        want.extend(b"\x03Ann");
        put_uuid(&mut want, 2);
        assert_eq!(new, want);
    }

    #[test]
    fn microphone_packets_have_a_size_limit() {
        let packet = |len: usize| {
            let mut out = vec![1];
            put_bytes(&mut out, &vec![7; len]);
            out.extend(9i64.to_be_bytes());
            out.push(1);
            out
        };
        let full = packet(MAX_AUDIO);
        assert_eq!(read_said(&full), Some(Said::Microphone { audio: &[7; MAX_AUDIO], number: 9, whispering: true }));
        assert_eq!(read_said(&packet(MAX_AUDIO + 1)), None);
        for cut in 0..full.len() {
            assert_eq!(read_said(&full[..cut]), None);
        }
    }
}
