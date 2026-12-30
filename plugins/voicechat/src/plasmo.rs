//! Plasmo Voice v2 uses Java data streams on the game connection and encrypts only the Opus
//! frame in a UDP packet. Give each player a separate key so group frames stay private.

use std::time::{SystemTime, UNIX_EPOCH};

use aes::{
    Aes128,
    cipher::{BlockDecryptMut, BlockEncryptMut, KeyIvInit, block_padding::Pkcs7},
};
use rsa::{Pkcs1v15Encrypt, RsaPublicKey, pkcs8::DecodePublicKey, rand_core::OsRng, traits::PublicKeyParts};

use crate::{
    config::{Codec, Config},
    wire::{MAX_AUDIO, Reader, State, put_uuid},
};

pub const CHANNEL: &str = "plasmo:voice/v2";
pub const MAGIC: [u8; 4] = 0x4e9004e9u32.to_be_bytes();
pub const REQUEST_INFO: u8 = 2;
pub const PING: u8 = 1;

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Line {
    Proximity,
    Whisper,
    Priority,
    Groups,
    Broadcast,
}
use Line::*;
pub const LINES: [Line; 5] = [Proximity, Whisper, Priority, Groups, Broadcast];

impl Line {
    pub fn name(self) -> &'static str {
        ["proximity", "whisper", "priority", "groups", "broadcast"][self as usize]
    }

    // Java UUID.nameUUIDFromBytes for "<name>_activation" and "<name>_line".
    fn ids(self) -> (u128, u128) {
        match self {
            Proximity => (0x4aec07bad10933459a0a92022a116cd0, 0xd9392647f6b2332d9adf30a6400828d6),
            Whisper => (0xd507ae6f106c3257bea1a1f3de242b7d, 0x7caa11a0d0453e8883d4692f5dc9c71d),
            Priority => (0xb883cd09ef513ee0b72f28aba1e5c184, 0xef0acece814d3ee492777f966d975a43),
            Groups => (0x469279643207377a84d726a82d52be1e, 0x4494df42cb303ea2bc1399a787ceb4a9),
            Broadcast => (0xb01b59f4655635a09160e955dc606352, 0x53f82626a71f3c959fc58bc152e518ee),
        }
    }

    fn activation(id: u128) -> Option<Self> {
        LINES.into_iter().find(|line| line.ids().0 == id)
    }

    pub fn direct(self) -> bool {
        matches!(self, Groups | Broadcast)
    }

    fn header(self, out: &mut Vec<u8>, icon: &str) {
        utf(out, self.name());
        utf(out, &format!("pv.activation.{}", self.name()));
        let suffix = match self {
            Proximity => String::new(),
            Groups => "_group".into(),
            _ => format!("_{}", self.name()),
        };
        utf(out, &format!("plasmovoice:textures/icons/{icon}{suffix}.png"));
    }

    fn weight(self) -> i32 {
        [1, 11, 10, 10, 12][self as usize]
    }

    pub fn enabled(self, config: &Config) -> bool {
        match self {
            Proximity => true,
            Whisper => config.enable_whisper,
            Priority => config.enable_priority,
            Groups => config.enable_groups,
            Broadcast => config.enable_broadcast,
        }
    }
}

pub struct Keys {
    pub aes: [u8; 16],
    wrapped: Vec<u8>,
}

impl Keys {
    fn new(der: &[u8]) -> Option<Self> {
        let public = RsaPublicKey::from_public_key_der(der).ok()?;
        if public.n().bits() != 2048 || public.e() != &65537u32.into() {
            return None;
        }
        let aes = rand::random::<[u8; 16]>();
        let wrapped = public.encrypt(&mut OsRng, Pkcs1v15Encrypt, &aes).ok()?;
        Some(Self { aes, wrapped })
    }

    #[cfg(test)]
    pub fn for_test() -> Self {
        Self { aes: [7; 16], wrapped: Vec::new() }
    }
}

fn utf(out: &mut Vec<u8>, value: &str) {
    // All identifiers, hosts, and Minecraft player names sent here are ASCII.
    out.extend((value.len() as u16).to_be_bytes());
    out.extend(value.as_bytes());
}

fn string<'a>(r: &mut Reader<'a>, max: usize) -> Option<&'a str> {
    let len = r.i16()? as usize;
    if len > max {
        return None;
    }
    std::str::from_utf8(r.take(len)?).ok().filter(|s| s.is_ascii())
}

