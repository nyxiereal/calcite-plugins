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

mod routing;
pub(crate) use routing::{Access, Scope};
use routing::Frame;

use crate::{
    plasmo::{self, Line}, sculk,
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

#[derive(Clone)]
pub enum Transport {
    Simple(Arc<Cipher>),
    Plasmo { id: u128, key: [u8; 16] },
}

impl Transport {
    pub fn datagram(&self, text: &[u8]) -> Vec<u8> {
        match self {
            Self::Simple(cipher) => cipher.datagram(text),
            Self::Plasmo { id, key } => plasmo::datagram(*id, key, text),
        }
    }
}

/// A datagram to send, not encrypted yet, as that's done without the lock.
pub struct Outgoing {
    pub to: SocketAddr,
    pub cipher: Transport,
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
    cipher: Transport,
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
    /// When a Plasmo client was sent a ping it hasn't answered yet.
    pinged: Option<Instant>,
    limiter: Limiter,
}

struct Source {
    at: Option<[f64; 3]>,
    info: Arc<[u8]>,
}

struct Person {
    handle: u64,
    name: String,
    /// None until the first tick that has the player.
    place: Option<Place>,
    /// What the player's client speaks, once it has asked for a session.
    protocol: Option<Protocol>,
    plasmo: Option<plasmo::Keys>,
    probe: Option<(Instant, u32)>,
    access: Access,
    scope: Option<Scope>,
    priority: Option<i16>,
    proximity: i16,
    preview: Option<i16>,
    sources: [u128; 5],
    heard: HashMap<u128, Source>,
    svc_number: i64,
    sculk: sculk::Activation,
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
    fn has_mod(&self) -> bool {
        self.protocol.is_some() || self.plasmo.is_some()
    }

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
        let cipher = match &self.plasmo {
            Some(keys) => Transport::Plasmo { id, key: keys.aes },
            None => Transport::Simple(Arc::new(Cipher::new(&key))),
        };
        self.session = Some(Session { id, key, cipher, used: false, again: 0, next: None });
        if self.link.take().is_some() {
            self.reset_microphone();
        }
        self.heard.clear();
        self.preview = None;
        id
    }

    /// Ends the broadcast or priority mode of a Simple Voice Chat microphone. Plasmo has a key of
    /// its own for each, so what's selected there says nothing about the normal microphone.
    fn reset_microphone(&mut self) {
        if self.protocol.is_some() {
            self.scope = None;
            self.priority = None;
        }
    }
}

pub struct Group {
    pub name: String,
    pub password: Option<String>,
    pub kind: GroupKind,
    pub persistent: bool,
    pub permissions: Vec<String>,
    pub owner: Option<(u128, String)>,
    pub members: BTreeMap<u128, String>,
    pub banned: BTreeMap<u128, String>,
    pub(crate) invites: BTreeMap<u128, String>,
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
    Group(String),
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
    /// The pings without an answer. Plasmo's answers don't say which they're for, so its clients
    /// have one at a time.
    waiting: HashMap<u128, Instant>,
    first: Option<Instant>,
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
    protocol: Option<Protocol>,
    muted: bool,
    disabled: bool,
    group: Option<u128>,
}

