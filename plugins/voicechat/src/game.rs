//! The game's side: players, payloads and commands, on the server's thread.

use std::{
    sync::{
        Arc, Mutex,
        atomic::{AtomicU32, Ordering::Relaxed},
    },
    time::Instant,
};

use calcite_nbt::Tag;

use crate::{
    abi::{self, Ctx, EVERYONE, INFO, OPERATORS, WARN},
    config::{self, Config},
    groups::{self, node},
    hub::{Access, Hub, Notice, Place, Scope, Tested},
    plasmo, sculk,
    voice::{Voice, lock},
    wire,
};

const LISTEN: &str = "voicechat.listen";
const SPEAK: &str = "voicechat.speak";
const GROUPS: &str = "voicechat.groups";
const ADMIN: &str = "voicechat.admin";
const PRIORITY: &str = "pv.activation.priority";
const WHISPER: &str = "pv.activation.whisper";
const GROUP_MIC: &str = "pv.activation.groups";
const BROADCAST: &str = "pv.activation.broadcast";
const RANGE: &str = "pv.addon.broadcast.range";
const WORLD: &str = "pv.addon.broadcast.world";
const SERVER: &str = "pv.addon.broadcast.server";

fn access(ctx: Ctx, player: u64) -> Access {
    let may = |node| ctx.may(player, node);
    let broadcast = may(BROADCAST);
    Access {
        whisper: may(WHISPER),
        groups: may(GROUPS) && may(GROUP_MIC),
        priority: may(PRIORITY),
        range: broadcast && may(RANGE),
        world: broadcast && may(WORLD),
        server: broadcast && may(SERVER),
    }
}

/// The record that keeps the players and groups over a reload.
const RECORD: &str = "voicechat";
const SAVED_GROUPS: &str = "groups";
/// How often permissions are asked for again, in ticks.
const PERMISSIONS_EVERY: u32 = 10;
/// How long players from before a reload have to be back, in ticks.
const SETTLED: u32 = 20;

/// The capabilities the plugin needs that the operator hasn't granted.
fn missing(ctx: Ctx) -> Vec<&'static str> {
    abi::CAPABILITIES.into_iter().filter(|&(number, _)| !ctx.has_capability(number)).map(|(_, name)| name).collect()
}

/// Whether voice chat can run. [`load`] registers nothing where it can't, so clients couldn't
/// connect to it.
pub fn granted(ctx: Ctx) -> bool {
    missing(ctx).is_empty()
}

/// Registers what the server has to know before it starts.
pub fn load(ctx: Ctx) -> abi::Result<()> {
    if ctx.write_default_config(config::DEFAULT).is_err() {
        ctx.log(WARN, &format!("config.toml couldn't be written: {}", ctx.last_error()));
    }
    let missing = missing(ctx);
    if !missing.is_empty() {
        ctx.log(WARN, &format!("Voice chat won't work: plugins/capabilities.toml doesn't grant voicechat {}", missing.join(", ")));
        return Ok(());
    }
    for channel in wire::CHANNELS_IN.into_iter().chain(wire::CHANNELS_OUT) {
        ctx.register_channel(channel)?;
    }
    for (node, granted_to) in [(LISTEN, EVERYONE), (SPEAK, EVERYONE), (GROUPS, EVERYONE), (ADMIN, OPERATORS)] {
        ctx.register_permission(node, granted_to)?;
    }
    ctx.register_channel(plasmo::CHANNEL)?;
    for node in [PRIORITY, BROADCAST, RANGE, WORLD, SERVER] {
        ctx.register_permission(node, OPERATORS)?;
    }
    for node in [WHISPER, GROUP_MIC] {
        ctx.register_permission(node, EVERYONE)?;
    }
    groups::register(ctx)?;
    commands().iter().try_for_each(|spec| ctx.register_command(spec))
}

