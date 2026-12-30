//! Translate both microphones into one routing decision per listener.
use super::*;
use plasmo::Line::*;

#[derive(Clone, Copy, PartialEq, Eq)]
pub(crate) enum Scope {
    Range(u32),
    World(u64),
    Server,
}

#[derive(Clone, Copy, Default, PartialEq)]
pub(crate) struct Access {
    pub whisper: bool,
    pub groups: bool,
    pub priority: bool,
    pub range: bool,
    pub world: bool,
    pub server: bool,
}

impl Access {
    fn allows(self, line: Line) -> bool {
        match line {
            Proximity => true,
            Whisper => self.whisper,
            Groups => self.groups,
            Priority => self.priority,
            Broadcast => self.range || self.world || self.server,
        }
    }

    fn broadcast(self, scope: Scope) -> bool {
        match scope {
            Scope::Range(_) => self.range,
            Scope::World(_) => self.world,
            Scope::Server => self.server,
        }
    }
}

pub(super) struct Frame<'a> {
    pub audio: &'a [u8],
    pub number: i64,
    pub line: Line,
    pub distance: i16,
}

impl Payload {
    pub(super) fn pv(player: u64, data: impl Into<Arc<[u8]>>) -> Self {
        Self { player, channel: plasmo::CHANNEL, data: data.into() }
    }
}

impl Hub {
    pub(super) fn roster(&mut self, group: Option<u128>) {
        let Some(members) = group.and_then(|id| self.groups.get(&id)) else { return };
        let online: Vec<_> = members
            .members
            .keys()
            .filter_map(|&id| {
                let person = self.people.get(&id).filter(|p| p.group == group && p.link.is_some())?;
                Some((id, person))
            })
            .collect();
        let mut packet = None;
        for (_, person) in online.iter().filter(|(_, p)| p.plasmo.is_some()) {
            let roster = packet.get_or_insert_with(|| Arc::<[u8]>::from(plasmo::roster(online.iter().map(|(id, p)| (*id, p.name.as_str())))));
            self.pv_payloads.push(Payload::pv(person.handle, roster.clone()));
        }
    }

    pub(crate) fn access(&mut self, handle: u64, access: Access) {
        let Some(id) = self.player(handle) else { return };
        let person = self.people.get_mut(&id).unwrap();
        if person.access == access {
            return;
        }
        if person.plasmo.is_some() && person.link.is_some() {
            for line in plasmo::LINES {
                if line.enabled(&self.config) && person.access.allows(line) != access.allows(line) {
                    self.pv_payloads.push(Payload::pv(handle, plasmo::activation(&self.config, line, access.allows(line))));
                }
            }
        }
        person.access = access;
        if !access.priority {
            person.priority = None;
        }
        if person.scope.is_some_and(|s| !access.broadcast(s)) {
            person.scope = None;
        }
    }

    pub(crate) fn mode(&mut self, handle: u64, scope: Option<Scope>, priority: Option<i16>) -> Result<Tag, Tag> {
        let id = self.player(handle).ok_or_else(|| Tag::str("Join voice chat first"))?;
        let person = self.people.get_mut(&id).filter(|p| p.has_mod()).ok_or_else(|| Tag::str("Join voice chat first"))?;
        if person.protocol.is_some() && person.group.is_some() && (scope.is_some() || priority.is_some()) {
            return Err(Tag::str("Leave your voice group before using broadcast or priority"));
        }
        let message = if let Some(scope) = scope {
            if !self.config.enable_broadcast || !person.access.broadcast(scope) {
                return Err(Tag::str("You can't broadcast to that scope"));
            }
            if person.plasmo.is_some() {
                "Use your Broadcast activation to speak to this audience"
            } else {
                "Your microphone now broadcasts. Use /vbc off to stop"
            }
        } else if let Some(distance) = priority {
            if !self.config.enable_priority || !person.access.priority || !(1..=self.config.priority_distance).contains(&distance) {
                return Err(Tag::str("Priority voice is unavailable at that distance"));
            }
            if person.plasmo.is_some() {
                return Err(Tag::str("Choose your Priority distance in the Plasmo Voice activation menu"));
            }
            "Your microphone now uses priority. Use /voicechat normal to stop"
        } else {
            "Broadcast and priority are off"
        };
        person.scope = scope;
        person.priority = priority;
        Ok(Tag::str(message))
    }