pub struct Hub {
    pub config: Config,
    pub(crate) server_id: u128,
    pending: Vec<Outgoing>,
    pv_payloads: Vec<Payload>,
    pub(crate) vibrations: Vec<u64>,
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
    next_pv_ping: Option<Instant>,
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
            server_id: rand::random(),
            pending: Vec::new(),
            pv_payloads: Vec::new(),
            vibrations: Vec::new(),
            people: HashMap::new(),
            handles: HashMap::new(),
            sessions: HashMap::new(),
            groups: BTreeMap::new(),
            remembered: HashMap::new(),
            letters: Vec::new(),
            tests: HashMap::new(),
            nonce_key: rand::random(),
            next_keep_alive: None,
            next_pv_ping: None,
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
        let group = self.restore_membership(player, &name, old.as_ref().and_then(|old| old.group));
        self.handles.insert(handle, player);
        self.people.insert(
            player,
            Person {
                handle,
                name,
                place: None,
                protocol: old.as_ref().and_then(|old| old.protocol),
                plasmo: None,
                probe: self.config.enable_plasmo.then_some((now, 0)),
                access: Access { whisper: true, groups: true, ..Access::default() },
                scope: None,
                priority: None,
                proximity: self.config.max_voice_distance as i16,
                preview: None,
                sources: rand::random(),
                heard: Default::default(),
                svc_number: 0,
                sculk: sculk::Activation::default(),
                muted: old.as_ref().is_some_and(|old| old.muted),
                disabled: old.as_ref().is_some_and(|old| old.disabled),
                may_speak: true,
                may_listen: true,
                group,
                session: None,
                link: None,
                payloads: Limiter::new(PAYLOADS, now),
                reminded: None,
            },
        );
        self.letters.push((None, Letter::State(player)));
        if self.people[&player].protocol.is_some() {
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
        self.forget_sources(person.sources);
        self.roster(person.group);
        if let Some(group) = person.group.and_then(|id| self.groups.get_mut(&id)) && !group.persistent {
            group.remove_member(player);
        }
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
        self.person(handle).is_some_and(Person::has_mod)
    }

    fn person(&self, handle: u64) -> Option<&Person> {
        self.people.get(self.handles.get(&handle)?)
    }

    pub fn memberships(&self) -> Vec<(u64, Option<u128>)> {
        self.people.values().map(|p| (p.handle, p.group)).collect()
    }

    pub fn place(&mut self, handle: u64, place: Place) {
        let Some(id) = self.player(handle) else {return};
        let person = self.people.get_mut(&id).unwrap();
        let changed = person.place.is_some_and(|old| old.spectator) != place.spectator;
        person.place = Some(place);
        if changed {
            // A Plasmo source cannot change between a player and a fixed position in place.
            let previous = std::mem::replace(&mut person.sources, rand::random());
            self.forget_sources(previous);
        }
    }