fn commands() -> Vec<Tag> {
    let command = |words: &[&str], args: Vec<Tag>, optional_from: i32, permission: &str| {
        Tag::map([
            ("path", Tag::List(words.iter().map(|&word| Tag::str(word)).collect())),
            ("args", Tag::List(args)),
            ("optional_from", Tag::Int(optional_from)),
            ("permission", Tag::str(permission)),
            ("scope", Tag::str("live")),
            ("console", Tag::Byte(1)),
        ])
    };
    let argument = |name: &str, parser: &str, props: Tag| Tag::map([("name", Tag::str(name)), ("parser", Tag::str(parser)), ("props", props)]);
    let player = || argument("player", "entity", Tag::map([("single", Tag::Byte(1)), ("players", Tag::Byte(1))]));
    let suggested = |name: &str, parser: &str| Tag::map([("name", Tag::str(name)), ("parser", Tag::str(parser)), ("suggest", Tag::str("ask_server"))]);
    let group = suggested("group", "quoted_string");
    let mut specs = vec![
        command(&["voicechat"], vec![], 0, ""),
        command(&["voicechat", "help"], vec![], 0, ""),
        command(&["voicechat", "test"], vec![player()], 1, ADMIN),
        command(&["voicechat", "invite"], vec![player()], 1, ""),
        command(&["voicechat", "join"], vec![group.clone(), argument("password", "quoted_string", Tag::map([]))], 1, ""),
        command(&["voicechat", "leave"], vec![], 0, ""),
        command(&["groups"], vec![], 0, &node("command")),
        command(&["groups", "browse"], vec![argument("page", "integer", Tag::map([("min", Tag::Int(1))]))], 0, &node("browse")),
        command(&["groups", "create"], vec![suggested("flags", "greedy_string")], 0, &node("create")),
        command(&["groups", "join"], vec![group, argument("password", "greedy_string", Tag::map([]))], 1, &node("join")),
        command(&["groups", "invite"], vec![player()], 1, &node("invite")),
    ];
    let distance = || argument("distance", "integer", Tag::map([("min", Tag::Int(1)), ("max", Tag::Int(1_000_000))]));
    specs.push(command(&["voicechat", "priority"], vec![distance()], 0, PRIORITY));
    specs.push(command(&["voicechat", "normal"], vec![], 0, ""));
    for name in ["vbc", "vbroadcast"] {
        specs.push(command(&[name, "range"], vec![distance()], 1, RANGE));
        specs.push(command(&[name, "world"], vec![argument("world", "greedy_string", Tag::map([]))], 1, WORLD));
        specs.push(command(&[name, "server"], vec![], 0, SERVER));
        specs.push(command(&[name, "off"], vec![], 0, ""));
    }
    for action in ["leave", "info", "delete"] {
        specs.push(command(&["groups", action], vec![], 0, &node(action)));
    }
    for action in ["transfer", "kick", "ban", "unban"] {
        specs.push(command(&["groups", action], vec![suggested("player", "word")], 1, &node(if action == "unban" { "ban" } else { action })));
    }
    for flag in groups::FLAGS {
        specs.push(command(&["groups", "set", flag], vec![argument("value", "greedy_string", Tag::map([]))], 1, &node("set")));
    }
    for flag in ["permissions", "password"] {
        specs.push(command(&["groups", "unset", flag], vec![], 0, &node("unset")));
    }
    specs
}

/// Everything the plugin keeps while the worlds are open.
pub struct Game {
    hub: Arc<Mutex<Hub>>,
    voice: Option<Voice>,
    ticks: AtomicU32,
}

impl Game {
    /// Starts with the players and groups of `old`, which the host stopped in the middle of a call,
    /// or with those from before a reload.
    pub fn start(ctx: Ctx, old: Option<&Game>) -> Game {
        let text = ctx.config().unwrap_or_default();
        let config = Config::read(&text).unwrap_or_else(|why| {
            ctx.log(WARN, &format!("config.toml can't be used, so every setting has its default: {why}"));
            Config::default()
        });
        let mut hub = Hub::new(config);
        if hub.config.enable_plasmo {
            // Plasmo keys each player's saved activation and volume settings by this ID.
            if let Some(id) = ctx.read_persistent("server_id").and_then(|record| record.text("id")?.parse().ok()) {
                hub.server_id = id;
            } else if ctx.write_persistent("server_id", &Tag::map([("id", Tag::str(hub.server_id.to_string()))])).is_err() {
                ctx.log(WARN, "Couldn't save the Plasmo Voice server ID");
            }
        }
        let kept = old.map(|old| {
            old.stop();
            lock(&old.hub).save()
        });
        if let Some(saved) = kept.or_else(|| ctx.take_record(RECORD)).or_else(|| ctx.read_persistent(SAVED_GROUPS)) {
            hub.restore(&saved);
        }
        let hub = Arc::new(Mutex::new(hub));
        let voice = Voice::start(hub.clone()).inspect_err(|error| ctx.log(WARN, &format!("Voice chat couldn't start its thread: {error}"))).ok();
        Game { hub, voice, ticks: AtomicU32::new(0) }
    }

