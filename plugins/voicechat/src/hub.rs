//! Who is in the voice chat, which groups there are, and who hears whom. The game's side and the
//! voice thread share one [`Hub`] behind a lock. It does no I/O: it gives back the datagrams and
//! payloads to send.

use std::{
    collections::{BTreeMap, HashMap},
    net::SocketAddr,
    sync::Arc,
    time::{Duration, Instant},
};

use hmac::{Hmac, Mac};
use sha2::Sha256;
use subtle::ConstantTimeEq;

use calcite_nbt::Tag;

use crate::{
    config::Config,
    wire::{self, Cipher, GroupKind, Heard, Protocol, Request, Said, State},
};

/// The most datagrams a client may send in a second, over [`WINDOW`] seconds. A microphone sends
/// 50 and a connection test 20.
const DATAGRAMS: u32 = 100;
/// The most payloads a client may send in a second, over [`WINDOW`] seconds.
const PAYLOADS: u32 = 16;
const WINDOW: u32 = 5;
/// A client that hasn't answered for this many keep-alives is gone.
const MISSED: u32 = 10;
/// The first wait before a client that hasn't used its key is welcomed again. Each wait after it is
/// twice as long, for [`WELCOMES`] of them.
const WELCOME_AGAIN: Duration = Duration::from_secs(1);
const WELCOMES: u32 = 5;
/// How long a player isn't told again that they may not speak or listen.
const REMIND: Duration = Duration::from_secs(30);

const TEST_PINGS: u32 = 100;
const TEST_EVERY: Duration = Duration::from_millis(50);
const TEST_WAIT: Duration = Duration::from_secs(1);

/// A datagram to send, not encrypted yet, as that's done without the lock.
pub struct Outgoing {
    pub to: SocketAddr,
    pub cipher: Arc<Cipher>,
    pub text: Arc<[u8]>,
}

/// Where a player is.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct Place {
    pub world: u64,
    pub at: [f64; 3],
    pub spectator: bool,
}

/// Lets through so many a second, with some to spare for a burst.
struct Limiter {
    left: f64,
    rate: f64,
    last: Instant,
}

impl Limiter {
    fn new(rate: u32, now: Instant) -> Limiter {
        Limiter { left: f64::from(rate * WINDOW), rate: rate.into(), last: now }
    }

    fn allow(&mut self, now: Instant) -> bool {
        let passed = now.saturating_duration_since(self.last).as_secs_f64();
        self.last = now;
        self.left = (self.left + passed * self.rate).min(self.rate * f64::from(WINDOW));
        let ok = self.left >= 1.0;
        if ok {
            self.left -= 1.0;
        }
        ok
    }
}

/// What a client was given to encrypt with, until it's given another.
struct Session {
    id: u128,
    key: [u8; 16],
    cipher: Arc<Cipher>,
    /// Whether the client has used the key, so it has it.
    used: bool,
    /// How often the client was welcomed again, and when it's next.
    again: u32,
    next: Option<Instant>,
}

/// A client that has shown it can be reached at an address.
struct Link {
    address: SocketAddr,
    /// When it last answered a keep-alive.
    alive: Instant,
    limiter: Limiter,
}

struct Person {
    handle: u64,
    name: String,
    place: Place,
    /// What the player's client speaks, once it has asked for a session.
    protocol: Option<Protocol>,
    muted: bool,
    disabled: bool,
    may_speak: bool,
    may_listen: bool,
    group: Option<u128>,
    session: Option<Session>,
    link: Option<Link>,
    payloads: Limiter,
    reminded: Option<Instant>,
}

impl Person {
    fn state(&self, player: u128) -> State {
        State {
            player,
            name: self.name.clone(),
            muted: self.muted,
            may_speak: self.may_speak,
            disabled: self.disabled,
            may_listen: self.may_listen,
            connected: self.link.is_some(),
            group: self.group,
        }
    }

    /// Gives the client a new key, which ends the connection it had.
    fn renew(&mut self, player: u128) -> u128 {
        // Clients of protocol 20 name themselves by their player's UUID.
        let id = if self.protocol == Some(Protocol::V20) { player } else { rand::random() };
        let key = rand::random();
        self.session = Some(Session { id, key, cipher: Arc::new(Cipher::new(&key)), used: false, again: 0, next: None });
        self.link = None;
        id
    }
}

pub struct Group {
    pub name: String,
    pub password: Option<String>,
    pub kind: GroupKind,
}

/// Something to tell the client of one player or of everyone, in order.
enum Letter {
    State(u128),
    States,
    Removed(u128),
    Group(u128),
    GroupRemoved(u128),
    Joined { group: Option<u128>, wrong_password: bool },
    Secret,
}

/// What the game's side has to say in chat or over the hotbar.
#[derive(Debug, PartialEq)]
pub enum Notice {
    MayNotSpeak,
    MayNotListen,
    MayNotGroup,
}

/// How a connection test went.
#[derive(Debug, PartialEq)]
pub enum Tested {
    Left,
    Done { sent: u32, received: u32, average: Duration },
}

struct Test {
    asked_by: Option<u64>,
    sent: u32,
    received: u32,
    total: Duration,
    waiting: HashMap<u128, Instant>,
    last: Option<Instant>,
}

pub struct Payload {
    pub player: u64,
    pub channel: &'static str,
    pub data: Arc<[u8]>,
}