    // Fabric can announce the channel several ticks after joining.
    pub(super) fn probe(&mut self, now: Instant) {
        for person in self.people.values_mut() {
            if let Some((due, tries)) = person.probe
                && now >= due
            {
                self.pv_payloads.push(Payload::pv(person.handle, [plasmo::REQUEST_INFO]));
                person.probe = (tries < WELCOMES).then_some((now + WELCOME_AGAIN * (1 << tries), tries + 1));
            }
        }
    }

    pub(super) fn pv_letter(&self, letter: &Letter, reader: u128) -> Option<Arc<[u8]>> {
        let mut out = Vec::new();
        match *letter {
            Letter::State(id) => {
                let person = self.people.get(&id)?;
                if person.link.is_some() {
                    out.push(8);
                    plasmo::player(&mut out, &person.state(id));
                } else {
                    out.push(9);
                    wire::put_uuid(&mut out, id);
                }
            }
            Letter::Removed(id) => {
                out.push(9);
                wire::put_uuid(&mut out, id);
            }
            Letter::Secret => out = plasmo::connection(self.people.get(&reader)?.session.as_ref()?.id, &self.config),
            _ => return None,
        }
        Some(out.into())
    }

    pub(crate) fn accepts_plasmo(&self, handle: u64, info: bool) -> bool {
        self.config.enable_plasmo && self.person(handle).is_some_and(|p| p.protocol.is_none() && (p.plasmo.is_none() == info))
    }

    pub(crate) fn plasmo(&mut self, handle: u64, request: plasmo::Request, now: Instant) {
        let Some(id) = self.player(handle) else { return };
        let person = self.people.get_mut(&id).unwrap();
        if !self.config.enable_plasmo || person.protocol.is_some() {
            return;
        }
        match request {
            plasmo::Request::Info { keys, disabled, muted } => {
                if person.plasmo.is_some() {
                    return;
                }
                person.probe = None;
                person.plasmo = Some(keys);
                (person.disabled, person.muted) = (disabled, muted);
                self.renew(id);
            }
            _ if person.link.is_none() => {}
            plasmo::Request::State { disabled, muted } => {
                if (person.disabled, person.muted) != (disabled, muted) {
                    (person.disabled, person.muted) = (disabled, muted);
                    self.letters.push((None, Letter::State(id)));
                }
            }
            plasmo::Request::Distance(distance) => person.proximity = distance.clamp(1, self.config.max_voice_distance as i16),
            plasmo::Request::End { number, line, distance } => {
                let out = self.speak(id, Frame { audio: &[], number, line, distance }, now);
                self.pending.extend(out);
            }
            plasmo::Request::Source(source) => {
                if let Some(source) = person.heard.get(&source) {
                    self.pv_payloads.push(Payload::pv(handle, source.info.clone()));
                }
            }
            plasmo::Request::Language => self.pv_payloads.push(Payload::pv(handle, plasmo::language())),
        }
    }