    /// Ends the voice thread. Nothing comes back after it.
    pub fn stop(&self) {
        if let Some(voice) = &self.voice {
            voice.stop();
        }
    }

    pub fn save(&self, ctx: Ctx) {
        let record = lock(&self.hub).save();
        if ctx.write_record(RECORD, &record).is_err() {
            ctx.log(WARN, &format!("Voice chat's groups couldn't be kept: {}", ctx.last_error()));
        }
        let groups = lock(&self.hub).persistent_groups();
        if ctx.write_persistent(SAVED_GROUPS, &groups).is_err() {
            ctx.log(WARN, &format!("Couldn't save persistent voice groups: {}", ctx.last_error()));
        }
    }

    // The hub's lock is never held while the host is called: the host may end a call where it is,
    // and the lock would stay.

    pub fn player_join(&self, ctx: Ctx, player: u64) {
        let (Ok(uuid), Ok(name)) = (ctx.player_uuid(player), ctx.player_name(player)) else { return };
        let (speak, listen) = (ctx.may(player, SPEAK), ctx.may(player, LISTEN));
        let access = access(ctx, player);
        let mut hub = lock(&self.hub);
        hub.join(uuid, player, name, Instant::now());
        hub.permit(player, speak, listen);
        hub.access(player, access);
        let group = hub.group_of(player).map(|(id, _)| id);
        drop(hub);
        if let Some(id) = group {
            self.check_membership(ctx, player, id);
        }
    }

    pub fn player_leave(&self, player: u64) {
        lock(&self.hub).leave(player);
    }

    pub fn plasmo(&self, player: u64, data: &[u8]) {
        let now = Instant::now();
        {
            let mut hub = lock(&self.hub);
            if !hub.accepts_plasmo(player, data.first() == Some(&10)) || !hub.admits(player, now) { return; }
        }
        if let Some(request) = plasmo::request(data) {
            lock(&self.hub).plasmo(player, request, now);
        }
    }

    pub fn payload(&self, ctx: Ctx, input: &[u8]) {
        let Some((player, channel, data)) = read_payload(input) else { return };
        if lock(&self.hub).player(player).is_none() {
            self.player_join(ctx, player);
        }
        if !lock(&self.hub).admits(player, Instant::now()) {
            return;
        }
        let Some(request) = wire::read_request(channel, data) else { return };
        if let wire::Request::Secret(version) = request {
            if !lock(&self.hub).greet(player, version) {
                let name = ctx.player_name(player).unwrap_or_default();
                ctx.log(INFO, &format!("{name} has a Simple Voice Chat this plugin doesn't speak with (protocol {version})"));
                ctx.tell(player, &text("incompatible_version", "This server has voice chat for version %s of %s. Install it to talk here.", vec![Tag::str("2.6.x"), Tag::str("Simple Voice Chat")]), false);
            }
            return;
        }
        let may = |action| ctx.may(player, &node(action));
        let groups = match &request {
            wire::Request::Create { password, .. } => ctx.may(player, GROUPS) && may("create") && may("flag.name") && (password.is_none() || may("flag.password")),
            wire::Request::Join { group, .. } => self.may_join(ctx, player, *group),
            wire::Request::Leave if !may("leave") => {
                ctx.tell(player, &denied(), false);
                return;
            }
            _ => true,
        };
        lock(&self.hub).request(player, request, groups);
    }

    pub fn tick(&self, ctx: Ctx) {
        let ticks = self.ticks.fetch_add(1, Relaxed).wrapping_add(1);
        let players = ctx.players();
        let permissions: Vec<_> = if ticks.is_multiple_of(PERMISSIONS_EVERY) {
            let known = lock(&self.hub).memberships();
            known.into_iter().map(|(player, group)| {
                if let Some(id) = group {
                    self.check_membership(ctx, player, id);
                }
                (player, ctx.may(player, SPEAK), ctx.may(player, LISTEN), access(ctx, player))
            }).collect()
        } else {
            Vec::new()
        };
        let mut hub = lock(&self.hub);
        for player in players {
            hub.place(player.handle, Place { world: player.world, at: player.at, spectator: player.game_mode == abi::SPECTATOR });
        }
        for (player, speak, listen, access) in permissions {
            hub.permit(player, speak, listen);
            hub.access(player, access);
        }
        if ticks == SETTLED {
            hub.settle();
        }
        if hub.vibrations.is_empty() { return; }
        let event = hub.config.sculk_event.clone();
        let sneaking = hub.config.sculk_sneaking;
        let speakers = std::mem::take(&mut hub.vibrations);
        drop(hub);
        for speaker in speakers {
            if let Err(status) = sculk::emit(ctx, speaker, &event, sneaking) && status.0 != -3 {
                ctx.log(WARN, &format!("Voice vibration {event} failed ({status:?}). Disabling it until reload"));
                lock(&self.hub).config.enable_sculk = false;
                break;
            }
        }
    }