pub enum Request {
    Info { keys: Keys, disabled: bool, muted: bool },
    State { disabled: bool, muted: bool },
    Source(u128),
    End { number: i64, line: Line, distance: i16 },
    Distance(i16),
    Language,
}

pub fn request(data: &[u8]) -> Option<Request> {
    let mut r = Reader(data);
    let req = match r.u8()? {
        10 => {
            let (disabled, muted) = (r.bool()?, r.bool()?);
            string(&mut r, 64)?;
            if !string(&mut r, 64)?.starts_with("2.") {
                return None;
            }
            let len = r.i32()? as usize;
            if len > 512 || len != r.0.len() {
                return None;
            }
            Request::Info { keys: Keys::new(r.take(len)?)?, disabled, muted }
        }
        11 => Request::State { disabled: r.bool()?, muted: r.bool()? },
        12 => Request::End { number: r.i64()?, line: Line::activation(r.uuid()?)?, distance: r.i16()? },
        13 => {
            let count = r.i32()?;
            if !(1..=127).contains(&count) {
                return None;
            }
            let mut proximity = None;
            for _ in 0..count {
                let id = r.uuid()?;
                let distance = r.i32()?;
                if id == Proximity.ids().0 {
                    proximity = i16::try_from(distance).ok();
                }
            }
            Request::Distance(proximity?)
        }
        15 => Request::Source(r.uuid()?),
        5 => {
            string(&mut r, 32)?;
            Request::Language
        }
        _ => return None,
    };
    r.0.is_empty().then_some(req)
}

pub fn connection(id: u128, config: &Config) -> Vec<u8> {
    let mut out = vec![1];
    put_uuid(&mut out, id);
    let address = config.voice_host.trim();
    let (host, port) = if let Ok(port) = address.parse::<u16>() {
        ("", port)
    } else if let Some((host, port)) = address.rsplit_once(':')
        && (!host.contains(':') || host.ends_with(']'))
        && let Ok(port) = port.parse::<u16>()
    {
        (host, port)
    } else {
        (address, config.port)
    };
    utf(&mut out, if host.is_empty() { "0.0.0.0" } else { host.trim_matches(['[', ']']) });
    out.extend(i32::from(port).to_be_bytes());
    out
}

pub fn config(server: u128, config: &Config, keys: &Keys, allowed: impl Fn(Line) -> bool) -> Vec<u8> {
    let mut out = vec![3];
    put_uuid(&mut out, server);
    out.extend(48000i32.to_be_bytes());
    out.extend(config.mtu_size.min(MAX_AUDIO as i32).to_be_bytes());
    out.push(1);
    utf(&mut out, "opus");
    out.extend(2i32.to_be_bytes());
    utf(&mut out, "mode");
    utf(
        &mut out,
        match config.codec {
            Codec::Voip => "VOIP",
            Codec::Audio => "AUDIO",
            Codec::RestrictedLowdelay => "RESTRICTED_LOWDELAY",
        },
    );
    utf(&mut out, "bitrate");
    utf(&mut out, "-1000");
    out.push(1);
    utf(&mut out, "AES/CBC/PKCS5Padding");
    out.extend((keys.wrapped.len() as i32).to_be_bytes());
    out.extend(&keys.wrapped);
    let mut lines: Vec<_> = LINES.into_iter().filter(|l| l.enabled(config)).collect();
    out.extend((lines.len() as i32).to_be_bytes());
    for line in &lines {
        line.header(&mut out, "speaker");
        out.extend(1f64.to_be_bytes());
        out.extend(line.weight().to_be_bytes());
        out.push((*line == Groups).into());
        if *line == Groups {
            out.extend(0i32.to_be_bytes());
        }
    }
    lines.retain(|l| allowed(*l));
    out.extend((lines.len() as i32).to_be_bytes());
    for line in lines {
        write_activation(&mut out, config, line);
    }
    // Empty permission and hidden-icon lists, then the icon offset.
    out.extend([0; 32]);
    out
}

pub fn language() -> Vec<u8> {
    let mut out = vec![6];
    utf(&mut out, "en_us");
    out.extend((LINES.len() as i32).to_be_bytes());
    for line in LINES {
        utf(&mut out, &format!("pv.activation.{}", line.name()));
        let mut label = line.name().to_owned();
        label[..1].make_ascii_uppercase();
        utf(&mut out, &label);
    }
    out
}

pub fn player(out: &mut Vec<u8>, state: &State) {
    put_uuid(out, state.player);
    utf(out, &state.name);
    out.extend([u8::from(!state.may_speak), (state.disabled || !state.may_listen).into(), state.muted.into()]);
}