    pub(crate) fn hear_plasmo(&mut self, id: u128, from: SocketAddr, packet: plasmo::Packet<'_>, now: Instant) -> Vec<Outgoing> {
        let Some(&player) = self.sessions.get(&id) else { return Vec::new() };
        let person = self.people.get_mut(&player).unwrap();
        let Some(keys) = &person.plasmo else { return Vec::new() };
        if person.link.is_none() && matches!(packet, plasmo::Packet::Ping) {
            let session = person.session.as_mut().unwrap();
            session.used = true;
            person.link = Some(Link { address: from, alive: now, pinged: Some(now), limiter: Limiter::new(DATAGRAMS, now) });
            let handle = person.handle;
            let cipher = session.cipher.clone();
            self.pv_payloads.push(Payload::pv(handle, plasmo::config(self.server_id, &self.config, keys, |line| person.access.allows(line))));
            self.log.push((false, format!("{} is connected to Plasmo Voice", person.name)));
            let mut list = vec![7];
            let connected = self.people.iter().filter(|(_, p)| p.link.is_some());
            list.extend((connected.clone().count() as i32).to_be_bytes());
            for (&id, p) in connected {
                plasmo::player(&mut list, &p.state(id));
            }
            self.pv_payloads.push(Payload::pv(handle, list));
            self.roster(self.people[&player].group);
            self.letters.push((None, Letter::State(player)));
            return vec![Outgoing { to: from, cipher, text: [plasmo::PING].into() }];
        }
        let Some(link) = person.link.as_mut().filter(|link| link.address == from) else { return Vec::new() };
        if !link.limiter.allow(now) {
            return Vec::new();
        }
        match packet {
            plasmo::Packet::Ping => {
                link.alive = now;
                link.pinged = None;
                // Plasmo replies with its own clock instead of echoing an ID.
                if let Some(test) = self.tests.get_mut(&player)
                    && let Some((_, sent)) = test.waiting.drain().next()
                {
                    test.received += 1;
                    test.total += now.saturating_duration_since(sent);
                }
            }
            plasmo::Packet::Voice { number, line, distance, sealed } => {
                if let Some(audio) = plasmo::decrypt(&keys.aes, sealed) {
                    return self.speak(player, Frame { audio: &audio, number, line, distance }, now);
                }
            }
        }
        Vec::new()
    }