    /// Sends and logs what has come up since the last time, here and on the voice thread.
    pub fn flush(&self, ctx: Ctx) {
        let (payloads, notices, tested, log) = {
            let mut hub = lock(&self.hub);
            let payloads = hub.payloads();
            (payloads, std::mem::take(&mut hub.notices), std::mem::take(&mut hub.tested), std::mem::take(&mut hub.log))
        };
        for payload in payloads {
            // It fails for a player who's leaving, whose client needs nothing more.
            let _ = ctx.send(payload.player, payload.channel, &payload.data);
        }
        for (player, notice) in notices {
            let (key, words) = match notice {
                Notice::MayNotSpeak => ("no_speak_permission", "You aren't allowed to speak in voice chat"),
                Notice::MayNotListen => ("no_listen_permission", "You aren't allowed to listen to voice chat"),
                Notice::MayNotGroup => ("no_group_permission", "You aren't allowed to use voice chat groups"),
                Notice::Group(message) => {
                    ctx.tell(player, &Tag::str(message), false);
                    continue;
                }
            };
            ctx.tell(player, &text(key, words, vec![]), true);
        }
        for (asked_by, name, how) in tested {
            let line = match how {
                Tested::Left => format!("The voice chat test of {name} ended, as they lost their connection"),
                Tested::Done { sent, received: 0, .. } => format!("{name} answered none of {sent} voice chat pings"),
                Tested::Done { sent, received, average } => {
                    format!("{name} answered {received} of {sent} voice chat pings, in {:.1} ms on average", average.as_secs_f64() * 1000.0)
                }
            };
            match asked_by {
                Some(player) => ctx.tell(player, &Tag::str(line), false),
                None => ctx.log(INFO, &line),
            }
        }
        for (warning, line) in log {
            ctx.log(if warning { WARN } else { INFO }, &line);
        }
    }

    // ---- commands ----

    pub fn command(&self, ctx: Ctx, input: &[u8]) {
        let Some(input) = Tag::decode(input) else { return };
        if let Some(suggest) = input.get("suggest") {
            let options = self.group_suggestions(ctx, &input, suggest);
            ctx.output(&options.encode());
            return;
        }
        match self.run(ctx, &input) {
            Ok(answer) => ctx.reply(&answer, false),
            Err(why) => ctx.reply(&why, true),
        }
    }