/// A payload's channel and data.
type Written = (&'static str, Arc<[u8]>);

/// What a player had before the plugin was loaded again.
struct Remembered {
    protocol: Protocol,
    muted: bool,
    disabled: bool,
    group: Option<u128>,
}

pub struct Hub {
    pub config: Config,
    people: HashMap<u128, Person>,
    handles: HashMap<u64, u128>,
    /// The player of each session.
    sessions: HashMap<u128, u128>,
    groups: BTreeMap<u128, Group>,
    remembered: HashMap<u128, Remembered>,
    letters: Vec<(Option<u128>, Letter)>,
    tests: HashMap<u128, Test>,
    nonce_key: [u8; 32],
    next_keep_alive: Option<Instant>,
    pub notices: Vec<(u64, Notice)>,
    /// Finished tests: who asked, or none for the console, who was tested, and how it went.
    pub tested: Vec<(Option<u64>, String, Tested)>,
    /// Lines for the server's log. `true` is a warning.
    pub log: Vec<(bool, String)>,
}

impl Hub {
    pub fn new(config: Config) -> Hub {
        Hub {
            config,
            people: HashMap::new(),
            handles: HashMap::new(),
            sessions: HashMap::new(),
            groups: BTreeMap::new(),
            remembered: HashMap::new(),
            letters: Vec::new(),
            tests: HashMap::new(),
            nonce_key: rand::random(),
            next_keep_alive: None,
            notices: Vec::new(),
            tested: Vec::new(),
            log: Vec::new(),
        }
    }

    // ---- players ----

    pub fn join(&mut self, player: u128, handle: u64, name: String, now: Instant) {
        // A client's first payload may come before the server says its player joined.
        if self.handles.get(&handle) == Some(&player) {
            return;
        }
        if let Some(old) = self.people.remove(&player) {
            self.forget(player, &old);
        }
        let old = self.remembered.remove(&player);
        self.handles.insert(handle, player);
        self.people.insert(
            player,
            Person {
                handle,
                name,
                place: Place::default(),
                protocol: old.as_ref().map(|old| old.protocol),
                muted: old.as_ref().is_some_and(|old| old.muted),
                disabled: old.as_ref().is_some_and(|old| old.disabled),
                may_speak: true,
                may_listen: true,
                group: old.as_ref().and_then(|old| old.group).filter(|group| self.groups.contains_key(group)),
                session: None,
                link: None,
                payloads: Limiter::new(PAYLOADS, now),
                reminded: None,
            },
        );
        self.letters.push((None, Letter::State(player)));
        if old.is_some() {
            self.welcome(player);
        }
    }

    pub fn leave(&mut self, handle: u64) {
        let Some(player) = self.handles.get(&handle).copied() else { return };
        if let Some(person) = self.people.remove(&player) {
            self.forget(player, &person);
            self.letters.push((None, Letter::Removed(player)));
            self.drop_empty_groups();
        }
    }

    fn forget(&mut self, player: u128, person: &Person) {
        self.handles.remove(&person.handle);
        if let Some(session) = &person.session {
            self.sessions.remove(&session.id);
        }
        self.end_test(player, &person.name, Tested::Left);
    }

    pub fn player(&self, handle: u64) -> Option<u128> {
        self.handles.get(&handle).copied()
    }

    /// Whether the player's client has the mod, in a version the plugin speaks with.
    pub fn has_mod(&self, handle: u64) -> bool {
        self.person(handle).is_some_and(|person| person.protocol.is_some())
    }

    fn person(&self, handle: u64) -> Option<&Person> {
        self.people.get(self.handles.get(&handle)?)
    }

    pub fn handles(&self) -> Vec<u64> {
        self.handles.keys().copied().collect()
    }

    pub fn place(&mut self, handle: u64, place: Place) {
        if let Some(person) = self.handles.get(&handle).and_then(|player| self.people.get_mut(player)) {
            person.place = place;
        }
    }

    pub fn permit(&mut self, handle: u64, may_speak: bool, may_listen: bool) {
        let Some(player) = self.handles.get(&handle).copied() else { return };
        let Some(person) = self.people.get_mut(&player) else { return };
        if (person.may_speak, person.may_listen) != (may_speak, may_listen) {
            (person.may_speak, person.may_listen) = (may_speak, may_listen);
            self.letters.push((None, Letter::State(player)));
        }
    }

    /// Whether a client may have another payload read.
    pub fn admits(&mut self, handle: u64, now: Instant) -> bool {
        self.handles.get(&handle).and_then(|player| self.people.get_mut(player)).is_some_and(|person| person.payloads.allow(now))
    }

    /// Starts the voice chat with a client that asked for it, or gives false for a version the
    /// plugin doesn't speak.
    pub fn greet(&mut self, handle: u64, version: i32) -> bool {
        let Some(player) = self.player(handle) else { return true };
        let Some(person) = self.people.get_mut(&player) else { return true };
        person.protocol = Protocol::of(version);
        if person.protocol.is_none() {
            return false;
        }
        self.welcome(player);
        true
    }

    /// Tells a client all there is and gives it a new session.
    fn welcome(&mut self, player: u128) {
        self.inform(player);
        self.renew(player);
    }

    fn inform(&mut self, player: u128) {
        self.letters.push((Some(player), Letter::States));
        self.letters.extend(self.groups.keys().map(|&group| (Some(player), Letter::Group(group))));
    }

    /// Welcomes clients again that haven't used their key. The mod asks for it before Fabric has
    /// told the server which channels the client reads, and until then the server drops what's
    /// sent on them without saying so.
    fn welcome_again(&mut self, now: Instant) {
        let mut due = Vec::new();
        for (&player, person) in &mut self.people {
            let Some(session) = person.session.as_mut().filter(|session| !session.used && session.again < WELCOMES) else { continue };
            let next = *session.next.get_or_insert(now + WELCOME_AGAIN);
            if now >= next {
                session.again += 1;
                session.next = Some(now + WELCOME_AGAIN * 2u32.pow(session.again));
                due.push(player);
            }
        }
        for player in due {
            self.inform(player);
            self.letters.push((Some(player), Letter::Secret));
        }
    }

    fn renew(&mut self, player: u128) {
        let Some(person) = self.people.get_mut(&player) else { return };
        if let Some(old) = &person.session {
            self.sessions.remove(&old.id);
        }
        let connected = person.link.is_some();
        let id = person.renew(player);
        self.sessions.insert(id, player);
        self.letters.push((Some(player), Letter::Secret));
        if connected {
            self.letters.push((None, Letter::State(player)));
        }
    }

    // ---- groups ----

    pub fn request(&mut self, handle: u64, request: Request, may_group: bool) {
        let Some(player) = self.player(handle) else { return };
        let Some(person) = self.people.get_mut(&player).filter(|person| person.protocol.is_some()) else { return };
        match request {
            Request::Secret(_) => {}
            Request::State { muted, disabled } => {
                if (person.muted, person.disabled) != (muted, disabled) {
                    (person.muted, person.disabled) = (muted, disabled);
                    self.letters.push((None, Letter::State(player)));
                }
            }
            Request::Leave => self.leave_group(handle),
            Request::Create { .. } | Request::Join { .. } if !self.config.enable_groups => {}
            Request::Create { .. } | Request::Join { .. } if !may_group => self.notices.push((handle, Notice::MayNotGroup)),
            Request::Create { name, password, kind } => {
                if !name_fits(&name) || password.as_deref().is_some_and(|word| !password_fits(word)) {
                    return;
                }
                let id = rand::random();
                self.groups.insert(id, Group { name, password, kind });
                self.letters.push((None, Letter::Group(id)));
                self.set_group(player, Some(id));
            }
            Request::Join { group, password } => {
                self.join_group(handle, group, password.as_deref());
            }
        }
    }

    /// Gives false where the group isn't there or the password is wrong.
    pub fn join_group(&mut self, handle: u64, id: u128, password: Option<&str>) -> bool {
        let (Some(player), Some(group)) = (self.player(handle), self.groups.get(&id)) else { return false };
        if self.people.get(&player).is_some_and(|person| person.group == Some(id)) {
            return true;
        }
        if let Some(want) = &group.password
            && !bool::from(want.as_bytes().ct_eq(password.unwrap_or_default().as_bytes()))
        {
            self.letters.push((Some(player), Letter::Joined { group: None, wrong_password: true }));
            return false;
        }
        self.set_group(player, Some(id));
        true
    }

    pub fn leave_group(&mut self, handle: u64) {
        if let Some(player) = self.player(handle) {
            self.set_group(player, None);
        }
    }

    fn set_group(&mut self, player: u128, group: Option<u128>) {
        let Some(person) = self.people.get_mut(&player) else { return };
        if person.group != group {
            person.group = group;
            self.letters.push((None, Letter::State(player)));
        }
        self.letters.push((Some(player), Letter::Joined { group, wrong_password: false }));
        self.drop_empty_groups();
    }

    fn drop_empty_groups(&mut self) {
        let used = |id: &u128| self.people.values().any(|person| person.group == Some(*id)) || self.remembered.values().any(|old| old.group == Some(*id));
        let empty: Vec<u128> = self.groups.keys().copied().filter(|id| !used(id)).collect();
        for id in empty {
            self.groups.remove(&id);
            self.letters.push((None, Letter::GroupRemoved(id)));
        }
    }

    pub fn group_of(&self, handle: u64) -> Option<(u128, &Group)> {
        let id = self.person(handle)?.group?;
        Some((id, self.groups.get(&id)?))
    }

    pub fn groups(&self) -> impl Iterator<Item = (u128, &Group)> {
        self.groups.iter().map(|(&id, group)| (id, group))
    }

    // ---- payloads ----

    /// The payloads that are due, in order.
    pub fn payloads(&mut self) -> Vec<Payload> {
        let mut out = Vec::new();
        for (to, letter) in std::mem::take(&mut self.letters) {
            // Those to everyone are the same bytes for each client of one protocol.
            let mut made: [Option<Option<Written>>; 2] = [None, None];
            let one = to.and_then(|player| Some((player, self.people.get(&player)?)));
            let all = self.people.iter().filter(|_| to.is_none()).map(|(&player, person)| (player, person));
            for (player, person) in one.into_iter().chain(all) {
                let Some(protocol) = person.protocol else { continue };
                let made = &mut made[usize::from(protocol == Protocol::V21)];
                if let Some((channel, data)) = made.get_or_insert_with(|| self.write(&letter, player, protocol)) {
                    out.push(Payload { player: person.handle, channel, data: data.clone() });
                }
            }
        }
        out
    }

    fn write(&self, letter: &Letter, reader: u128, protocol: Protocol) -> Option<Written> {
        let (channel, data) = match *letter {
            Letter::State(player) => {
                let mut out = Vec::new();
                wire::put_state(&mut out, &self.people.get(&player)?.state(player), protocol);
                ("voicechat:state", out)
            }
            Letter::States => {
                let all: Vec<State> = self.people.iter().map(|(&player, person)| person.state(player)).collect();
                ("voicechat:states", wire::states(&all, protocol))
            }
            Letter::Removed(player) => ("voicechat:remove_state", player.to_be_bytes().to_vec()),
            Letter::Group(id) => {
                let group = self.groups.get(&id)?;
                ("voicechat:add_group", wire::group(id, &group.name, group.password.is_some(), group.kind))
            }
            Letter::GroupRemoved(id) => ("voicechat:remove_group", id.to_be_bytes().to_vec()),
            Letter::Joined { group, wrong_password } => ("voicechat:joined_group", wire::joined(group, wrong_password)),
            Letter::Secret => {
                let session = self.people.get(&reader)?.session.as_ref()?;
                ("voicechat:secret", wire::secret(protocol, &session.key, session.id, reader, &self.config))
            }
        };
        Some((channel, data.into()))
    }

    // ---- voice ----

    /// The key of the client that names itself `session`.
    pub fn cipher(&self, session: u128) -> Option<Arc<Cipher>> {
        let player = self.sessions.get(&session)?;
        Some(self.people.get(player)?.session.as_ref()?.cipher.clone())
    }

    /// Takes what `cipher` opened, and gives what it makes the server send.
    pub fn hear(&mut self, session: u128, cipher: &Arc<Cipher>, from: SocketAddr, text: &[u8], now: Instant) -> Vec<Outgoing> {
        let Some(&player) = self.sessions.get(&session) else { return Vec::new() };
        let Some(said) = wire::read_said(text) else { return Vec::new() };
        let nonce = if matches!(said, Said::Authenticate | Said::Check(_)) { self.nonce(session, from) } else { [0; 16] };
        let Some(person) = self.people.get_mut(&player) else { return Vec::new() };
        // The session may have been replaced while the lock was free.
        let Some(session) = person.session.as_mut().filter(|session| Arc::ptr_eq(&session.cipher, cipher)) else { return Vec::new() };
        session.used = true;
        let old = person.protocol == Some(Protocol::V20);
        let answer = |text: Vec<u8>| vec![Outgoing { to: from, cipher: cipher.clone(), text: text.into() }];
        match said {
            Said::Authenticate => return answer(wire::authenticated(if old { &[] } else { &nonce })),
            Said::Check(given) => {
                if !old && !bool::from(given.ct_eq(&nonce)) {
                    return Vec::new();
                }
                match &person.link {
                    Some(link) if link.address != from => return Vec::new(),
                    Some(_) => {}
                    None => {
                        person.link = Some(Link { address: from, alive: now, limiter: Limiter::new(DATAGRAMS, now) });
                        self.log.push((false, format!("{} is connected to voice chat", person.name)));
                        self.letters.push((None, Letter::State(player)));
                    }
                }
                return answer(wire::CHECKED.to_vec());
            }
            _ => {}
        }
        let Some(link) = person.link.as_mut().filter(|link| link.address == from) else { return Vec::new() };
        if !link.limiter.allow(now) {
            return Vec::new();
        }
        match said {
            Said::KeepAlive => {
                link.alive = now;
                if !person.may_listen {
                    self.remind(player, Notice::MayNotListen, now);
                }
            }
            Said::Pong(id) => {
                if let Some(test) = self.tests.get_mut(&player)
                    && let Some(sent) = test.waiting.remove(&id)
                {
                    test.received += 1;
                    test.total += now.saturating_duration_since(sent);
                }
            }
            Said::Microphone { audio, number, whispering } => {
                if !person.may_speak {
                    self.remind(player, Notice::MayNotSpeak, now);
                } else if person.may_listen {
                    return self.speak(player, audio, number, whispering);
                }
            }
            Said::Authenticate | Said::Check(_) => {}
        }
        Vec::new()
    }

    /// A client of protocol 21 says itself that its player may not speak or listen.
    fn remind(&mut self, player: u128, notice: Notice, now: Instant) {
        let Some(person) = self.people.get_mut(&player) else { return };
        if person.protocol == Some(Protocol::V20) && person.reminded.is_none_or(|last| now.saturating_duration_since(last) >= REMIND) {
            person.reminded = Some(now);
            self.notices.push((person.handle, notice));
        }
    }

    /// The nonce for a client at `address`: one only this server can make, so whoever sends it
    /// back from there has received it there.
    fn nonce(&self, session: u128, address: SocketAddr) -> [u8; 16] {
        let mut mac = Hmac::<Sha256>::new_from_slice(&self.nonce_key).expect("HMAC takes a key of any size");
        mac.update(&session.to_be_bytes());
        mac.update(address.to_string().as_bytes());
        mac.finalize().into_bytes()[..16].try_into().expect("SHA-256 gives 32 bytes")
    }

    /// Passes on what a player says to everyone who hears it.
    fn speak(&self, speaker: u128, audio: &[u8], number: i64, whispering: bool) -> Vec<Outgoing> {
        let Some(from) = self.people.get(&speaker) else { return Vec::new() };
        let mut out = Vec::new();
        let mut send = |person: &Person, text: &Arc<[u8]>| {
            if let (Some(link), Some(session)) = (&person.link, &person.session)
                && !person.disabled
                && person.may_listen
            {
                out.push(Outgoing { to: link.address, cipher: session.cipher.clone(), text: text.clone() });
            }
        };
        if from.group.is_some() {
            let text: Arc<[u8]> = wire::sound(speaker, audio, number, Heard::Group).into();
            self.people.iter().filter(|&(&player, person)| player != speaker && person.group == from.group).for_each(|(_, person)| send(person, &text));
            if from.group.and_then(|id| self.groups.get(&id)).is_some_and(|group| group.kind != GroupKind::Open) {
                return out;
            }
        }
        let place = from.place;
        let distance = if whispering { self.config.whisper_distance } else { self.config.max_voice_distance };
        let heard = if place.spectator && self.config.spectator_interaction {
            Heard::Place { at: [place.at[0], place.at[1] + 1.62, place.at[2]], distance: distance as f32 }
        } else {
            Heard::Player { distance: distance as f32, whispering }
        };
        let text: Arc<[u8]> = wire::sound(speaker, audio, number, heard).into();
        let range = self.config.range(distance);
        for (&player, person) in &self.people {
            let near = person.place.world == place.world && (0..3).map(|axis| (person.place.at[axis] - place.at[axis]).powi(2)).sum::<f64>() <= range * range;
            let member = from.group.is_some() && person.group == from.group;
            let apart = person.group.and_then(|id| self.groups.get(&id)).is_some_and(|group| group.kind == GroupKind::Isolated);
            let unseen = place.spectator && !person.place.spectator && !self.config.spectator_interaction;
            if player != speaker && near && !member && !apart && !unseen {
                send(person, &text);
            }
        }
        out
    }

    /// What's due by the clock: welcomes, keep-alives, clients that are gone and connection tests.
    pub fn tick(&mut self, now: Instant) -> Vec<Outgoing> {
        self.welcome_again(now);
        let mut out = self.test(now);
        if self.next_keep_alive.is_some_and(|next| now < next) {
            return out;
        }
        let every = Duration::from_millis(self.config.keep_alive as u64);
        self.next_keep_alive = Some(now + every);
        let text: Arc<[u8]> = wire::KEEP_ALIVE.as_slice().into();
        let mut gone = Vec::new();
        for (&player, person) in &self.people {
            let (Some(link), Some(session)) = (&person.link, &person.session) else { continue };
            if now.saturating_duration_since(link.alive) >= every * MISSED {
                gone.push(player);
            } else {
                out.push(Outgoing { to: link.address, cipher: session.cipher.clone(), text: text.clone() });
            }
        }
        for player in gone {
            self.log.push((false, format!("{} stopped answering on voice chat and is connected anew", self.people[&player].name)));
            self.renew(player);
        }
        out
    }

    // ---- connection tests ----

    /// Whether a client is in the voice chat now, with its connection checked.
    pub fn is_connected(&self, handle: u64) -> bool {
        self.person(handle).is_some_and(|person| person.link.is_some())
    }

    /// Gives false where the player is being tested already.
    pub fn start_test(&mut self, handle: u64, asked_by: Option<u64>) -> bool {
        let Some(player) = self.player(handle) else { return false };
        if self.tests.contains_key(&player) {
            return false;
        }
        self.tests.insert(player, Test { asked_by, sent: 0, received: 0, total: Duration::ZERO, waiting: HashMap::new(), last: None });
        true
    }

    pub fn is_testing(&self) -> bool {
        !self.tests.is_empty()
    }

    fn end_test(&mut self, player: u128, name: &str, how: Tested) {
        if let Some(test) = self.tests.remove(&player) {
            self.tested.push((test.asked_by, name.to_owned(), how));
        }
    }

    fn test(&mut self, now: Instant) -> Vec<Outgoing> {
        let mut out = Vec::new();
        let mut ended = Vec::new();
        for (&player, test) in &mut self.tests {
            let Some(person) = self.people.get(&player) else { continue };
            let (Some(link), Some(session)) = (&person.link, &person.session) else {
                ended.push((player, person.name.clone(), Tested::Left));
                continue;
            };
            let since = test.last.map_or(Duration::MAX, |last| now.saturating_duration_since(last));
            if test.sent < TEST_PINGS {
                if since >= TEST_EVERY {
                    let id = rand::random();
                    test.waiting.insert(id, now);
                    test.last = Some(now);
                    test.sent += 1;
                    out.push(Outgoing { to: link.address, cipher: session.cipher.clone(), text: wire::ping(id, 0).into() });
                }
            } else if test.waiting.is_empty() || since >= TEST_WAIT {
                let average = test.total.checked_div(test.received).unwrap_or_default();
                ended.push((player, person.name.clone(), Tested::Done { sent: test.sent, received: test.received, average }));
            }
        }
        for (player, name, how) in ended {
            self.end_test(player, &name, how);
        }
        out
    }

    // ---- a reload or a hot restart ----

    /// What the next instance needs to go on with the same players and groups.
    pub fn save(&self) -> Tag {
        let id = |id: u128| Tag::Longs(vec![(id >> 64) as i64, id as i64]);
        let players = self.people.iter().filter_map(|(&player, person)| {
            let mut entry = vec![
                ("player".to_owned(), id(player)),
                ("protocol".to_owned(), Tag::Int(person.protocol?.number())),
                ("muted".to_owned(), Tag::Byte(person.muted.into())),
                ("disabled".to_owned(), Tag::Byte(person.disabled.into())),
            ];
            entry.extend(person.group.map(|group| ("group".to_owned(), id(group))));
            Some(Tag::Map(entry))
        });
        let groups = self.groups.iter().map(|(&group, value)| {
            let mut entry = vec![("id".to_owned(), id(group)), ("name".to_owned(), Tag::str(&value.name)), ("kind".to_owned(), Tag::Int(value.kind.number().into()))];
            entry.extend(value.password.as_ref().map(|word| ("password".to_owned(), Tag::str(word))));
            Tag::Map(entry)
        });
        Tag::map([("players", Tag::List(players.collect())), ("groups", Tag::List(groups.collect()))])
    }

    /// Takes up what [`Hub::save`] gave, for the players who are there when they next join.
    pub fn restore(&mut self, saved: &Tag) {
        let list = |name| if let Some(Tag::List(items)) = saved.get(name) { items.as_slice() } else { &[] };
        let id = |entry: &Tag, name| match entry.get(name) {
            Some(Tag::Longs(halves)) if halves.len() == 2 => Some(u128::from(halves[0] as u64) << 64 | u128::from(halves[1] as u64)),
            _ => None,
        };
        for entry in list("groups") {
            if let (Some(group), Some(name)) = (id(entry, "id"), entry.text("name")) {
                let kind = GroupKind::of(entry.int("kind").unwrap_or(0) as i16);
                self.groups.insert(group, Group { name: name.to_owned(), password: entry.text("password").map(str::to_owned), kind });
            }
        }
        for entry in list("players") {
            if let (Some(player), Some(protocol)) = (id(entry, "player"), entry.int("protocol").and_then(|version| Protocol::of(version as i32))) {
                let on = |name| entry.int(name) == Some(1);
                self.remembered.insert(player, Remembered { protocol, muted: on("muted"), disabled: on("disabled"), group: id(entry, "group") });
            }
        }
    }

    /// Forgets those who haven't come back since [`Hub::restore`], and groups that were theirs.
    pub fn settle(&mut self) {
        self.remembered.clear();
        self.drop_empty_groups();
    }
}

/// Characters that don't show or that change how the text around them is laid out.
fn is_hidden(c: char) -> bool {
    c.is_control()
        || matches!(c, '\u{AD}' | '\u{600}'..='\u{605}' | '\u{61C}' | '\u{6DD}' | '\u{70F}' | '\u{180E}' | '\u{200B}'..='\u{200F}' | '\u{2028}'..='\u{202E}'
            | '\u{2060}'..='\u{206F}' | '\u{E000}'..='\u{F8FF}' | '\u{FEFF}' | '\u{FFF0}'..='\u{FFFB}' | '\u{E0000}'..='\u{10FFFF}')
}

fn name_fits(name: &str) -> bool {
    name.chars().next().is_some_and(|first| !first.is_whitespace()) && !name.contains(is_hidden)
}

fn password_fits(password: &str) -> bool {
    !password.is_empty() && !password.contains(is_hidden)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::wire::Reader;

    /// A client as the hub sees it, with its own idea of its session.
    struct Client {
        handle: u64,
        session: u128,
        cipher: Arc<Cipher>,
        address: SocketAddr,
        got: Vec<(&'static str, Arc<[u8]>)>,
    }

    struct Table {
        hub: Hub,
        now: Instant,
        clients: Vec<Client>,
    }

    fn uuid(handle: u64) -> u128 {
        u128::from(handle) << 64 | 0xABC
    }

    fn mic(number: i64, whispering: bool) -> Vec<u8> {
        let mut out = vec![1];
        wire::put_bytes(&mut out, b"opus");
        out.extend(number.to_be_bytes());
        out.push(whispering.into());
        out
    }

    impl Table {
        fn new(settings: &str) -> Table {
            Table { hub: Hub::new(Config::read(settings).unwrap()), now: Instant::now(), clients: Vec::new() }
        }

        /// Joins and connects a client of `version` at a place on the x axis. It's client number
        /// `handle - 1`.
        fn add(&mut self, version: i32, x: f64) -> u64 {
            let handle = self.clients.len() as u64 + 1;
            let address = SocketAddr::from(([127, 0, 0, 1], 1000 + handle as u16));
            self.clients.push(Client { handle, session: 0, cipher: Arc::new(Cipher::new(&[0; 16])), address, got: Vec::new() });
            self.hub.join(uuid(handle), handle, format!("P{handle}"), self.now);
            self.at(handle, 1, x);
            assert!(self.hub.greet(handle, version));
            self.deliver();
            self.connect(handle);
            handle
        }

        fn at(&mut self, handle: u64, world: u64, x: f64) {
            self.hub.place(handle, Place { world, at: [x, 64.0, 0.0], spectator: false });
        }

        /// Hands out the payloads that are due, and has clients take up new sessions.
        fn deliver(&mut self) {
            for payload in self.hub.payloads() {
                let Some(client) = self.clients.iter_mut().find(|client| client.handle == payload.player) else { continue };
                if payload.channel == "voicechat:secret" {
                    let new = self.hub.people[&uuid(client.handle)].protocol == Some(Protocol::V21);
                    let mut r = Reader(&payload.data);
                    client.cipher = Arc::new(Cipher::new(r.take(16).unwrap().try_into().unwrap()));
                    client.session = if new { r.uuid().unwrap() } else { uuid(client.handle) };
                }
                client.got.push((payload.channel, payload.data));
            }
        }

        fn says(&mut self, handle: u64, text: &[u8]) -> Vec<Outgoing> {
            let client = &self.clients[handle as usize - 1];
            self.says_from(handle, client.address, text)
        }

        fn says_from(&mut self, handle: u64, address: SocketAddr, text: &[u8]) -> Vec<Outgoing> {
            let session = self.clients[handle as usize - 1].session;
            let Some(cipher) = self.hub.cipher(session) else { return Vec::new() };
            self.hub.hear(session, &cipher, address, text, self.now)
        }

        fn connect(&mut self, handle: u64) {
            let answer = self.says(handle, &[5]);
            assert_eq!(answer[0].text[0], 6);
            let check = [&[9], &answer[0].text[1..]].concat();
            assert_eq!(&*self.says(handle, &check)[0].text, [10]);
            assert!(self.hub.is_connected(handle));
            self.deliver();
        }

        /// Who hears a player speak, and by which kind of packet, by client.
        fn heard(&mut self, speaker: u64, whispering: bool) -> Vec<(u64, u8)> {
            let mut heard: Vec<(u64, u8)> = self
                .says(speaker, &mic(1, whispering))
                .iter()
                .map(|out| {
                    let client = self.clients.iter().find(|client| client.address == out.to).unwrap();
                    assert_eq!(client.cipher.open(&out.cipher.datagram(&out.text)[2..]).or_else(|| client.cipher.open(&out.cipher.datagram(&out.text)[3..])).as_deref(), Some(&*out.text));
                    (client.handle, out.text[0])
                })
                .collect();
            heard.sort_unstable();
            heard
        }

        fn create(&mut self, handle: u64, name: &str, password: Option<&str>, kind: GroupKind) -> u128 {
            self.hub.request(handle, Request::Create { name: name.into(), password: password.map(str::to_owned), kind }, true);
            self.deliver();
            self.hub.group_of(handle).unwrap().0
        }

        fn last(&self, handle: u64, channel: &str) -> Option<&[u8]> {
            self.clients[handle as usize - 1].got.iter().rev().find(|(name, _)| *name == channel).map(|(_, data)| &**data)
        }
    }

    #[test]
    fn players_are_heard_as_far_as_they_speak() {
        let mut table = Table::new("");
        let (near, edge, far) = (table.add(20, 0.0), table.add(21, 48.0), table.add(20, 49.5));
        assert_eq!(table.heard(near, false), [(edge, 2)]);
        assert_eq!(table.heard(edge, false), [(near, 2), (far, 2)]);
        assert_eq!(table.heard(near, true), []);
        table.at(edge, 1, 24.0);
        assert_eq!(table.heard(near, true), [(edge, 2)]);
        table.at(edge, 2, 0.0);
        assert_eq!(table.heard(near, false), []);
    }

    #[test]
    fn the_range_audio_is_sent_in_can_differ() {
        let mut table = Table::new("broadcast_range = 100.0");
        let (a, b) = (table.add(20, 0.0), table.add(20, 90.0));
        assert_eq!(table.heard(a, false), [(b, 2)]);
    }

    #[test]
    fn groups_hear_as_their_kind_says() {
        for (kind, member_out, outsider_out) in [
            // Who hears a member, and who hears the outsider.
            (GroupKind::Normal, vec![(2, 3)], vec![(1, 2), (2, 2)]),
            (GroupKind::Open, vec![(2, 3), (3, 2)], vec![(1, 2), (2, 2)]),
            (GroupKind::Isolated, vec![(2, 3)], vec![]),
        ] {
            let mut table = Table::new("");
            let (a, b, outsider) = (table.add(20, 0.0), table.add(21, 5.0), table.add(20, 10.0));
            let id = table.create(a, "Ours", None, kind);
            assert!(table.hub.join_group(b, id, None));
            assert_eq!(table.heard(a, false), member_out, "{kind:?}");
            assert_eq!(table.heard(outsider, false), outsider_out, "{kind:?}");
            // Members hear each other from any world.
            table.at(b, 2, 9999.0);
            assert!(table.heard(a, false).contains(&(b, 3)));
        }
    }

    #[test]
    fn a_group_lasts_as_long_as_its_members() {
        let mut table = Table::new("");
        let (a, b) = (table.add(20, 0.0), table.add(21, 0.0));
        let id = table.create(a, "Ours", None, GroupKind::Normal);
        assert_eq!(table.last(b, "voicechat:add_group").unwrap()[..16], id.to_be_bytes());
        assert!(table.hub.join_group(b, id, None));
        table.hub.leave(a);
        table.deliver();
        assert_eq!(table.last(b, "voicechat:remove_state"), Some(&uuid(a).to_be_bytes()[..]));
        assert_eq!(table.last(b, "voicechat:remove_group"), None);
        table.hub.leave_group(b);
        table.deliver();
        assert_eq!(table.last(b, "voicechat:remove_group"), Some(&id.to_be_bytes()[..]));
        assert_eq!(table.hub.groups().count(), 0);
    }

    #[test]
    fn a_group_with_a_password_wants_it() {
        let mut table = Table::new("");
        let (a, b) = (table.add(20, 0.0), table.add(20, 0.0));
        let id = table.create(a, "Ours", Some("secret"), GroupKind::Normal);
        for word in [None, Some(""), Some("Secret"), Some("secret ")] {
            table.hub.request(b, Request::Join { group: id, password: word.map(str::to_owned) }, true);
            table.deliver();
            assert_eq!(table.last(b, "voicechat:joined_group"), Some(&[0, 1][..]));
        }
        assert!(table.hub.group_of(b).is_none());
        assert!(table.hub.join_group(b, id, Some("secret")));
    }

    #[test]
    fn group_requests_are_checked() {
        let mut table = Table::new("");
        let a = table.add(20, 0.0);
        for name in ["", " x", "a\u{202E}b", "a\nb"] {
            table.hub.request(a, Request::Create { name: name.into(), password: None, kind: GroupKind::Open }, true);
        }
        table.hub.request(a, Request::Create { name: "x".into(), password: Some(String::new()), kind: GroupKind::Open }, true);
        assert_eq!(table.hub.groups().count(), 0);
        table.hub.request(a, Request::Create { name: "x".into(), password: None, kind: GroupKind::Open }, false);
        assert_eq!(table.hub.notices, [(a, Notice::MayNotGroup)]);
        table.hub.config.enable_groups = false;
        table.hub.request(a, Request::Create { name: "x".into(), password: None, kind: GroupKind::Open }, true);
        assert_eq!(table.hub.groups().count(), 0);
    }

    #[test]
    fn those_who_turned_it_off_or_may_not_listen_hear_nothing() {
        let mut table = Table::new("");
        let (a, b) = (table.add(20, 0.0), table.add(20, 0.0));
        table.hub.request(b, Request::State { muted: false, disabled: true }, true);
        table.deliver();
        assert_eq!(table.last(a, "voicechat:state").unwrap()[0], 1);
        assert_eq!(table.heard(a, false), []);
        table.hub.request(b, Request::State { muted: false, disabled: false }, true);
        table.hub.permit(b, true, false);
        assert_eq!(table.heard(a, false), []);
        table.hub.permit(b, false, true);
        assert_eq!(table.heard(a, false), [(b, 2)]);
        assert_eq!(table.heard(b, false), []);
        assert_eq!(table.heard(b, false), []);
        assert_eq!(table.hub.notices, [(b, Notice::MayNotSpeak)], "told once in a while");
        table.now += REMIND;
        table.heard(b, false);
        assert_eq!(table.hub.notices.len(), 2);
    }

    #[test]
    fn spectators_are_heard_by_players_only_where_the_config_lets_them() {
        for (settings, want) in [("", vec![(3, 2)]), ("spectator_interaction = true", vec![(2, 4), (3, 4)])] {
            let mut table = Table::new(settings);
            let (a, _, c) = (table.add(20, 0.0), table.add(20, 1.0), table.add(20, 2.0));
            for spectator in [a, c] {
                table.hub.place(spectator, Place { world: 1, at: [0.0; 3], spectator: true });
            }
            table.at(2, 1, 0.0);
            table.hub.place(2, Place { world: 1, at: [0.0; 3], spectator: false });
            assert_eq!(table.heard(a, false), want);
            assert_eq!(table.heard(2, false).len(), 2, "spectators hear players");
        }
    }

    #[test]
    fn nobody_connects_from_an_address_they_cant_read_at() {
        let mut table = Table::new("");
        let a = table.add(21, 0.0);
        table.hub.renew(uuid(a));
        table.deliver();
        assert!(!table.hub.is_connected(a));
        let answer = table.says(a, &[5]);
        let check = [&[9], &answer[0].text[1..]].concat();
        let elsewhere = SocketAddr::from(([10, 0, 0, 9], 1));
        assert!(table.says_from(a, elsewhere, &check).is_empty());
        assert!(table.says(a, &[9]).is_empty());
        assert!(!table.hub.is_connected(a));
        assert_eq!(table.says(a, &check).len(), 1);
        // Nor does anybody take over a connection that's there.
        assert!(table.says_from(a, elsewhere, &mic(1, false)).is_empty());
        assert!(table.says_from(a, elsewhere, &check).is_empty());
    }

    #[test]
    fn an_old_key_is_no_good_after_a_new_one() {
        let mut table = Table::new("");
        let (a, _b) = (table.add(20, 0.0), table.add(20, 0.0));
        let (session, old, address) = (table.clients[0].session, table.hub.cipher(uuid(a)).unwrap(), table.clients[0].address);
        table.hub.greet(a, 20);
        let now = table.now;
        assert!(table.hub.hear(session, &old, address, &[5], now).is_empty());
    }

    #[test]
    fn a_client_that_stops_answering_gets_a_new_key() {
        let mut table = Table::new("");
        let (a, b) = (table.add(20, 0.0), table.add(20, 0.0));
        for _ in 0..12 {
            table.now += Duration::from_secs(1);
            let now = table.now;
            assert!(table.hub.tick(now).iter().all(|out| *out.text == [8]));
            table.says(b, &[8]);
            if !table.hub.is_connected(a) {
                break;
            }
        }
        assert!(!table.hub.is_connected(a));
        assert!(table.hub.is_connected(b));
        let secrets = |table: &Table| table.clients[0].got.iter().filter(|(channel, _)| *channel == "voicechat:secret").count();
        let before = secrets(&table);
        table.deliver();
        assert_eq!(secrets(&table), before + 1);
        assert_eq!(table.last(b, "voicechat:state").unwrap()[1], 1, "others see it's gone");
        table.connect(a);
    }

    #[test]
    fn floods_are_held_back() {
        let mut table = Table::new("");
        let (a, b) = (table.add(20, 0.0), table.add(20, 0.0));
        let through = (0..5000).filter(|_| !table.heard(a, false).is_empty()).count();
        assert_eq!(through, (DATAGRAMS * WINDOW) as usize);
        table.now += Duration::from_secs(1);
        assert_eq!((0..5000).filter(|_| !table.heard(a, false).is_empty()).count(), DATAGRAMS as usize);
        assert_eq!(table.heard(b, false).len(), 1, "one's flood doesn't cost another");
        let now = table.now;
        assert_eq!((0..5000).filter(|_| table.hub.admits(a, now)).count(), (PAYLOADS * WINDOW) as usize);
    }

    #[test]
    fn a_connection_test_counts_what_comes_back() {
        let mut table = Table::new("");
        let a = table.add(20, 0.0);
        assert!(table.hub.start_test(a, Some(7)));
        assert!(!table.hub.start_test(a, None));
        let mut pings = 0;
        for _ in 0..400 {
            let now = table.now;
            let out = table.hub.tick(now);
            table.now += Duration::from_millis(20);
            for ping in out.iter().filter(|out| out.text[0] == 7) {
                pings += 1;
                if pings % 2 == 0 {
                    table.says(a, &ping.text);
                    table.says(a, &ping.text);
                }
            }
            table.says(a, &[8]);
        }
        assert_eq!(table.hub.tested, [(Some(7), "P1".into(), Tested::Done { sent: 100, received: 50, average: Duration::from_millis(20) })]);
        assert!(!table.hub.is_testing());
        table.hub.tested.clear();
        table.hub.start_test(a, None);
        table.hub.leave(a);
        assert_eq!(table.hub.tested, [(None, "P1".into(), Tested::Left)]);
    }

    #[test]
    fn a_reload_keeps_groups_and_states() {
        let mut table = Table::new("");
        let (a, b, c) = (table.add(20, 0.0), table.add(21, 0.0), table.add(20, 0.0));
        let ours = table.create(a, "Ours", Some("pw"), GroupKind::Isolated);
        table.hub.join_group(b, ours, Some("pw"));
        table.create(c, "Theirs", None, GroupKind::Open);
        table.hub.request(b, Request::State { muted: true, disabled: true }, true);
        let saved = Tag::decode(&table.hub.save().encode()).unwrap();

        let mut hub = Hub::new(Config::default());
        hub.restore(&saved);
        hub.join(uuid(a), 11, "P1".into(), table.now);
        assert_eq!(hub.groups().count(), 2, "the others may still come");
        hub.join(uuid(b), 12, "P2".into(), table.now);
        hub.settle();
        let (id, group) = hub.group_of(12).unwrap();
        assert_eq!((id, group.name.as_str(), group.password.as_deref(), group.kind), (ours, "Ours", Some("pw"), GroupKind::Isolated));
        assert_eq!(hub.groups().count(), 1);
        assert!(hub.people[&uuid(b)].muted && hub.people[&uuid(b)].disabled);
        let secrets: Vec<u64> = hub.payloads().iter().filter(|payload| payload.channel == "voicechat:secret").map(|payload| payload.player).collect();
        assert_eq!(secrets, [11, 12], "each has to connect again");
    }

    #[test]
    fn a_record_of_something_else_is_ignored() {
        let mut hub = Hub::new(Config::default());
        for saved in [Tag::Int(1), Tag::map([("players", Tag::List(vec![Tag::Int(4)])), ("groups", Tag::str("x"))])] {
            hub.restore(&saved);
        }
        assert_eq!(hub.groups().count(), 0);
    }

    #[test]
    fn a_client_that_asks_before_its_player_joined_is_answered_once() {
        let mut table = Table::new("");
        table.add(20, 0.0);
        table.hub.join(uuid(1), 1, "P1".into(), table.now);
        assert!(table.hub.is_connected(1));
        // The same player in a new connection is somebody new.
        table.hub.join(uuid(1), 9, "P1".into(), table.now);
        assert!(table.hub.player(1).is_none() && !table.hub.has_mod(9));
    }

    #[test]
    fn a_client_that_missed_its_key_gets_it_again() {
        let mut table = Table::new("");
        let (a, b) = (table.add(20, 0.0), table.add(20, 0.0));
        let group = table.create(b, "Ours", None, GroupKind::Open);
        table.hub.renew(uuid(a));
        let mut told = Vec::new();
        for second in 0..60 {
            let now = table.now;
            table.hub.tick(now);
            table.says(b, &[8]);
            table.clients[0].got.clear();
            table.deliver();
            if table.last(a, "voicechat:secret").is_some() {
                assert!(second == 0 || table.last(a, "voicechat:states").is_some() && table.last(a, "voicechat:add_group").unwrap().starts_with(&group.to_be_bytes()));
                told.push(second);
            }
            table.now += Duration::from_secs(1);
        }
        assert_eq!(told, [0, 1, 3, 7, 15, 31]);
        // The key stays the same, so one that was only slow can go on.
        table.connect(a);
        table.hub.renew(uuid(a));
        table.deliver();
        table.connect(a);
        table.clients[0].got.clear();
        for _ in 0..3 {
            table.now += Duration::from_secs(1);
            let now = table.now;
            table.hub.tick(now);
            table.deliver();
        }
        assert_eq!(table.last(a, "voicechat:secret"), None);
    }

    #[test]
    fn a_player_without_the_mod_gets_nothing() {
        let mut table = Table::new("");
        let a = table.add(20, 0.0);
        table.hub.join(uuid(50), 50, "Plain".into(), table.now);
        assert!(!table.hub.greet(50, 18));
        assert!(!table.hub.has_mod(50));
        table.hub.request(50, Request::Create { name: "x".into(), password: None, kind: GroupKind::Open }, true);
        assert!(table.hub.payloads().iter().all(|payload| payload.player == a));
        assert_eq!(table.hub.groups().count(), 0);
    }

    #[test]
    fn whatever_a_client_says_is_survived() {
        let mut table = Table::new("");
        let (a, _b) = (table.add(20, 0.0), table.add(21, 0.0));
        for _ in 0..20_000 {
            table.now += Duration::from_millis(20);
            let len = usize::from(rand::random::<u8>());
            let mut text: Vec<u8> = (0..len).map(|_| rand::random()).collect();
            if let Some(kind) = text.first_mut() {
                *kind %= 12;
            }
            table.says(a, &text);
            for channel in wire::CHANNELS_IN {
                if let Some(request) = wire::read_request(channel, &text) {
                    table.hub.request(a, request, true);
                }
            }
            table.deliver();
        }
    }
}