    pub(super) fn speak(&mut self, speaker: u128, frame: Frame<'_>, now: Instant) -> Vec<Outgoing> {
        let Frame { line, distance, number, audio } = frame;
        let mut out = Vec::new();
        let from = self.people.get_mut(&speaker).unwrap();
        if !from.may_speak || !from.may_listen || from.disabled || from.muted || !line.enabled(&self.config) || !from.access.allows(line) {
            return out;
        }
        let pv = from.plasmo.is_some();
        let place = from.place;
        let spectating = place.filter(|place| place.spectator);
        let scope = from.scope;
        let group = from.group;
        let kind = group.and_then(|id| self.groups.get(&id)).map(|g| g.kind);
        // SVC has one microphone for groups and proximity. Plasmo has a separate Groups key.
        let group_mic = line == Groups || (!pv && group.is_some() && matches!(line, Proximity | Whisper));
        if group_mic && (group.is_none() || !from.access.groups || !self.config.enable_groups) {
            return out;
        }
        let local = !line.direct() && (!group_mic || kind == Some(GroupKind::Open)) && kind != Some(GroupKind::Isolated);
        let distance = match line {
            Proximity if pv => {
                from.proximity = distance.clamp(1, self.config.max_voice_distance as i16);
                f64::from(from.proximity)
            }
            Whisper if pv => f64::from((i32::from(from.proximity) * i32::from(self.config.whisper_percent) / 100).max(1)),
            Whisper => self.config.whisper_distance,
            Priority => f64::from(distance.clamp(1, self.config.priority_distance)),
            Broadcast if !scope.is_some_and(|s| from.access.broadcast(s)) => return out,
            _ => self.config.max_voice_distance,
        };
        if pv && line == Whisper && local && !audio.is_empty() && from.preview != Some(distance as i16) {
            self.pv_payloads.push(Payload::pv(from.handle, plasmo::whisper_preview(distance as i16)));
            from.preview = Some(distance as i16);
        }
        let sculk_line = if group_mic && !local { Groups } else { line };
        if place.is_some_and(|place| !place.spectator)
            && self.config.enable_sculk
            && (local || group_mic || line == Broadcast)
            && self.config.sculk_activations.iter().any(|name| name == sculk_line.name())
            && from.sculk.heard(now, audio, self.config.sculk_threshold_db)
        {
            self.vibrations.push(from.handle);
        }
        // Plasmo counts each activation separately. SVC uses one channel per player for
        // volume, mute and speaking indicators, and drops repeated sequence numbers.
        let svc_number = if pv {
            from.svc_number = from.svc_number.wrapping_add(1);
            from.svc_number
        } else {
            number
        };
        let range = self.config.range(distance);
        let sources = from.sources;
        let mut svc = [None, None];
        let mut plasmo = [None, None];
        let mut updates = Vec::new();
        for (&id, listener) in &self.people {
            if id == speaker || listener.disabled || !listener.may_listen {
                continue;
            }
            let (Some(link), Some(session)) = (&listener.link, &listener.session) else { continue };
            let member = group.is_some() && group == listener.group;
            let near = |radius: f64| {
                let (Some(from), Some(to)) = (place, listener.place) else { return false };
                from.world == to.world && (0..3).map(|i| (from.at[i] - to.at[i]).powi(2)).sum::<f64>() <= radius * radius
            };
            let route = if group_mic && member {
                Groups
            } else if listener.group.and_then(|g| self.groups.get(&g)).is_some_and(|g| g.kind == GroupKind::Isolated) {
                continue;
            } else if line == Broadcast {
                match scope {
                    Some(Scope::Range(r)) if near(f64::from(r)) => Broadcast,
                    Some(Scope::World(world)) if listener.place.is_some_and(|place| place.world == world) => Broadcast,
                    Some(Scope::Server) => Broadcast,
                    _ => continue,
                }
            } else if local && near(range) && (spectating.is_none() || listener.place.is_some_and(|place| place.spectator) || self.config.spectator_interaction) {
                line
            } else {
                continue;
            };
            let index = usize::from(route.direct());
            let source = sources[route as usize];
            let text = if listener.plasmo.is_some() {
                let text = plasmo[index].get_or_insert_with(|| {
                    Arc::<[u8]>::from(if audio.is_empty() {
                        plasmo::end(source, number)
                    } else {
                        plasmo::sound(source, number, if route.direct() { 0 } else { distance as i16 }, audio)
                    })
                });
                if audio.is_empty() {
                    self.pv_payloads.push(Payload::pv(listener.handle, text.clone()));
                    continue;
                }
                let at = spectating.filter(|_| !route.direct()).map(|place| place.at);
                if listener.heard.get(&source).is_none_or(|old| old.at != at) {
                    updates.push((id, source, route, at));
                }
                text
            } else {
                svc[index].get_or_insert_with(|| {
                    let heard = if route.direct() {
                        Heard::Group
                    } else if let Some(place) = spectating.filter(|_| self.config.spectator_interaction) {
                        Heard::Place { at: [place.at[0], place.at[1] + 1.62, place.at[2]], distance: distance as f32 }
                    } else {
                        Heard::Player { distance: distance as f32, whispering: line == Whisper }
                    };
                    wire::sound(speaker, audio, svc_number, heard).into()
                })
            };
            out.push(Outgoing { to: link.address, cipher: session.cipher.clone(), text: text.clone() });
        }
        if !updates.is_empty() {
            let state = self.people[&speaker].state(speaker);
            let mut metadata = [None, None];
            for (id, source, route, at) in updates {
                let info = metadata[usize::from(route.direct())]
                    .get_or_insert_with(|| Arc::<[u8]>::from(plasmo::source(source, route, &state, at, self.config.spectator_icon)));
                let listener = self.people.get_mut(&id).unwrap();
                listener.heard.insert(source, Source { at, info: info.clone() });
                self.pv_payloads.push(Payload::pv(listener.handle, info.clone()));
            }
        }
        out
    }
}