    fn run(&self, ctx: Ctx, input: &Tag) -> Result<Tag, Tag> {
        let addon = path(input, 0) == "groups";
        let word = path(input, 1);
        let sender = input.handle("player").filter(|_| input.text("sender") == Some("player"));
        let args = input.get("args");
        let argument = |name| args.and_then(|args| args.text(name));
        if matches!(path(input, 0), "vbc" | "vbroadcast") || matches!(word, "priority" | "normal") {
            let me = sender.ok_or_else(|| Tag::str("Only players can use this command"))?;
            let distance = args.and_then(|args| args.int("distance"));
            let scope = match word {
                "range" => Some(Scope::Range(distance.filter(|v| (1..=1_000_000).contains(v)).ok_or_else(|| Tag::str("Choose a positive radius"))? as u32)),
                "world" => {
                    let name = argument("world").unwrap_or_default();
                    let world = ctx.world_by_name(name).or_else(|_| ctx.world_by_name(&format!("minecraft:{name}"))).map_err(|_| Tag::str("Unknown world"))?;
                    Some(Scope::World(world))
                }
                "server" => Some(Scope::Server),
                _ => None,
            };
            let permissions = access(ctx, me);
            let mut hub = lock(&self.hub);
            hub.access(me, permissions);
            let priority = if word == "priority" {
                Some(i16::try_from(distance.unwrap_or(hub.config.priority_default_distance.into())).map_err(|_| Tag::str("Priority distance too large"))?)
            } else { None };
            return hub.mode(me, scope, priority);
        }
        let target = || args.and_then(|args| args.handle("player")).ok_or_else(|| Tag::str("Name a player"));
        let has_mod = |player| {
            if lock(&self.hub).has_mod(player) {
                return Ok(());
            }
            let name = ctx.player_name(player).unwrap_or_default();
            Err(text("player_no_voicechat", "%s doesn't have %s", vec![Tag::str(name), Tag::str("Simple Voice Chat or Plasmo Voice")]))
        };
        match word {
            "test" => {
                let player = target()?;
                has_mod(player)?;
                let mut hub = lock(&self.hub);
                if !hub.is_connected(player) {
                    return Err(text("client_not_connected", "Their client isn't connected to voice chat", vec![]));
                }
                if !hub.start_test(player, sender) {
                    return Err(Tag::str("They're being tested already"));
                }
                Ok(Tag::str("Testing their voice chat connection. This takes about 5 seconds"))
            }
            _ if addon || matches!(word, "invite" | "join" | "leave") => {
                if !lock(&self.hub).config.enable_groups {
                    return Err(text("groups_disabled", "This server has no voice chat groups", vec![]));
                }
                let action = match word { "" => "browse", "unban" => "ban", _ => word };
                if let Some(me) = sender {
                    if action != "browse" {
                        has_mod(me)?;
                    }
                    if (addon && !ctx.may(me, &node("command"))) || !ctx.may(me, &node(action)) || (action != "leave" && !ctx.may(me, GROUPS)) {
                        return Err(denied());
                    }
                }
                if action == "browse" {
                    return self.browse(ctx, sender, args.and_then(|a| a.int("page")).unwrap_or(1) as usize);
                }
                if action == "create" {
                    return self.create_group(ctx, sender, argument("flags").unwrap_or(""));
                }
                let me = sender.ok_or_else(|| Tag::str("Only players can use this command"))?;
                if !matches!(action, "join" | "leave") {
                    self.require_group(ctx, me, action)?;
                }
                match word {
                    "invite" => {
                        let player = target()?;
                        self.invite(ctx, me, player, has_mod)
                    }
                    "join" => self.join(ctx, me, argument("group").unwrap_or_default(), argument("password")),
                    "leave" => {
                        let mut hub = lock(&self.hub);
                        if hub.group_of(me).is_none() {
                            return Err(not_in_group());
                        }
                        hub.leave_group(me);
                        Ok(text("leave_successful", "You left the group", vec![]))
                    }
                    _ => self.manage_group(ctx, me, word, path(input, 2), argument("value").or_else(|| argument("player"))),
                }
            }
            _ => Ok(Tag::str(
                "/groups browse or /groups create name: <name>\n\
                 /voicechat priority [distance] or /voicechat normal\n\
                 /vbc range <radius>, world <name>, server or off\n\
                 /voicechat test <player>: how good a player's connection is\n\
                 /voicechat invite <player>: ask a player into your group\n\
                 /voicechat join <group> [<password>]: join a group\n\
                 /voicechat leave: leave your group",
            )),
        }
    }

    fn create_group(&self, ctx: Ctx, sender: Option<u64>, flags: &str) -> Result<Tag, Tag> {
        let name = sender.and_then(|me| ctx.player_name(me).ok()).unwrap_or_else(|| "Server".into());
        let group = crate::hub::Group::create(&name, flags, |flag| sender.is_none_or(|me| ctx.may(me, &node(&format!("flag.{flag}")))))?;
        if let Some(me) = sender {
            if !can_access(ctx, me, &group.permissions, "join.all") {
                return Err(denied());
            }
        } else if !group.persistent {
            return Err(Tag::str("Use persistent:true to create a group from the console"));
        }
        let mut hub = lock(&self.hub);
        let owner = sender.and_then(|me| hub.player(me));
        let id = hub.create_group(owner, group);
        Ok(Tag::str(format!("Created voice group {} ({})", hub.group(id).unwrap().name, hyphenated(id))))
    }

    fn require_group(&self, ctx: Ctx, me: u64, action: &str) -> Result<(), Tag> {
        let owner = {
            let hub = lock(&self.hub);
            let (_, group) = hub.group_of(me).ok_or_else(not_in_group)?;
            hub.player(me).is_some_and(|player| group.owns(player))
        };
        if !groups::may_manage(action, owner, |suffix| ctx.may(me, &node(suffix))) {
            return Err(denied());
        }
        Ok(())
    }