fn profile(out: &mut Vec<u8>, id: u128, name: &str) {
    put_uuid(out, id);
    utf(out, name);
    out.extend(0i32.to_be_bytes()); // No skin properties.
}

pub fn roster<'a>(players: impl ExactSizeIterator<Item = (u128, &'a str)>) -> Vec<u8> {
    let mut out = vec![25];
    put_uuid(&mut out, Groups.ids().1);
    out.extend((players.len() as i32).to_be_bytes());
    for (id, name) in players {
        profile(&mut out, id, name);
    }
    out
}

pub fn whisper_preview(distance: i16) -> Vec<u8> {
    let mut out = vec![14];
    out.extend(i32::from(distance).to_be_bytes());
    out.extend(0x81ececi32.to_be_bytes());
    out.push(0); // Center on the listener.
    out
}

pub fn source(id: u128, line: Line, state: &State, at: Option<[f64; 3]>, spectator_icon: bool) -> Vec<u8> {
    let mut out = vec![16];
    utf(
        &mut out,
        if line.direct() {
            "DIRECT"
        } else if at.is_some() {
            "STATIC"
        } else {
            "PLAYER"
        },
    );
    utf(&mut out, "phonolite");
    put_uuid(&mut out, id);
    out.extend([0, 0, 1]); // No custom name, initial state, Opus decoder.
    utf(&mut out, "opus");
    out.extend(0i32.to_be_bytes());
    out.push(0);
    put_uuid(&mut out, line.ids().1);
    out.push((at.is_none() || spectator_icon).into());
    out.extend(0i32.to_be_bytes());
    if line.direct() {
        out.push(1);
        profile(&mut out, state.player, &state.name);
        out.push(0); // No relative position.
        out.push(1); // Camera-relative direct sources play at full volume anywhere.
    } else if let Some([x, y, z]) = at {
        for v in [x, y + 1.62, z, 0., 0., 0.] {
            out.extend(v.to_be_bytes());
        }
    } else {
        player(&mut out, state);
    }
    out
}

pub fn end(source: u128, number: i64) -> Vec<u8> {
    let mut out = vec![18];
    put_uuid(&mut out, source);
    out.extend(number.to_be_bytes());
    out
}

pub enum Packet<'a> {
    Ping,
    Voice { number: i64, line: Line, distance: i16, sealed: &'a [u8] },
}

pub fn read_udp(data: &[u8]) -> Option<(u128, Packet<'_>)> {
    let mut r = Reader(data);
    if r.take(4)? != MAGIC {
        return None;
    }
    let kind = r.u8()?;
    let id = r.uuid()?;
    r.i64()?;
    let packet = match kind {
        1 => {
            r.i64()?;
            if !r.0.is_empty() {
                string(&mut r, 255)?;
                r.i16()?;
            }
            Packet::Ping
        }
        2 => {
            let number = r.i64()?;
            let len = r.i32()? as usize;
            if !(32..=16 + (MAX_AUDIO / 16 + 1) * 16).contains(&len) || !len.is_multiple_of(16) {
                return None;
            }
            let sealed = r.take(len)?;
            let line = Line::activation(r.uuid()?)?;
            let distance = r.i16()?;
            if r.bool()? {
                return None;
            }
            Packet::Voice { number, line, distance, sealed }
        }
        _ => return None,
    };
    r.0.is_empty().then_some((id, packet))
}

pub fn decrypt(key: &[u8; 16], sealed: &[u8]) -> Option<Vec<u8>> {
    let (iv, body) = sealed.split_at_checked(16)?;
    let mut data = body.to_vec();
    let len = cbc::Decryptor::<Aes128>::new(key.into(), iv.into()).decrypt_padded_mut::<Pkcs7>(&mut data).ok()?.len();
    if !(1..=MAX_AUDIO).contains(&len) {
        return None;
    }
    data.truncate(len);
    Some(data)
}

// Everything but the per-listener envelope and ciphertext can be shared.
pub fn sound(source: u128, number: i64, distance: i16, opus: &[u8]) -> Vec<u8> {
    let mut out = Vec::with_capacity(28 + opus.len());
    out.push(3);
    out.extend(number.to_be_bytes());
    put_uuid(&mut out, source);
    out.push(0);
    out.extend(distance.to_be_bytes());
    out.extend(opus);
    out
}

