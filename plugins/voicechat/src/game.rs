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
    hub::{Hub, Notice, Place, Tested},
    voice::{Voice, lock},
    wire,
};

const LISTEN: &str = "voicechat.listen";
const SPEAK: &str = "voicechat.speak";
const GROUPS: &str = "voicechat.groups";
const ADMIN: &str = "voicechat.admin";

/// The record that keeps the players and groups over a reload.
const RECORD: &str = "voicechat";
/// How often permissions are asked for again, in ticks.
const PERMISSIONS_EVERY: u32 = 10;
/// How long players from before a reload have to be back, in ticks.
const SETTLED: u32 = 20;

/// Registers what the server has to know before it starts.
pub fn load(ctx: Ctx) -> abi::Result<()> {
    if ctx.write_default_config(config::DEFAULT).is_err() {
        ctx.log(WARN, &format!("config.toml couldn't be written: {}", ctx.last_error()));
    }
    let missing: Vec<&str> = abi::CAPABILITIES.into_iter().filter(|&(number, _)| !ctx.has_capability(number)).map(|(_, name)| name).collect();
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
    let group = Tag::map([("name", Tag::str("group")), ("parser", Tag::str("quoted_string")), ("suggest", Tag::str("ask_server"))]);
    vec![
        command(&["voicechat"], vec![], 0, ""),
        command(&["voicechat", "help"], vec![], 0, ""),
        command(&["voicechat", "test"], vec![player()], 1, ADMIN),
        command(&["voicechat", "invite"], vec![player()], 1, ""),
        command(&["voicechat", "join"], vec![group, argument("password", "quoted_string", Tag::map([]))], 1, ""),
        command(&["voicechat", "leave"], vec![], 0, ""),
    ]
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
        let kept = old.map(|old| {
            old.stop();
            lock(&old.hub).save()
        });
        if let Some(saved) = kept.or_else(|| ctx.take_record(RECORD)) {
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
    }

    // The hub's lock is never held while the host is called: the host may end a call where it is,
    // and the lock would stay.

    pub fn player_join(&self, ctx: Ctx, player: u64) {
        let (Ok(uuid), Ok(name)) = (ctx.player_uuid(player), ctx.player_name(player)) else { return };
        let (speak, listen) = (ctx.may(player, SPEAK), ctx.may(player, LISTEN));
        let mut hub = lock(&self.hub);
        hub.join(uuid, player, name, Instant::now());
        hub.permit(player, speak, listen);
    }

    pub fn player_leave(&self, player: u64) {
        lock(&self.hub).leave(player);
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
        let groups = ctx.may(player, GROUPS);
        lock(&self.hub).request(player, request, groups);
    }

    pub fn tick(&self, ctx: Ctx) {
        let ticks = self.ticks.fetch_add(1, Relaxed).wrapping_add(1);
        let players = ctx.players();
        let permissions: Vec<(u64, bool, bool)> = if ticks.is_multiple_of(PERMISSIONS_EVERY) {
            let known = lock(&self.hub).handles();
            known.into_iter().map(|player| (player, ctx.may(player, SPEAK), ctx.may(player, LISTEN))).collect()
        } else {
            Vec::new()
        };
        let mut hub = lock(&self.hub);
        for player in players {
            hub.place(player.handle, Place { world: player.world, at: player.at, spectator: player.game_mode == abi::SPECTATOR });
        }
        for (player, speak, listen) in permissions {
            hub.permit(player, speak, listen);
        }
        if ticks == SETTLED {
            hub.settle();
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
        if input.get("suggest").is_some() {
            let names = lock(&self.hub).groups().map(|(_, group)| Tag::str(quoted(&group.name))).collect();
            ctx.output(&Tag::List(names).encode());
            return;
        }
        match self.run(ctx, &input) {
            Ok(answer) => ctx.reply(&answer, false),
            Err(why) => ctx.reply(&why, true),
        }
    }

    fn run(&self, ctx: Ctx, input: &Tag) -> Result<Tag, Tag> {
        let word = match input.get("path") {
            Some(Tag::List(words)) => words.get(1).and_then(|word| if let Tag::Str(word) = word { Some(word.as_str()) } else { None }).unwrap_or("help"),
            _ => "help",
        };
        let sender = input.handle("player").filter(|_| input.text("sender") == Some("player"));
        let args = input.get("args");
        let argument = |name| args.and_then(|args| args.text(name));
        let target = || args.and_then(|args| args.handle("player")).ok_or_else(|| Tag::str("Name a player"));
        let has_mod = |player| {
            if lock(&self.hub).has_mod(player) {
                return Ok(());
            }
            let name = ctx.player_name(player).unwrap_or_default();
            Err(text("player_no_voicechat", "%s doesn't have %s", vec![Tag::str(name), Tag::str("Simple Voice Chat")]))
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
            "invite" | "join" | "leave" => {
                let me = sender.ok_or_else(|| Tag::str("Only players can use this command"))?;
                has_mod(me)?;
                if !lock(&self.hub).config.enable_groups {
                    return Err(text("groups_disabled", "This server has no voice chat groups", vec![]));
                }
                match word {
                    "invite" => {
                        let player = target()?;
                        self.invite(ctx, me, player, has_mod)
                    }
                    "join" => self.join(ctx, me, argument("group").unwrap_or_default(), argument("password")),
                    _ => {
                        let mut hub = lock(&self.hub);
                        if hub.group_of(me).is_none() {
                            return Err(not_in_group());
                        }
                        hub.leave_group(me);
                        Ok(text("leave_successful", "You left the group", vec![]))
                    }
                }
            }
            _ => Ok(Tag::str(
                "/voicechat test <player>: how good a player's connection is\n\
                 /voicechat invite <player>: ask a player into your group\n\
                 /voicechat join <group> [<password>]: join a group\n\
                 /voicechat leave: leave your group",
            )),
        }
    }

    fn invite(&self, ctx: Ctx, me: u64, player: u64, has_mod: impl Fn(u64) -> Result<(), Tag>) -> Result<Tag, Tag> {
        let (name, command) = {
            let hub = lock(&self.hub);
            let (id, group) = hub.group_of(me).ok_or_else(not_in_group)?;
            let password = group.password.as_ref().map(|word| format!(" {}", quoted(word))).unwrap_or_default();
            (group.name.clone(), format!("/voicechat join {}{password}", hyphenated(id)))
        };
        has_mod(player)?;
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
        if !ctx.may(me, GROUPS) {
            return Err(text("no_group_permission", "You aren't allowed to use voice chat groups", vec![]));
        }
        let mut hub = lock(&self.hub);
        let mut found = hub.groups().filter(|(id, it)| it.name == group || hyphenated(*id) == group.to_ascii_lowercase()).map(|(id, it)| (id, it.name.clone()));
        let (id, name) = found.next().ok_or_else(|| text("group_does_not_exist", "There's no such group", vec![]))?;
        if found.next().is_some() {
            return Err(text("group_name_not_unique", "More than one group has that name", vec![]));
        }
        drop(found);
        if !hub.join_group(me, id, password) {
            return Err(text("wrong_password", "That's not the group's password", vec![]));
        }
        Ok(text("join_successful", "You joined the group %s", vec![Tag::str(name)]))
    }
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