    fn invite(&self, ctx: Ctx, me: u64, player: u64, has_mod: impl Fn(u64) -> Result<(), Tag>) -> Result<Tag, Tag> {
        has_mod(player)?;
        let (id, name) = {
            let hub = lock(&self.hub);
            let (id, group) = hub.group_of(me).ok_or_else(not_in_group)?;
            (id, group.name.clone())
        };
        if !self.may_join(ctx, player, id) {
            return Err(Tag::str("That player doesn't have permission to join"));
        }
        let code = lock(&self.hub).invite(id, player)?.map(|code| format!(" {code}")).unwrap_or_default();
        let command = format!("/voicechat join {}{code}", hyphenated(id));
        let Tag::Map(mut accept) = text("accept_invite", "ACCEPT", vec![]) else { unreachable!("text gives a map") };
        accept.push(("color".into(), Tag::str("green")));
        accept.push(("click_event".into(), Tag::map([("action", Tag::str("run_command")), ("command", Tag::str(command))])));
        accept.push(("hover_event".into(), Tag::map([("action", Tag::str("show_text")), ("value", text("accept_invite.hover", "Click to join the group", vec![]))])));
        let accept = Tag::map([("text", Tag::str("[")), ("extra", Tag::List(vec![Tag::Map(accept), Tag::map([("text", Tag::str("]"))])]))]);
        let mine = ctx.player_name(me).unwrap_or_default();
        ctx.tell(player, &text("invite", "%s asks you into the voice chat group %s. %s", vec![component(&mine), component(&name), accept]), false);
        let theirs = ctx.player_name(player).unwrap_or_default();
        Ok(text("invite_successful", "You invited %s", vec![Tag::str(theirs)]))
    }

    fn join(&self, ctx: Ctx, me: u64, group: &str, password: Option<&str>) -> Result<Tag, Tag> {
        let hub = lock(&self.hub);
        let mut found = hub.groups().filter(|(id, it)| it.name == group || hyphenated(*id) == group.to_ascii_lowercase()).map(|(id, it)| (id, it.name.clone()));
        let (id, name) = found.next().ok_or_else(|| text("group_does_not_exist", "There's no such group", vec![]))?;
        if found.next().is_some() {
            return Err(text("group_name_not_unique", "More than one group has that name", vec![]));
        }
        drop(found);
        if hub.player(me).is_some_and(|player| hub.group(id).is_some_and(|group| group.banned.contains_key(&player))) {
            return Err(Tag::str("You're banned from that group"));
        }
        drop(hub);
        if !self.may_join(ctx, me, id) {
            return Err(denied());
        }
        if !lock(&self.hub).join_group(me, id, password) {
            return Err(text("wrong_password", "That's not the group's password", vec![]));
        }
        Ok(text("join_successful", "You joined the group %s", vec![Tag::str(name)]))
    }

    fn may_join(&self, ctx: Ctx, player: u64, id: u128) -> bool {
        let Some(nodes) = lock(&self.hub).group(id).map(|g| g.permissions.clone()) else { return false };
        ctx.may(player, GROUPS) && ctx.may(player, &node("join")) && can_access(ctx, player, &nodes, "join.all")
    }

    fn check_membership(&self, ctx: Ctx, player: u64, id: u128) {
        if !self.may_join(ctx, player, id) {
            lock(&self.hub).leave_group(player);
            ctx.tell(player, &denied(), false);
        }
    }

    fn manage_group(&self, ctx: Ctx, me: u64, action: &str, flag: &str, value: Option<&str>) -> Result<Tag, Tag> {
        if matches!(action, "set" | "unset") && !ctx.may(me, &node(&format!("flag.{flag}"))) {
            return Err(denied());
        }
        let mut hub = lock(&self.hub);
        let player = hub.player(me).ok_or_else(not_in_group)?;
        let (id, group) = hub.group_of(me).ok_or_else(not_in_group)?;
        let members: Vec<_> = hub.group_players(id).collect();
        let message = match action {
            "info" => return Ok(Tag::str(format!("{}\n{}", summary(id, group, members.len()), group.members.values().cloned().collect::<Vec<_>>().join(", ")))),
            "delete" => {
                hub.delete_group(id);
                "Deleted the voice group".to_owned()
            }
            "set" | "unset" => {
                hub.update_group(id, |group| group.set(flag, value))?;
                format!("{} group {flag}", if action == "set" { "Updated" } else { "Removed" })
            }
            "kick" | "ban" | "unban" | "transfer" => hub.moderate(id, player, action, value.ok_or_else(|| Tag::str("Name a player"))?)?,
            _ => return Err(Tag::str("Unknown group command")),
        };
        drop(hub);
        let message = Tag::str(message);
        for member in members {
            if flag == "permissions" && action == "set" {
                self.check_membership(ctx, member, id);
            }
            if member != me {
                ctx.tell(member, &message, false);
            }
        }
        Ok(message)
    }