    fn forget_sources(&mut self, sources: [u128; 5]) {
        for listener in self.people.values_mut().filter(|p| p.plasmo.is_some()) {
            for source in sources { listener.heard.remove(&source); }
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
        let Some(protocol) = Protocol::of(version) else { return false };
        if person.plasmo.is_some() { return true; }
        person.protocol = Some(protocol);
        person.probe = None;
        self.welcome(player);
        true
    }

    /// Tells a client all there is and gives it a new session.
    fn welcome(&mut self, player: u128) {
        self.inform(player);
        self.renew(player);
    }

    fn inform(&mut self, player: u128) {
        if self.people[&player].plasmo.is_some() { return; }
        self.letters.push((Some(player), Letter::States));
        if self.config.enable_groups {
            self.letters.extend(self.groups.keys().map(|&group| (Some(player), Letter::Group(group))));
        }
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
            let group = person.group;
            self.roster(group);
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
                self.create_group(Some(player), Group::new(name, password, kind));
            }
            Request::Join { group, password } => {
                self.join_group(handle, group, password.as_deref());
            }
        }
    }

    pub fn create_group(&mut self, player: Option<u128>, mut group: Group) -> u128 {
        let id = rand::random();
        group.owner = player.and_then(|id| Some((id, self.people.get(&id)?.name.clone())));
        self.groups.insert(id, group);
        self.letters.push((None, Letter::Group(id)));
        if let Some(player) = player {
            self.set_group(player, Some(id), true);
        }
        id
    }

    /// Click commands are visible to the client. Give only the invited player a one-use code.
    pub fn invite(&mut self, id: u128, handle: u64) -> Result<Option<String>, Tag> {
        let player = self.player(handle).ok_or_else(|| Tag::str("Player not found"))?;
        let group = self.groups.get_mut(&id).ok_or_else(|| Tag::str("Group not found"))?;
        if group.members.contains_key(&player) {
            return Err(Tag::str("That player is already in your group"));
        }
        if group.banned.contains_key(&player) {
            return Err(Tag::str("That player is banned from your group"));
        }
        Ok(group.password.as_ref().map(|_| {
            let code = format!("{:032x}", rand::random::<u128>());
            group.invites.insert(player, code.clone());
            code
        }))
    }

    /// The game thread checks the host's permission nodes before calling this.
    pub fn join_group(&mut self, handle: u64, id: u128, password: Option<&str>) -> bool {
        let (Some(player), Some(group)) = (self.player(handle), self.groups.get(&id)) else { return false };
        if group.banned.contains_key(&player) {
            self.notices.push((handle, Notice::MayNotGroup));
            return false;
        }
        if self.people.get(&player).is_some_and(|person| person.group == Some(id)) {
            return true;
        }
        let matches = |want: &String| bool::from(want.as_bytes().ct_eq(password.unwrap_or_default().as_bytes()));
        if !group.password.as_ref().is_none_or(matches) && !group.invites.get(&player).is_some_and(matches) {
            self.letters.push((Some(player), Letter::Joined { group: None, wrong_password: true }));
            return false;
        }
        self.set_group(player, Some(id), true);
        true
    }

    pub fn leave_group(&mut self, handle: u64) {
        if let Some(player) = self.player(handle) {
            self.set_group(player, None, true);
        }
    }

    fn set_group(&mut self, player: u128, group: Option<u128>, announce: bool) {
        let Some(person) = self.people.get_mut(&player) else { return };
        if person.group != group {
            let previous = person.group;
            if let Some(old) = person.group.and_then(|id| self.groups.get_mut(&id)) {
                old.remove_member(player);
            }
            if let Some(new) = group.and_then(|id| self.groups.get_mut(&id)) {
                // SVC uses the same microphone for group chat and announcements.
                person.reset_microphone();
                new.invites.remove(&player);
                new.members.insert(player, person.name.clone());
            }
            person.group = group;
            let (handle, name) = (person.handle, person.name.clone());
            if group.is_none() && person.plasmo.is_some() && person.link.is_some() {
                self.pv_payloads.push(Payload::pv(handle, plasmo::roster(std::iter::empty())));
            }
            self.roster(previous);
            self.roster(group);
            self.letters.push((None, Letter::State(player)));
            if announce {
                for (id, action) in [(previous, "left"), (group, "joined")] {
                    if let Some(id) = id {
                        for member in self.group_players(id).filter(|&member| member != handle).collect::<Vec<_>>() {
                            self.notices.push((member, Notice::Group(format!("{name} {action} your voice group"))));
                        }
                    }
                }
            }
        }
        self.letters.push((Some(player), Letter::Joined { group, wrong_password: false }));
        self.drop_empty_groups();
    }

    fn drop_empty_groups(&mut self) {
        let used = |id: &u128| self.people.values().any(|person| person.group == Some(*id)) || self.remembered.values().any(|old| old.group == Some(*id));
        let empty: Vec<u128> = self.groups().filter_map(|(id, group)| (!group.persistent && !used(&id)).then_some(id)).collect();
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

    fn restore_membership(&mut self, player: u128, name: &str, old: Option<u128>) -> Option<u128> {
        let id = old.or_else(|| self.groups().find(|(_, g)| g.members.contains_key(&player)).map(|(id, _)| id))?;
        let group = self.groups.get_mut(&id)?;
        if !self.config.enable_groups || group.banned.contains_key(&player) {
            return None;
        }
        group.members.insert(player, name.to_owned());
        if group.owner.is_none() && !group.persistent || group.owns(player) {
            group.owner = Some((player, name.to_owned()));
        }
        Some(id)
    }

    pub fn group(&self, id: u128) -> Option<&Group> {
        self.groups.get(&id)
    }

    pub fn group_players(&self, id: u128) -> impl Iterator<Item = u64> + '_ {
        self.groups.get(&id).into_iter().flat_map(|g| g.members.keys())
            .filter_map(move |uuid| self.people.get(uuid).filter(|p| p.group == Some(id)).map(|p| p.handle))
    }

    fn group_target(&self, id: u128, name: &str) -> Option<(u128, String)> {
        let group = self.group(id)?;
        self.player_names().chain(group.members.iter().map(|(&id, name)| (id, name.as_str())))
            .find(|(_, n)| n.eq_ignore_ascii_case(name)).map(|(id, name)| (id, name.to_owned()))
    }

    pub fn player_names(&self) -> impl Iterator<Item = (u128, &str)> {
        self.people.iter().map(|(&id, person)| (id, person.name.as_str()))
    }

    pub fn moderate(&mut self, id: u128, me: u128, action: &str, name: &str) -> Result<String, Tag> {
        let target = self.group_target(id, name);
        let group = self.groups.get_mut(&id).ok_or_else(|| Tag::str("Group not found"))?;
        if action == "unban" {
            let (&player, _) = group.banned.iter().find(|(_, n)| n.eq_ignore_ascii_case(name)).ok_or_else(|| Tag::str("That player isn't banned"))?;
            group.banned.remove(&player);
            return Ok(format!("Unbanned {name}"));
        }
        let (player, name) = target.ok_or_else(|| Tag::str("Player not found"))?;
        if action != "ban" && !group.members.contains_key(&player) {
            return Err(Tag::str("That player isn't in this group"));
        }
        if group.owns(player) {
            return Err(Tag::str("That player owns the group"));
        }
        if action == "transfer" {
            group.owner = Some((player, name.clone()));
            return Ok(format!("{name} now owns the group"));
        }
        if player == me {
            return Err(Tag::str("Use /groups leave to leave the group"));
        }
        if action == "ban" {
            if group.banned.contains_key(&player) {
                return Err(Tag::str("That player is already banned"));
            }
            group.banned.insert(player, name.clone());
            group.invites.remove(&player);
        }
        self.remove_member(id, player);
        Ok(format!("{} {name}", if action == "ban" { "Banned" } else { "Kicked" }))
    }

    pub fn update_group(&mut self, id: u128, update: impl FnOnce(&mut Group) -> Result<(), Tag>) -> Result<(), Tag> {
        update(self.groups.get_mut(&id).ok_or_else(|| Tag::str("Group not found"))?)?;
        self.letters.push((None, Letter::Group(id)));
        self.drop_absent_members();
        self.drop_empty_groups();
        Ok(())
    }

    /// Only persistent groups keep members who are offline. Those who may still come back from a
    /// reload stay too.
    fn drop_absent_members(&mut self) {
        for (&id, group) in self.groups.iter_mut().filter(|(_, group)| !group.persistent) {
            let absent: Vec<u128> = group.members.keys().copied()
                .filter(|player| self.people.get(player).is_none_or(|person| person.group != Some(id)) && self.remembered.get(player).is_none_or(|old| old.group != Some(id)))
                .collect();
            for player in absent {
                group.remove_member(player);
            }
        }
    }

    fn remove_member(&mut self, id: u128, player: u128) {
        if self.people.get(&player).is_some_and(|p| p.group == Some(id)) {
            self.set_group(player, None, false);
        } else if let Some(group) = self.groups.get_mut(&id) {
            group.remove_member(player);
            if let Some(old) = self.remembered.get_mut(&player).filter(|old| old.group == Some(id)) {
                old.group = None;
            }
        }
    }

    pub fn delete_group(&mut self, id: u128) {
        let Some(group) = self.groups.remove(&id) else { return };
        for player in group.members.into_keys() {
            self.remove_member(id, player);
        }
        self.letters.push((None, Letter::GroupRemoved(id)));
    }

    // ---- payloads ----

    /// The payloads that are due, in order.
    pub fn payloads(&mut self) -> Vec<Payload> {
        let mut out = std::mem::take(&mut self.pv_payloads);
        for (to, letter) in std::mem::take(&mut self.letters) {
            // Those to everyone are the same bytes for each client of one protocol.
            let mut made: [Option<Option<Written>>; 2] = [None, None];
            let mut pv = None;
            let one = to.and_then(|player| Some((player, self.people.get(&player)?)));
            let all = self.people.iter().filter(|_| to.is_none()).map(|(&player, person)| (player, person));
            for (player, person) in one.into_iter().chain(all) {
                let Some(protocol) = person.protocol else {
                    if person.plasmo.is_some() && (person.link.is_some() || matches!(letter, Letter::Secret))
                        && let Some(data) = pv.get_or_insert_with(|| self.pv_letter(&letter, player))
                    {
                        out.push(Payload { player: person.handle, channel: plasmo::CHANNEL, data: data.clone() });
                    }
                    continue;
                };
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
                ("voicechat:add_group", wire::group(id, &group.name, group.password.is_some(), group.persistent, !group.permissions.is_empty(), group.kind))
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
        match &self.people.get(player)?.session.as_ref()?.cipher {
            Transport::Simple(cipher) => Some(cipher.clone()),
            Transport::Plasmo { .. } => None,
        }
    }

    /// Takes what `cipher` opened, and gives what it makes the server send.
    pub fn hear(&mut self, session: u128, cipher: &Arc<Cipher>, from: SocketAddr, text: &[u8], now: Instant) -> Vec<Outgoing> {
        let Some(&player) = self.sessions.get(&session) else { return Vec::new() };
        let Some(said) = wire::read_said(text) else { return Vec::new() };
        let nonce = if matches!(said, Said::Authenticate | Said::Check(_)) { self.nonce(session, from) } else { [0; 16] };
        let Some(person) = self.people.get_mut(&player) else { return Vec::new() };
        // The session may have been replaced while the lock was free.
        let Some(session) = person.session.as_mut().filter(|session| matches!(&session.cipher, Transport::Simple(current) if Arc::ptr_eq(current, cipher))) else { return Vec::new() };
        session.used = true;
        let old = person.protocol == Some(Protocol::V20);
        let answer = |text: Vec<u8>| vec![Outgoing { to: from, cipher: session.cipher.clone(), text: text.into() }];
        match said {
            Said::Authenticate => return answer(wire::authenticated(if old { &[] } else { &nonce })),
            Said::Check(given) => {
                if !old && !bool::from(given.ct_eq(&nonce)) {
                    return Vec::new();
                }
                if let Some(link) = &person.link {
                    return if link.address == from { answer(wire::CHECKED.to_vec()) } else { Vec::new() };
                }
                person.link = Some(Link { address: from, alive: now, pinged: None, limiter: Limiter::new(DATAGRAMS, now) });
                self.log.push((false, format!("{} is connected to voice chat", person.name)));
                self.letters.push((None, Letter::State(player)));
                let group = person.group;
                let reply = answer(wire::CHECKED.to_vec());
                self.roster(group);
                return reply;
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
                    let line = if whispering { Line::Whisper } else if person.scope.is_some() { Line::Broadcast }
                        else if person.priority.is_some() { Line::Priority } else { Line::Proximity };
                    let distance = person.priority.unwrap_or(person.proximity);
                    return self.speak(player, Frame { audio, number, line, distance }, now);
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

    /// What's due by the clock: welcomes, keep-alives, clients that are gone and connection tests.
    pub fn tick(&mut self, now: Instant) -> Vec<Outgoing> {
        self.welcome_again(now);
        let mut out = self.test(now);
        out.append(&mut self.pending);
        self.probe(now);
        let svc_due = self.next_keep_alive.is_none_or(|next| now >= next);
        let pv_due = self.next_pv_ping.is_none_or(|next| now >= next);
        if !svc_due && !pv_due {
            return out;
        }
        let every = Duration::from_millis(self.config.keep_alive as u64);
        let pv_every = every.min(Duration::from_secs(3));
        if svc_due { self.next_keep_alive = Some(now + every); }
        if pv_due { self.next_pv_ping = Some(now + pv_every); }
        let ping: Arc<[u8]> = [plasmo::PING].into();
        let text: Arc<[u8]> = wire::KEEP_ALIVE.as_slice().into();
        let mut gone = Vec::new();
        for (&player, person) in &mut self.people {
            let (Some(link), Some(session)) = (&mut person.link, &person.session) else { continue };
            let (due, interval, text) = if person.plasmo.is_some() { (pv_due, pv_every, &ping) } else { (svc_due, every, &text) };
            if !due { continue; }
            if now.saturating_duration_since(link.alive) >= interval * MISSED {
                gone.push(player);
            } else if person.plasmo.is_none() || !self.tests.contains_key(&player) {
                if person.plasmo.is_some() {
                    link.pinged = Some(now);
                }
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
        self.tests.insert(player, Test { asked_by, sent: 0, received: 0, total: Duration::ZERO, waiting: HashMap::new(), first: None, last: None });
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
            let Some(person) = self.people.get_mut(&player) else { continue };
            let (Some(link), Some(session)) = (&mut person.link, &person.session) else {
                ended.push((player, person.name.clone(), Tested::Left));
                continue;
            };
            let since = test.last.map_or(Duration::MAX, |last| now.saturating_duration_since(last));
            let plasmo = person.plasmo.is_some();
            // Waiting for each answer mustn't make the test of a slow connection longer.
            let over = plasmo && test.first.is_some_and(|first| now.saturating_duration_since(first) >= TEST_EVERY * TEST_PINGS);
            if test.sent < TEST_PINGS && !over {
                let free = !plasmo || link.pinged.is_none_or(|sent| now.saturating_duration_since(sent) >= TEST_WAIT);
                if since >= TEST_EVERY && free {
                    let id = rand::random();
                    if plasmo {
                        test.waiting.clear();
                        link.pinged = Some(now);
                    }
                    test.waiting.insert(id, now);
                    test.first.get_or_insert(now);
                    test.last = Some(now);
                    test.sent += 1;
                    out.push(Outgoing { to: link.address, cipher: session.cipher.clone(), text: if plasmo { [plasmo::PING].into() } else { wire::ping(id, 0).into() } });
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
                ("protocol".to_owned(), Tag::Int(if person.plasmo.is_some() { 2 } else { person.protocol?.number() })),
                ("muted".to_owned(), Tag::Byte(person.muted.into())),
                ("disabled".to_owned(), Tag::Byte(person.disabled.into())),
            ];
            entry.extend(person.group.map(|group| ("group".to_owned(), id(group))));
            Some(Tag::Map(entry))
        });
        let groups = self.groups().map(|(group, value)| value.save(group));
        Tag::map([("players", Tag::List(players.collect())), ("groups", Tag::List(groups.collect()))])
    }

    pub fn persistent_groups(&self) -> Tag {
        Tag::map([("groups", Tag::List(self.groups().filter(|(_, group)| group.persistent).map(|(id, group)| group.save(id)).collect()))])
    }

    /// Takes up what [`Hub::save`] gave, for the players who are there when they next join.
    pub fn restore(&mut self, saved: &Tag) {
        let list = |name| if let Some(Tag::List(items)) = saved.get(name) { items.as_slice() } else { &[] };
        let id = |entry: &Tag, name| match entry.get(name) {
            Some(Tag::Longs(halves)) if halves.len() == 2 => Some(u128::from(halves[0] as u64) << 64 | u128::from(halves[1] as u64)),
            _ => None,
        };
        for entry in list("groups") {
            if let (Some(group), Some(value)) = (id(entry, "id"), Group::restore(entry)) {
                self.groups.insert(group, value);
            }
        }
        for entry in list("players") {
            if let (Some(player), Some(version)) = (id(entry, "player"), entry.int("protocol")) {
                let protocol = Protocol::of(version as i32);
                if protocol.is_none() && (version != 2 || !self.config.enable_plasmo) { continue; }
                let on = |name| entry.int(name) == Some(1);
                self.remembered.insert(player, Remembered { protocol, muted: on("muted"), disabled: on("disabled"), group: id(entry, "group") });
            }
        }
    }

    /// Forgets those who haven't come back since [`Hub::restore`], and groups that were theirs.
    pub fn settle(&mut self) {
        self.remembered.clear();
        self.drop_absent_members();
        self.drop_empty_groups();
    }
}

/// Characters that don't show or that change how the text around them is laid out.
fn is_hidden(c: char) -> bool {
    c.is_control()
        || matches!(c, '\u{AD}' | '\u{600}'..='\u{605}' | '\u{61C}' | '\u{6DD}' | '\u{70F}' | '\u{180E}' | '\u{200B}'..='\u{200F}' | '\u{2028}'..='\u{202E}'
            | '\u{2060}'..='\u{206F}' | '\u{E000}'..='\u{F8FF}' | '\u{FEFF}' | '\u{FFF0}'..='\u{FFFB}' | '\u{E0000}'..='\u{10FFFF}')
}

pub(crate) fn name_fits(name: &str) -> bool {
    name.encode_utf16().count() <= wire::MAX_GROUP_NAME && name.chars().next().is_some_and(|first| !first.is_whitespace()) && !name.contains(is_hidden)
}

pub(crate) fn password_fits(password: &str) -> bool {
    !password.is_empty() && password.encode_utf16().count() <= wire::MAX_PASSWORD && !password.contains(is_hidden)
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

        /// Joins and connects a Plasmo client, whose answer to the last ping is still on its way.
        fn add_plasmo(&mut self, x: f64) -> u64 {
            let handle = self.clients.len() as u64 + 1;
            let address = SocketAddr::from(([127, 0, 0, 1], 1000 + handle as u16));
            self.hub.join(uuid(handle), handle, format!("P{handle}"), self.now);
            self.at(handle, 1, x);
            self.hub.plasmo(handle, plasmo::Request::Info { keys: plasmo::Keys::for_test(), disabled: false, muted: false }, self.now);
            let session = self.hub.people[&uuid(handle)].session.as_ref().unwrap().id;
            self.clients.push(Client { handle, session, cipher: Arc::new(Cipher::new(&[0; 16])), address, got: Vec::new() });
            self.pong(handle);
            assert!(self.hub.is_connected(handle));
            self.deliver();
            handle
        }

        fn pong(&mut self, handle: u64) {
            let client = &self.clients[handle as usize - 1];
            self.hub.hear_plasmo(client.session, client.address, plasmo::Packet::Ping, self.now);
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
    fn a_lost_plasmo_answer_costs_only_itself() {
        // With 20 ms there's time for nearly all pings, and with 200 ms for fewer.
        for (delay, lost, least) in [(20, 0, 80), (20, 1, 60), (200, 0, 20), (200, 1, 15), (20, 30, 60)] {
            let mut table = Table::new("");
            let a = table.add_plasmo(0.0);
            let delay = Duration::from_millis(delay);
            let mut answers = vec![table.now + delay];
            let (started, mut pings) = (table.now, 0);
            assert!(table.hub.start_test(a, None));
            while table.hub.is_testing() {
                let now = table.now;
                let due = answers.extract_if(.., |at| *at <= now).count();
                for _ in 0..due {
                    table.pong(a);
                }
                for _ in table.hub.tick(now) {
                    pings += 1;
                    if pings != lost {
                        answers.push(now + delay);
                    }
                }
                table.now += Duration::from_millis(10);
                assert!(table.now - started < Duration::from_secs(8), "the test goes on");
            }
            let [(None, _, Tested::Done { sent, received, average })] = &table.hub.tested[..] else { panic!("{:?}", table.hub.tested) };
            assert_eq!((sent - received, *average), (u32::from(lost > 0), delay));
            assert!(*sent >= least, "{sent}");
        }
    }

    #[test]
    fn a_plasmo_client_that_answers_nothing_ends_its_test() {
        let mut table = Table::new("");
        let a = table.add_plasmo(0.0);
        table.hub.start_test(a, None);
        for _ in 0..800 {
            let now = table.now;
            table.hub.tick(now);
            table.now += Duration::from_millis(10);
        }
        assert!(matches!(table.hub.tested[..], [(None, _, Tested::Done { sent: 5, received: 0, .. })]), "{:?}", table.hub.tested);
    }

    #[test]
    fn a_lost_connection_ends_broadcast_and_priority() {
        let mut table = Table::new("");
        let (a, far) = (table.add(20, 0.0), table.add(21, 100.0));
        table.hub.access(a, Access { priority: true, server: true, ..Access::default() });
        for (scope, priority, kind) in [(Some(Scope::Server), None, 3), (None, Some(120), 2)] {
            table.hub.mode(a, scope, priority).unwrap();
            assert_eq!(table.heard(a, false), [(far, kind)]);
            while table.hub.is_connected(a) {
                table.now += Duration::from_secs(1);
                let now = table.now;
                table.hub.tick(now);
                table.says(far, &[8]);
            }
            table.deliver();
            table.connect(a);
            assert_eq!(table.heard(a, false), []);
        }
        // Plasmo's scope is only for its Broadcast key.
        let b = table.add_plasmo(0.0);
        table.hub.access(b, Access { server: true, ..Access::default() });
        table.hub.mode(b, Some(Scope::Server), None).unwrap();
        table.hub.renew(uuid(b));
        assert!(table.hub.people[&uuid(b)].scope == Some(Scope::Server));
    }

    #[test]
    fn nobody_is_near_a_player_who_has_no_place_yet() {
        let mut table = Table::new("");
        let (a, b, c) = (table.add(20, 0.0), table.add(21, 0.0), table.add(20, 0.0));
        table.at(c, 0, 0.0);
        for unplaced in [a, b] {
            table.hub.people.get_mut(&uuid(unplaced)).unwrap().place = None;
        }
        assert_eq!(table.heard(a, false), []);
        assert_eq!(table.heard(c, false), []);
        table.hub.access(a, Access { groups: true, range: true, world: true, server: true, ..Access::default() });
        table.hub.mode(a, Some(Scope::Range(100)), None).unwrap();
        assert_eq!(table.heard(a, false), []);
        table.hub.mode(a, Some(Scope::World(0)), None).unwrap();
        assert_eq!(table.heard(a, false), [(c, 3)]);
        table.hub.mode(a, Some(Scope::Server), None).unwrap();
        assert_eq!(table.heard(a, false), [(b, 3), (c, 3)], "a place doesn't matter to these");
        let id = table.create(a, "Ours", None, GroupKind::Open);
        assert!(table.hub.join_group(b, id, None));
        assert_eq!(table.heard(a, false), [(b, 3)]);
        table.hub.leave_group(a);
        table.at(a, 2, 0.0);
        table.at(b, 2, 0.0);
        assert_eq!(table.heard(a, false), [(b, 2)]);
    }

    #[test]
    fn whispers_stay_within_the_voice_distance() {
        let mut table = Table::new("max_voice_distance = 10");
        let (a, b) = (table.add(20, 0.0), table.add(21, 20.0));
        assert_eq!(table.heard(a, true), []);
        table.at(b, 1, 10.0);
        assert_eq!(table.heard(a, true), [(b, 2)]);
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