pub fn datagram(id: u128, key: &[u8; 16], text: &[u8]) -> Vec<u8> {
    let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis() as i64;
    let mut out = Vec::with_capacity(text.len() + 64);
    out.extend(MAGIC);
    out.push(text[0]);
    put_uuid(&mut out, id);
    out.extend(now.to_be_bytes());
    if text[0] == PING {
        out.extend(now.to_be_bytes());
    } else {
        out.extend(&text[1..9]);
        let audio = &text[28..];
        let padded = (audio.len() / 16 + 1) * 16;
        out.extend(((16 + padded) as i32).to_be_bytes());
        let iv = rand::random::<[u8; 16]>();
        out.extend(iv);
        let start = out.len();
        out.extend(audio);
        out.resize(start + padded, 0);
        cbc::Encryptor::<Aes128>::new(key.into(), (&iv).into())
            .encrypt_padded_mut::<Pkcs7>(&mut out[start..], audio.len())
            .expect("one block reserved for padding");
        out.extend(&text[9..28]);
    }
    out
}

pub fn activation(config: &Config, line: Line, register: bool) -> Vec<u8> {
    let mut out = vec![if register { 19 } else { 20 }];
    if register {
        write_activation(&mut out, config, line);
    } else {
        put_uuid(&mut out, line.ids().0);
    }
    out
}

fn write_activation(out: &mut Vec<u8>, config: &Config, line: Line) {
    line.header(out, "microphone");
    let max = match line {
        Proximity => config.max_voice_distance as i16,
        Priority => config.priority_distance,
        _ => 0,
    };
    if max > 0 {
        out.extend(2i32.to_be_bytes());
        out.extend((-1i32).to_be_bytes());
        out.extend(i32::from(max).to_be_bytes());
    } else {
        out.extend(0i32.to_be_bytes());
    }
    let default = if line == Priority { config.priority_default_distance } else { max };
    out.extend(i32::from(default).to_be_bytes());
    out.extend([(!line.direct()).into(), matches!(line, Proximity | Groups).into(), 0, 0]);
    out.extend(line.weight().to_be_bytes());
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn public_voice_address_overrides_only_the_given_parts() {
        for (address, host, port) in [
            ("", "0.0.0.0", 24454),
            ("5000", "0.0.0.0", 5000),
            ("voice.example.org:24455", "voice.example.org", 24455),
            ("[2001:db8::1]:4000", "2001:db8::1", 4000),
            ("2001:db8::1", "2001:db8::1", 24454),
        ] {
            let config = Config { voice_host: address.into(), ..Config::default() };
            let bytes = connection(123, &config);
            let mut r = Reader(&bytes[17..]);
            assert_eq!(string(&mut r, 255), Some(host));
            assert_eq!(r.i32(), Some(port));
        }
    }

    #[test]
    fn voice_requires_a_complete_mono_frame_and_known_activation() {
        let mut frame = datagram(12, &[7; 16], &sound(1, 25, 16, &[9; MAX_AUDIO]));
        let tail = frame.len() - 19;
        assert!(read_udp(&frame).is_none());
        frame[4] = 2;
        frame[tail..tail + 16].copy_from_slice(&Proximity.ids().0.to_be_bytes());
        frame[tail + 16..].copy_from_slice(&[0, 16, 0]);
        for len in 0..frame.len() {
            assert!(read_udp(&frame[..len]).is_none());
        }
        let (12, Packet::Voice { number: 25, line: Proximity, distance: 16, sealed }) = read_udp(&frame).unwrap() else { panic!() };
        assert_eq!(decrypt(&[7; 16], sealed).unwrap(), [9; MAX_AUDIO]);
        frame[tail + 18] = 1;
        assert!(read_udp(&frame).is_none());
        frame[tail + 18] = 0;
        frame[tail] ^= 1;
        assert!(read_udp(&frame).is_none());
    }

    #[test]
    fn distance_updates_are_bounded_and_specific_to_proximity() {
        let mut data = vec![13, 0, 0, 0, 2];
        for line in [Priority, Proximity] {
            put_uuid(&mut data, line.ids().0);
            data.extend((if line == Priority { 96i32 } else { 12 }).to_be_bytes());
        }
        assert!(matches!(request(&data), Some(Request::Distance(12))));
        data.push(0);
        assert!(request(&data).is_none());
        for packet in [&[10, 0, 0, 0, 0, 0, 0][..], &[11], &[13, 255, 255, 255, 255], &[15], &[5, 0, 33]] {
            assert!(request(packet).is_none());
        }
    }
}