    fn browse(&self, ctx: Ctx, sender: Option<u64>, page: usize) -> Result<Tag, Tag> {
        let mut groups: Vec<_> = {
            let hub = lock(&self.hub);
            hub.groups().map(|(id, group)| (id, hub.group_players(id).count(), group.permissions.clone())).collect()
        };
        if let Some(me) = sender {
            groups.retain(|(_, _, nodes)| can_access(ctx, me, nodes, "browse.all"));
        }
        if groups.is_empty() {
            return Ok(Tag::str("No voice groups. Use /groups create to start one"));
        }
        groups.sort_by_key(|(_, online, _)| std::cmp::Reverse(*online));
        let pages = groups.len().div_ceil(3);
        if !(1..=pages).contains(&page) {
            return Err(Tag::str("Page not found"));
        }
        let hub = lock(&self.hub);
        let mut entries = vec![];
        for (id, count, _) in groups.into_iter().skip((page - 1) * 3).take(3) {
            let Some(group) = hub.group(id) else { continue };
            let click = if group.password.is_some() { "suggest_command" } else { "run_command" };
            let command = format!("/groups join {}{}", hyphenated(id), if group.password.is_some() { " " } else { "" });
            entries.push(Tag::map([
                ("text", Tag::str(format!("\n{}", summary(id, group, count)))),
                ("click_event", Tag::map([("action", Tag::str(click)), ("command", Tag::str(command))])),
            ]));
        }
        Ok(Tag::map([("text", Tag::str(format!("Voice groups, page {page}/{pages}"))), ("extra", Tag::List(entries))]))
    }

    fn group_suggestions(&self, ctx: Ctx, input: &Tag, suggest: &Tag) -> Tag {
        let Some(me) = input.handle("player") else { return Tag::List(vec![]) };
        let addon = path(input, 0) == "groups";
        let enabled = lock(&self.hub).config.enable_groups;
        if !enabled || !ctx.may(me, GROUPS) || (addon && !ctx.may(me, &node("command"))) {
            return Tag::List(vec![]);
        }
        let action = path(input, 1);
        match suggest.text("arg") {
            Some("group") if ctx.may(me, &node("join")) => {
                let groups: Vec<_> = lock(&self.hub).groups().map(|(id, g)| (id, g.name.clone(), g.permissions.clone())).collect();
                Tag::List(groups.into_iter().filter(|(_, _, nodes)| can_access(ctx, me, nodes, "join.all"))
                    .map(|(id, name, _)| Tag::str(if addon { hyphenated(id) } else { quoted(&name) })).collect())
            }
            Some("flags") => {
                let partial = suggest.text("partial").unwrap_or("");
                let start = partial.rfind(' ').map_or(0, |i| i + 1);
                let flags = groups::FLAGS.into_iter().filter(|flag| ctx.may(me, &node(&format!("flag.{flag}"))))
                    .map(|flag| format!("{flag}:")).filter(|flag| !partial[..start].split_whitespace().any(|token| token.starts_with(flag)));
                Tag::map([("options", Tag::List(flags.map(Tag::str).collect())), ("from", Tag::Int(partial[..start].encode_utf16().count() as i32))])
            }
            Some("player") => {
                let permission = if action == "unban" { "ban" } else { action };
                if self.require_group(ctx, me, permission).is_err() {
                    return Tag::List(vec![]);
                }
                let hub = lock(&self.hub);
                let Some((_, group)) = hub.group_of(me) else { return Tag::List(vec![]) };
                let names = match action {
                    "unban" => group.banned.values().map(Tag::str).collect(),
                    "ban" => hub.player_names().filter(|(id, _)| !group.owns(*id) && !group.banned.contains_key(id)).map(|(_, name)| Tag::str(name)).collect(),
                    _ => group.members.iter().filter(|(id, _)| !group.owns(**id)).map(|(_, name)| Tag::str(name)).collect(),
                };
                Tag::List(names)
            }
            _ => Tag::List(vec![]),
        }
    }
}

fn summary(id: u128, group: &crate::hub::Group, count: usize) -> String {
    let owner = group.owner.as_ref().map_or("Server", |(_, name)| name.as_str());
    let locked = if group.password.is_some() { ", password required" } else { "" };
    let persistent = if group.persistent { ", persistent" } else { "" };
    format!("{} ({})\n{count} online, owned by {owner}{locked}{persistent}", group.name, hyphenated(id))
}

fn path(input: &Tag, index: usize) -> &str {
    if let Some(Tag::List(words)) = input.get("path") && let Some(Tag::Str(word)) = words.get(index) { word } else { "" }
}

fn can_access(ctx: Ctx, player: u64, permissions: &[String], bypass: &str) -> bool {
    groups::allowed(permissions, |permission| ctx.may(player, permission)) || ctx.may(player, &node(bypass))
}

fn denied() -> Tag {
    text("no_group_permission", "You aren't allowed to do that in voice groups", vec![])
}

fn not_in_group() -> Tag {
    text("not_in_group", "You aren't in a group", vec![])
}

/// The mod's own message `key` in the player's language, or `words` where it's not installed.
/// `with` fills in its `%s`, and all of them are of one kind.
fn text(key: &str, words: &str, with: Vec<Tag>) -> Tag {
    let mut entries = vec![("translate".to_owned(), Tag::str(format!("message.voicechat.{key}"))), ("fallback".to_owned(), Tag::str(words))];
    if !with.is_empty() {
        entries.push(("with".to_owned(), Tag::List(with)));
    }
    Tag::Map(entries)
}

/// `words` as a map, for a list that has other maps.
fn component(words: &str) -> Tag {
    Tag::map([("text", Tag::str(words))])
}

/// `text` as a quoted word of a command.
fn quoted(text: &str) -> String {
    format!("\"{}\"", text.replace('\\', "\\\\").replace('"', "\\\""))
}

fn hyphenated(id: u128) -> String {
    let hex = format!("{id:032x}");
    [&hex[..8], &hex[8..12], &hex[12..16], &hex[16..20], &hex[20..]].join("-")
}

/// The player, the channel and the data of a payload call.
fn read_payload(input: &[u8]) -> Option<(u64, &str, &[u8])> {
    let player = u64::from_le_bytes(input.get(..8)?.try_into().ok()?);
    let len = u32::from_le_bytes(input.get(8..12)?.try_into().ok()?) as usize;
    let (channel, data) = input[12..].split_at_checked(len)?;
    Some((player, std::str::from_utf8(channel).ok()?, data))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn groups_console_creation_and_paged_browsing() {
        let game = Game { hub: Arc::new(Mutex::new(Hub::new(Config::default()))), voice: None, ticks: AtomicU32::new(0) };
        let run = |action: &str, args| {
            let spec = commands().into_iter().find(|spec| path(spec, 0) == "groups" && path(spec, 1) == action).unwrap();
            let input = Tag::map([("path", spec.get("path").unwrap().clone()), ("sender", Tag::str("console")), ("args", args)]);
            game.run(Ctx(0), &input)
        };
        assert!(run("create", Tag::map([])).is_err());
        for i in 1..=4 {
            run("create", Tag::map([("flags", Tag::str(format!("name:Team {i} persistent:true password:secret")))])).unwrap();
        }
        let first = run("", Tag::map([])).unwrap();
        assert!(matches!(first.get("extra"), Some(Tag::List(entries)) if entries.len() == 3));
        assert!(!format!("{first:?}").contains("secret"));
        let last = run("browse", Tag::map([("page", Tag::Int(2))])).unwrap();
        assert!(matches!(last.get("extra"), Some(Tag::List(entries)) if entries.len() == 1));
        assert!(run("browse", Tag::map([("page", Tag::Int(3))])).is_err());
    }

    #[test]
    fn a_groups_id_reads_as_java_writes_it() {
        assert_eq!(hyphenated(0x58bc9ae9_c7a8_45e4_a11c_efbb67199425), "58bc9ae9-c7a8-45e4-a11c-efbb67199425");
        assert_eq!(hyphenated(1), "00000000-0000-0000-0000-000000000001");
    }

    #[test]
    fn a_name_in_a_command_is_escaped() {
        assert_eq!(quoted(r#"a "b" \"#), r#""a \"b\" \\""#);
    }

    #[test]
    fn a_payload_that_lies_about_its_channel_is_refused() {
        let mut input = 7u64.to_le_bytes().to_vec();
        input.extend(2u32.to_le_bytes());
        input.extend(b"abc");
        assert_eq!(read_payload(&input), Some((7, "ab", &b"c"[..])));
        input[8] = 9;
        assert_eq!(read_payload(&input), None);
        assert_eq!(read_payload(&input[..10]), None);
    }
}
