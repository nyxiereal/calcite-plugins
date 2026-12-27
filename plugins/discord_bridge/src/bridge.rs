//! The bridge: what it keeps between the host's calls, and what it does in each.
//!
//! Everything runs on the server's threads, in calls that only queue and decide. The host does the
//! network's work elsewhere and calls back with the results as a tick starts.

use std::{
    collections::{HashMap, HashSet, VecDeque},
    hash::{DefaultHasher, Hash, Hasher},
};

use serde_json::{Value, json};
use twilight_model::{
    application::interaction::{Interaction, InteractionData, InteractionType, application_command::CommandOptionValue},
    channel::message::AllowedMentions,
    gateway::{
        payload::outgoing::update_presence::UpdatePresencePayload,
        presence::{Activity, ActivityType, MinimalActivity, Status as Presence},
    },
    guild::Permissions,
    id::{Id, marker::{ApplicationMarker, ChannelMarker, GuildMarker}},
};

use calcite_nbt::Tag;

use crate::{
    abi::{self, Ctx, INFO, Player, WARN},
    config::{Channel, Config, Webhook},
    game::{self, Advancement, Cause},
    gateway::{Gateway, Pace, State, Step},
    incoming::{self, Guild, Limits, Role},
    names,
    outbox::{Format, Line, Outbox, Sender, mentions},
    rest::{Answer, Outcome, Request, Rest},
    template::{fill, fill_text},
    text::{Allowed, cut, escape, printable, printable_lines},
};

pub const ON_HTTP: u32 = 1;
pub const ON_SOCKET: u32 = 2;
pub const ON_ADVANCEMENTS: u32 = 3;

/// Discord's code for a channel or a thread that isn't there.
const UNKNOWN_CHANNEL: u64 = 10003;

const TOKEN_FILE: &str = "token.txt";
/// The record the queues are kept in over a reload.
const QUEUES: &str = "queues";
/// The record of how often new gateway sessions were started, which a crash doesn't clear, and of who the
/// bot is, so that its webhooks can be found before the next session starts.
const PACE: &str = "pace";
const USER_AGENT: &str = concat!("DiscordBot (https://github.com/nyxiereal/calcite-plugins, ", env!("CARGO_PKG_VERSION"), ")");

const SECOND: i64 = 1000;
const MINUTE: i64 = 60 * SECOND;
/// A little less than a tick takes.
const TICK_MS: i64 = 45;
/// An interaction has to be answered within 3 seconds.
const ANSWER_MS: i64 = 2500;
/// How long a stopping server waits for its last messages.
const LAST_WORDS_MS: i32 = 4000;
const HTTP_MS: i32 = 15_000;
const MAX_TO_GAME: usize = 100;
/// How many relayed messages are remembered, to show their edits.
const MAX_SEEN: usize = 500;
/// How often each player's advancements are looked at, in ticks, and the most players looked at in one,
/// as each takes over a hundred of the host's calls.
const ADVANCEMENT_TICKS: usize = 60;
const MAX_LOOKS: usize = 3;
/// How much of what the gateway sent is read in a tick, in bytes, with some added for each message. The
/// host ends the plugin when a tick's work takes too long, and a resume can bring thousands at once.
const MAX_READ: usize = 16_384;
const READ_COST: usize = 1024;
/// How many messages of the gateway's may wait to be read.
const MAX_FRAMES: usize = 5000;
/// The longest list of roles that's read.
const MAX_ROLES_BYTES: usize = 400_000;
/// How many channels' names are asked for in a minute, and for one message, and how many are kept.
const MAX_LOOKUPS: u32 = 20;
const MAX_NAMED: usize = 5;
const MAX_CHANNELS: usize = 500;
/// How long a socket whose session went on elsewhere stays open for Discord to close.
const OLD_SOCKET_MS: i64 = MINUTE;

const GREEN: u32 = 0x4FA85B;
const GRAY: u32 = 0x8B8F96;
const RED: u32 = 0xC94F4F;
const GOLD: u32 = 0xD19A2A;

/// What an answer from Discord is for.
#[derive(Clone, Debug, PartialEq)]
pub enum Kind {
    Gateway,
    Channel(u64),
    Webhooks(u64),
    NewWebhook(u64),
    /// Where a webhook from the config sends to.
    Hook(u64),
    /// A message, and whether it's already in its simplest form.
    Message(u64, bool),
    Roles(u64),
    /// A channel that a message named, after its server.
    Named(u64, u64),
    Command,
    Reply,
    /// The answer to `/whitelist` that says a name is being looked up.
    Pending(Listing),
    /// Mojang profile lookup for the requested name.
    Lookup(Listing),
    Topic,
}

/// A name that someone on Discord wants on the whitelist.
#[derive(Clone, Debug, PartialEq)]
pub struct Listing {
    name: String,
    /// Who asked, for the log.
    who: String,
    interaction: u64,
    /// The interaction's token, which edits its answer.
    token: String,
}

impl Listing {
    fn route(&self) -> String {
        format!("lookup {}", self.interaction)
    }
}

/// How messages get to a channel.
#[derive(Clone, Debug, PartialEq)]
enum Way {
    /// Still being found out.
    Asking,
    Webhook(Webhook),
    Bot,
    /// Nothing works, for this reason, until the time given.
    Blocked(String, i64),
}

struct Link {
    id: Id<ChannelMarker>,
    settings: Channel,
    name: Option<String>,
    guild: Option<Id<GuildMarker>>,
    /// The channel a thread is in, which has its webhooks.
    parent: Option<Id<ChannelMarker>>,
    /// Whether `parent` was only made out from where the webhook sends to.
    guessed: bool,
    /// Whether it's known if this is a thread. Until then a webhook would send to the channel it's in.
    placed: bool,
    way: Way,
    /// Whether a webhook of the bridge's own went missing once, so it isn't made over and over.
    remade_at: i64,
    outbox: Outbox,
    /// A message to send before the rest, after the way it was to go was refused.
    again: Option<(Value, bool)>,
    topic: Option<String>,
    topic_at: i64,
    /// Whether its webhooks are to be looked at once the gateway has said who the bot is.
    held: bool,
}

impl Link {
    fn new(settings: Channel, id: Id<ChannelMarker>) -> Link {
        let way = settings.webhook().map_or(Way::Asking, Way::Webhook);
        Link { id, settings, name: None, guild: None, parent: None, guessed: false, placed: false, way, remade_at: i64::MIN / 2, outbox: Outbox::default(), again: None, topic: None, topic_at: i64::MIN / 2, held: false }
    }

    /// The path and the route of the channel's messages.
    fn path(&self) -> Option<(String, String)> {
        match &self.way {
            Way::Webhook(_) if !self.placed => None,
            Way::Webhook(hook) => {
                let thread = self.parent.map_or(String::new(), |_| format!("&thread_id={}", self.id));
                Some((format!("/webhooks/{}/{}?wait=true{thread}", hook.id, hook.token), format!("webhook {}", hook.id)))
            }
            Way::Bot => Some((format!("/channels/{}/messages", self.id), format!("message {}", self.id))),
            Way::Asking | Way::Blocked(..) => None,
        }
    }
}

pub struct Bridge {
    config: Config,
    /// Why the config can't be used, if it can't.
    problem: Option<String>,
    secrets: Vec<String>,
    mentions: AllowedMentions,
    server: Sender,
    gateway: Option<Gateway>,
    socket: Option<u64>,
    /// The socket from before, open until the new one has the session.
    old_socket: Option<u64>,
    old_until: i64,
    /// What the socket brought and isn't read yet, and at the end why it closed.
    frames: VecDeque<Result<Vec<u8>, String>>,
    /// When reading began in this tick, and how much was read.
    read: (i64, usize),
    pace: Pace,
    rest: Rest<Kind>,
    /// The request that's being handed to the host.
    sending: Option<Request<Kind>>,
    /// Whether new settings are being put into use.
    applying: bool,
    links: Vec<Link>,
    guilds: HashMap<u64, Guild>,
    /// When a minute of asking for channels' names began, and how many were asked for.
    lookups: (i64, u32),
    app: Option<Id<ApplicationMarker>>,
    me: Option<u64>,
    /// The servers the slash commands were sent to.
    commanded: HashSet<u64>,
    lines: Option<(Tag, Tag)>,
    to_game: VecDeque<Tag>,
    missed: usize,
    window: (i64, u32),
    seen: VecDeque<(u64, String)>,
    warned_blank: bool,
    ticks: u64,
    players: Vec<Player>,
    max_players: i32,
    presence: String,
    presence_at: i64,
    advancements: Vec<Advancement>,
    /// Which advancements each player has, a bit each, once they were looked at.
    done: HashMap<u128, u128>,
    /// Those who joined and weren't looked at yet.
    joined: VecDeque<u64>,
    /// The last mob that hurt each player, and when.
    hurt: HashMap<u128, (Tag, u64, i64)>,
    nonce: u64,
    sent: u64,
    received: u64,
    /// Whether the queues were just saved for the next version, which may not have loaded.
    saved: bool,
    stopping: bool,
}

/// The settings from the config's text, with the reason they can't be used if there's one.
fn read_config(ctx: Ctx, text: &str) -> Result<Config, String> {
    let token = ctx.read_file(TOKEN_FILE).ok();
    Config::read(text, token.as_deref())
}

fn read_pace(ctx: Ctx) -> Pace {
    let record = ctx.read_record(PACE);
    let read = |record: Tag| Some(Pace { short: record.int("short")?.try_into().ok()?, last: record.int("last")? });
    record.and_then(read).unwrap_or_default()
}

impl Bridge {
    pub fn start(ctx: Ctx) -> Bridge {
        let (config, problem) = match ctx.config().map_err(|_| "config.toml can't be read".into()).and_then(|text| read_config(ctx, &text)) {
            Ok(config) => (config, None),
            Err(problem) => (Config::default(), Some(problem)),
        };
        let mut bridge = Bridge {
            config: Config::default(),
            problem: None,
            secrets: Vec::new(),
            mentions: mentions(false, false, false),
            server: Sender::default(),
            gateway: None,
            socket: None,
            old_socket: None,
            old_until: 0,
            frames: VecDeque::new(),
            read: (0, 0),
            pace: read_pace(ctx),
            rest: Rest::default(),
            sending: None,
            applying: false,
            links: Vec::new(),
            guilds: HashMap::new(),
            lookups: (0, 0),
            app: None,
            me: None,
            commanded: HashSet::new(),
            lines: None,
            to_game: VecDeque::new(),
            missed: 0,
            window: (0, 0),
            seen: VecDeque::new(),
            warned_blank: false,
            ticks: 0,
            players: Vec::new(),
            max_players: 0,
            presence: String::new(),
            presence_at: i64::MIN / 2,
            advancements: game::advancements(),
            done: HashMap::new(),
            joined: VecDeque::new(),
            hurt: HashMap::new(),
            nonce: 0,
            sent: 0,
            received: 0,
            saved: false,
            stopping: false,
        };
        bridge.apply(ctx, config, problem);
        bridge.remember_bot(ctx);
        bridge
    }

    /// Who the bot is, from before a reload or a crash, if its token is still the same.
    fn remember_bot(&mut self, ctx: Ctx) {
        let Some(record) = ctx.read_record(PACE).filter(|record| record.int("token") == Some(self.token_mark())) else { return };
        let id = |name: &str| record.int(name).map(|id| id as u64).filter(|&id| id != 0);
        (self.app, self.me) = (id("app").and_then(Id::new_checked), id("me"));
    }

    /// What tells one token from another, without being one.
    fn token_mark(&self) -> i64 {
        let mut hasher = DefaultHasher::new();
        self.config.token.hash(&mut hasher);
        hasher.finish() as i64
    }

    /// Puts settings into use. What waits for a channel that's still linked goes on waiting.
    fn apply(&mut self, ctx: Ctx, config: Config, problem: Option<String>) {
        self.applying = true;
        if let Some(problem) = &problem {
            ctx.log(WARN, &format!("Not connected: {problem}. Fix it, then run /discord reload"));
        }
        self.take_back();
        // A message that's under way goes on. Cancelled, it might be lost, and sent again it might come twice.
        for op in self.rest.clear(|kind| matches!(kind, Kind::Message(..))) {
            ctx.cancel(op);
        }
        let restart = config.token != self.config.token
            || config.advanced != self.config.advanced
            || self.gateway.as_ref().is_none_or(|gateway| gateway.state == State::Refused);
        if restart {
            for socket in [self.socket.take(), self.old_socket.take()].into_iter().flatten() {
                ctx.cancel(socket);
            }
            let wanted = problem.is_none() && !config.token.is_empty() && !config.channels.is_empty();
            self.frames.clear();
            self.gateway = wanted.then(|| Gateway::new(config.token.clone(), self.pace));
            self.presence.clear();
        } else if let Some(gateway) = &mut self.gateway
            && matches!(gateway.state, State::Finding(_))
        {
            // Its question was cancelled with the rest.
            gateway.state = State::Waiting(0);
        }
        let mut old: HashMap<_, _> = self.links.drain(..).map(|link| (link.id, link)).collect();
        for settings in config.channels.clone() {
            let Some(id) = settings.id() else { continue };
            let mut link = Link::new(settings, id);
            if let Some(before) = old.remove(&id) {
                (link.outbox, link.again) = (before.outbox, before.again.map(|(body, _)| simplest(body)));
            }
            self.links.push(link);
        }
        self.secrets = config.secrets().collect();
        let to = &config.to_discord;
        self.mentions = mentions(to.ping_everyone, to.ping_roles, to.ping_users);
        let avatar = Some(to.server_avatar_url.trim().to_owned()).filter(|url| url.starts_with("https://"));
        self.server = Sender { name: names::webhook_name("{name}", &to.server_name), avatar };
        if restart {
            (self.app, self.me) = (None, None);
        }
        self.commanded.clear();
        self.guilds.clear();
        self.lines = None;
        if problem.is_none() && config.channels.is_empty() {
            ctx.log(INFO, "No channels yet. Add the bot's token and a [[channels]] table to plugins/discord_bridge/config.toml, then run /discord reload");
        } else if problem.is_none() && config.token.is_empty() {
            let one_way = config.channels.iter().any(|channel| channel.webhook().is_some());
            ctx.log(if one_way { INFO } else { WARN }, if one_way { "No bot token, so chat only goes to Discord, through the webhooks" } else { "No bot token in config.toml or token.txt" });
        }
        self.config = config;
        self.problem = problem;
        for at in 0..self.links.len() {
            self.look_up(at);
        }
        self.applying = false;
    }

    /// Goes on after a call the host stopped in the middle, as it does with any call that's still at
    /// work when a tick runs late. The host drops what that call did, and here it's half done.
    pub fn recover(&mut self, ctx: Ctx) {
        if self.applying {
            *self = Bridge::start(ctx);
            return;
        }
        for op in self.rest.under_way() {
            if ctx.is_gone(op) {
                self.rest.dropped(op);
            }
        }
        let now = ctx.now();
        if let Some(request) = self.sending.take() {
            match abi::last_op() {
                op if ctx.is_gone(op) => self.rest.unsent(request, now),
                op => self.rest.sent(op, request),
            }
        }
        self.socket = self.socket.filter(|&socket| !ctx.is_gone(socket));
        self.old_socket = self.old_socket.filter(|&socket| !ctx.is_gone(socket));
        let jitter = ctx.random(1000);
        if let Some(gateway) = &mut self.gateway
            && self.socket.is_none()
            && matches!(gateway.state, State::Opening(_) | State::Starting(_) | State::Live)
        {
            gateway.closed(now, jitter, "the server was too busy");
        }
        if self.socket.is_none() {
            self.frames.clear();
        }
        // It may not have got through, and doing it again does no harm.
        self.presence.clear();
    }

    /// Puts messages that wait for another try back with their channels.
    fn take_back(&mut self) {
        for request in self.rest.take(|kind| matches!(kind, Kind::Message(..))) {
            if let Kind::Message(id, simple) = request.kind
                && let Some(link) = self.link(id)
            {
                link.again = request.body.and_then(|body| serde_json::from_str(&body).ok()).map(|body| (body, simple));
            }
        }
    }

    fn has_bot(&self) -> bool {
        self.gateway.as_ref().is_some_and(|gateway| gateway.state != State::Refused)
    }

    /// Writes to the log, without the token or a webhook's address if they ever got into the text.
    fn say(&self, ctx: Ctx, level: u32, text: &str) {
        ctx.log(level, &self.clean(text));
    }

    fn clean(&self, text: &str) -> String {
        self.secrets.iter().fold(printable(text), |text, secret| text.replace(secret, "(secret)"))
    }

    // --- requests ---------------------------------------------------------------------------------

    fn ask(&mut self, kind: Kind, method: &'static str, path: String, body: Option<Value>) {
        // Discord counts each of these on its own, so one can't hold up another.
        let route = format!("{method} {path}");
        self.rest.push(Request { kind, method, path, body: body.map(|body| body.to_string()), route, bot: true, expires: i64::MAX });
    }

    fn look_up(&mut self, at: usize) {
        if self.has_bot() {
            let id = self.links[at].id;
            self.ask(Kind::Channel(id.get()), "GET", format!("/channels/{id}"), None);
        } else if self.links[at].way == Way::Asking {
            self.links[at].way = Way::Blocked("there's no bot token and no webhook".into(), i64::MAX);
        } else {
            self.place(at);
        }
    }

    /// Asks where the channel's webhook sends to, which tells without a bot whether it's a thread.
    fn place(&mut self, at: usize) {
        let Link { id, way, placed: false, .. } = &self.links[at] else { return };
        let Way::Webhook(hook) = way else { return };
        let path = format!("/webhooks/{}/{}", hook.id, hook.token);
        self.rest.push(Request { kind: Kind::Hook(id.get()), method: "GET", route: format!("GET {path}"), path, body: None, bot: false, expires: i64::MAX });
    }

    fn look_for_webhook(&mut self, id: u64) {
        let known = self.app.is_some();
        let Some(link) = self.link(id) else { return };
        link.held = !known;
        if known {
            let home = link.parent.unwrap_or(link.id);
            self.ask(Kind::Webhooks(id), "GET", format!("/channels/{home}/webhooks"), None);
        }
    }

    fn submit(&self, ctx: Ctx, request: &Request<Kind>, timeout: i32) -> crate::abi::Result<u64> {
        let mut headers = vec![("User-Agent", USER_AGENT.to_owned())];
        if request.bot {
            headers.push(("Authorization", format!("Bot {}", self.config.token)));
        }
        if request.body.is_some() {
            headers.push(("Content-Type", "application/json".into()));
        }
        let headers = headers.into_iter().map(|(name, value)| Tag::map([("name", Tag::str(name)), ("value", Tag::Str(value))])).collect();
        let base = match request.kind {
            Kind::Lookup(_) => &self.config.advanced.profiles_url,
            _ => &self.config.advanced.api_url,
        };
        let mut entries = vec![
            ("method".to_owned(), Tag::str(request.method)),
            ("url".into(), Tag::Str(format!("{base}{}", request.path))),
            ("headers".into(), Tag::List(headers)),
            // The token must not follow a redirect to somewhere else.
            ("redirects".into(), Tag::Int(0)),
            ("timeout_ms".into(), Tag::Int(timeout)),
        ];
        if let Some(body) = &request.body {
            entries.push(("body".into(), Tag::Bytes(body.clone().into_bytes())));
        }
        ctx.http(&Tag::Map(entries), ON_HTTP)
    }

    fn send_requests(&mut self, ctx: Ctx, now: i64) {
        while let Some(request) = self.rest.next(now) {
            if request.bot && !self.has_bot() {
                continue;
            }
            // Kept where `recover` finds it, should the host stop the call here.
            self.sending = Some(request.clone());
            let started = self.submit(ctx, &request, HTTP_MS);
            self.sending = None;
            match started {
                Ok(op) => self.rest.sent(op, request),
                Err(_) => {
                    if let Kind::Lookup(listing) = &request.kind {
                        self.finish(now, listing, "Minecraft's accounts can't be looked up now. Try again in a minute.");
                        continue;
                    }
                    self.rest.unsent(request, now);
                    break;
                }
            }
        }
    }

    pub fn on_http(&mut self, ctx: Ctx, op: u64) {
        let now = ctx.now();
        let listing = match self.rest.kind(op) {
            Some(Kind::Lookup(listing)) => Some(listing.clone()),
            _ => None,
        };
        let Some(outcome) = self.rest.answered(op, now, Answer::read(ctx.result(op))) else { return };
        match (outcome, listing) {
            (Outcome::Done(request, answer), _) => self.done(ctx, now, request.kind, answer),
            (Outcome::Failed(request, answer), _) => self.failed(ctx, now, request, answer),
            (Outcome::Again(_), Some(listing)) => {
                // A moderator is waiting for this answer. Let them decide when to retry.
                self.rest.abandon(&listing.route());
                self.finish(now, &listing, "Minecraft's accounts can't be looked up now. Try again in a minute.");
            }
            (Outcome::Again(Some(problem)), None) => self.say(ctx, WARN, &format!("Discord can't be reached, so messages wait: {problem}")),
            (Outcome::Again(None), None) => {}
        }
        // The host doesn't stop this call when ticks run late, as it does with a tick's own.
        self.pump(ctx, now);
    }

    fn link(&mut self, id: u64) -> Option<&mut Link> {
        self.links.iter_mut().find(|link| link.id.get() == id)
    }

    fn done(&mut self, ctx: Ctx, now: i64, kind: Kind, answer: Answer) {
        match kind {
            Kind::Gateway => {
                let json = answer.json();
                let limit = &json["session_start_limit"];
                // Out of new sessions for today, so wait until there are more.
                let wait = if limit["remaining"].as_i64() == Some(0) { limit["reset_after"].as_i64().unwrap_or(MINUTE) } else { 0 };
                let found = json["url"].as_str().map(|url| (url.to_owned(), wait)).ok_or("Discord didn't say where its gateway is".into());
                self.found_gateway(ctx, now, found);
            }
            Kind::Channel(id) => {
                let json = answer.json();
                let thread = matches!(json["type"].as_u64(), Some(10..=12));
                let guild = number(&json["guild_id"]).and_then(Id::<GuildMarker>::new_checked);
                let Some(link) = self.link(id) else { return };
                link.name = json["name"].as_str().map(printable);
                link.topic = json["topic"].as_str().map(str::to_owned);
                link.guild = guild;
                link.parent = number(&json["parent_id"]).filter(|_| thread).and_then(Id::new_checked);
                (link.placed, link.guessed) = (true, false);
                let name = link.name.clone();
                if !matches!(link.way, Way::Webhook(_)) {
                    link.way = Way::Asking;
                    self.look_for_webhook(id);
                }
                if let Some(guild) = guild {
                    self.learn(now, guild.get());
                    self.guilds.entry(guild.get()).or_default().channels.insert(id, name);
                    self.register_commands();
                }
            }
            Kind::Webhooks(id) => {
                let hooks = answer.json();
                let app = self.app.map(Id::get);
                let own = hooks.as_array().into_iter().flatten().find(|hook| app.is_some() && number(&hook["application_id"]) == app);
                match own.and_then(webhook) {
                    Some(hook) => self.use_webhook(ctx, id, hook),
                    None => {
                        let name = self.server.name.clone();
                        let Some(link) = self.link(id) else { return };
                        let home = link.parent.unwrap_or(link.id);
                        self.ask(Kind::NewWebhook(id), "POST", format!("/channels/{home}/webhooks"), Some(json!({"name": name})));
                    }
                }
            }
            Kind::NewWebhook(id) => match webhook(&answer.json()) {
                Some(hook) => self.use_webhook(ctx, id, hook),
                None => self.use_bot(ctx, id, "Discord made a webhook without a token"),
            },
            Kind::Hook(id) => {
                let channel = number(&answer.json()["channel_id"]).and_then(Id::new_checked);
                if let Some(link) = self.link(id) {
                    link.parent = channel.filter(|channel| *channel != link.id);
                    (link.placed, link.guessed) = (true, true);
                }
            }
            Kind::Message(..) => self.sent += 1,
            Kind::Roles(guild) => {
                if answer.body.len() <= MAX_ROLES_BYTES
                    && let Ok(roles) = serde_json::from_slice::<Vec<Role>>(&answer.body)
                {
                    self.guilds.entry(guild).or_default().roles = roles.into_iter().map(|role| (role.id.get(), role)).collect();
                }
            }
            Kind::Named(guild, id) => {
                let json = answer.json();
                // The bot may see channels of other servers, whose names aren't for this one.
                if number(&json["guild_id"]) == Some(guild) {
                    self.guilds.entry(guild).or_default().channels.insert(id, json["name"].as_str().map(printable));
                }
            }
            Kind::Pending(listing) => {
                let (path, route) = (format!("/{}", listing.name), listing.route());
                self.rest.push(Request { kind: Kind::Lookup(listing), method: "GET", path, body: None, route, bot: false, expires: now + MINUTE });
            }
            Kind::Lookup(listing) => {
                let text = match answer.json()["name"].as_str() {
                    Some(name) if listing.name.eq_ignore_ascii_case(name) => self.add_to_whitelist(ctx, &listing, name),
                    _ if answer.status == 204 => no_player(&listing.name),
                    _ => "The profile service didn't confirm that player name. Try again later.".into(),
                };
                self.finish(now, &listing, &text);
            }
            Kind::Command | Kind::Reply | Kind::Topic => {}
        }
    }

    fn found_gateway(&mut self, ctx: Ctx, now: i64, found: Result<(String, i64), String>) {
        let jitter = ctx.random(1000);
        if let Some(gateway) = &mut self.gateway {
            gateway.found(now, jitter, found);
            if gateway.state == State::Refused {
                self.refused(ctx);
            }
        }
    }

    fn use_webhook(&mut self, ctx: Ctx, id: u64, hook: Webhook) {
        self.secrets.push(hook.token.clone());
        let Some(link) = self.link(id) else { return };
        link.way = Way::Webhook(hook);
        let name = link.name.clone().unwrap_or_else(|| id.to_string());
        self.say(ctx, INFO, &format!("Linked with #{name}"));
    }

    fn use_bot(&mut self, ctx: Ctx, id: u64, why: &str) {
        let Some(link) = self.link(id) else { return };
        link.way = Way::Bot;
        link.again = link.again.take().map(|(body, _)| simplest(body));
        let name = link.name.clone().unwrap_or_else(|| id.to_string());
        self.say(ctx, WARN, &format!("Linked with #{name}, but chat is sent under the bot's own name: {why}. For players' names and faces, give the bot the Manage Webhooks permission and run /discord reload"));
    }

    fn failed(&mut self, ctx: Ctx, now: i64, request: Request<Kind>, answer: Answer) {
        let problem = answer.problem();
        if answer.status == 401 && request.bot {
            let known = !self.has_bot();
            if let Kind::Message(id, simple) = request.kind
                && let Some(link) = self.link(id)
            {
                link.again = request.body.and_then(|body| serde_json::from_str(&body).ok()).map(|body| (body, simple));
            }
            if let Some(gateway) = &mut self.gateway {
                gateway.refuse("Discord doesn't accept the bot's token. Copy a new one from the Bot page of the developer portal".into());
            }
            // Requests that were under way at once are refused together.
            if !known {
                self.refused(ctx);
            }
            return;
        }
        match request.kind {
            Kind::Gateway => self.found_gateway(ctx, now, Err(problem)),
            Kind::Channel(id) => {
                let Some(link) = self.link(id) else { return };
                if matches!(link.way, Way::Webhook(_)) {
                    let at = self.links.iter().position(|link| link.id.get() == id);
                    at.into_iter().for_each(|at| self.place(at));
                } else {
                    link.way = Way::Blocked(format!("the bot can't see the channel ({problem})"), now + 5 * MINUTE);
                }
                self.say(ctx, WARN, &format!("The bot can't see channel {id} ({problem}). Check its ID, and that the bot is in the server and has View Channel"));
            }
            Kind::Webhooks(id) | Kind::NewWebhook(id) => {
                let why = if answer.status == 403 { "it may not manage webhooks".to_owned() } else { problem };
                self.use_bot(ctx, id, &why);
            }
            // Sending says more plainly what's wrong with the webhook.
            Kind::Hook(id) => self.link(id).into_iter().for_each(|link| link.placed = true),
            Kind::Named(..) => {}
            Kind::Message(id, simple) => self.message_failed(ctx, now, id, simple, request.body.as_deref(), &answer),
            Kind::Lookup(listing) => {
                let text = if answer.status == 404 { no_player(&listing.name) } else { format!("Minecraft's accounts can't be looked up now ({}).", answer.status) };
                self.finish(now, &listing, &text);
            }
            Kind::Roles(_) | Kind::Command | Kind::Reply | Kind::Pending(_) | Kind::Topic => {
                let what = match request.kind {
                    Kind::Command => "Discord refused a slash command",
                    Kind::Reply | Kind::Pending(_) => "Discord refused an answer to a slash command",
                    Kind::Topic => "Discord refused a new channel topic. The bot needs the Manage Channels permission",
                    _ => "Discord didn't give the names of the server's roles",
                };
                self.say(ctx, WARN, &format!("{what} ({problem})"));
            }
        }
    }

    fn message_failed(&mut self, ctx: Ctx, now: i64, id: u64, simple: bool, body: Option<&str>, answer: &Answer) {
        let problem = answer.problem();
        let has_bot = self.has_bot();
        let body: Option<Value> = body.and_then(|body| serde_json::from_str(body).ok());
        let Some(link) = self.link(id) else { return };
        let by_webhook = matches!(link.way, Way::Webhook(_));
        match answer.status {
            // It was sent before a reload, and how to send it now is still being found out.
            401 | 403 | 404 if link.way == Way::Asking => link.again = body.map(|body| (body, simple)),
            400 | 404 if by_webhook && link.guessed && link.parent.is_some() && answer.json()["code"] == UNKNOWN_CHANNEL => {
                link.parent = None;
                link.again = body.map(|body| (body, simple));
                self.say(ctx, WARN, &format!("Channel {id} isn't a thread in its webhook's channel, so messages go to the channel itself. Check the ID in config.toml"));
            }
            401 | 403 | 404 if by_webhook => {
                link.again = body.map(|body| (body, simple));
                let own = link.settings.webhook().is_none();
                if own && now - link.remade_at > 10 * MINUTE {
                    // Someone deleted it, so find or make another.
                    link.remade_at = now;
                    link.way = Way::Asking;
                    self.look_for_webhook(id);
                    self.say(ctx, WARN, &format!("The bridge's webhook is gone ({problem}), so it's making another"));
                } else if has_bot {
                    self.use_bot(ctx, id, &format!("its webhook doesn't work ({problem})"));
                } else {
                    link.way = Way::Blocked(format!("its webhook doesn't work ({problem})"), i64::MAX);
                    self.say(ctx, WARN, &format!("The webhook for channel {id} doesn't work ({problem}). Put a new one in config.toml"));
                }
            }
            401 | 403 | 404 => {
                link.way = Way::Blocked(format!("the bot can't write there ({problem})"), now + 5 * MINUTE);
                self.say(ctx, WARN, &format!("The bot can't write in channel {id} ({problem}). It needs the Send Messages permission"));
            }
            // Discord didn't like something in it, which may be the name or the picture.
            _ if !simple && body.is_some() => link.again = body.map(simplest),
            _ => {
                link.again = None;
                self.say(ctx, WARN, &format!("Discord refused a message, so it was dropped ({problem})"));
            }
        }
    }

    // --- the gateway ------------------------------------------------------------------------------

    /// The bot can't be used as it's set up. Webhooks from the config still work.
    fn refused(&mut self, ctx: Ctx) {
        self.take_back();
        for socket in [self.socket.take(), self.old_socket.take()].into_iter().flatten() {
            ctx.cancel(socket);
        }
        let problem = self.gateway.as_ref().and_then(|gateway| gateway.problem.clone()).unwrap_or_default();
        self.frames.clear();
        for at in 0..self.links.len() {
            if matches!(self.links[at].way, Way::Webhook(_)) {
                self.place(at);
            } else {
                self.links[at].way = Way::Blocked("the bot isn't connected".into(), i64::MAX);
            }
        }
        self.say(ctx, WARN, &format!("Not connected: {problem}. Then run /discord reload"));
    }

    fn follow(&mut self, ctx: Ctx, steps: Vec<Step>) {
        for step in steps {
            match step {
                Step::Find => self.ask(Kind::Gateway, "GET", "/gateway/bot".into(), None),
                Step::Connect(url) => {
                    if let Some(socket) = std::mem::replace(&mut self.old_socket, self.socket.take()) {
                        ctx.cancel(socket);
                    }
                    // A resume brings what of these wasn't read.
                    self.frames.clear();
                    match ctx.websocket(&url, ON_SOCKET) {
                        Ok(socket) => self.socket = Some(socket),
                        Err(_) => {
                            let (now, jitter, why) = (ctx.now(), ctx.random(1000), ctx.last_error());
                            if let Some(gateway) = &mut self.gateway {
                                gateway.closed(now, jitter, &why);
                            }
                        }
                    }
                }
                Step::Send(data) => {
                    if let Some(socket) = self.socket {
                        // A socket that's gone is reported by its last result.
                        let _ = ctx.send(socket, &data);
                    }
                }
                Step::Settled { resumed } => {
                    // Closing it says the session is over, which isn't so after a resume. Discord closes it.
                    self.old_until = ctx.now() + if resumed { OLD_SOCKET_MS } else { 0 };
                    if !resumed {
                        self.say(ctx, INFO, "Connected to Discord");
                    }
                }
                Step::Event { name, data } => self.on_event(ctx, &name, data),
                Step::Say(text) => self.say(ctx, WARN, &text),
            }
        }
        if let Some(pace) = self.gateway.as_ref().map(|gateway| gateway.pace).filter(|pace| *pace != self.pace) {
            self.keep_pace(ctx, pace);
        }
    }

    fn keep_pace(&mut self, ctx: Ctx, pace: Pace) {
        let id = |id: Option<u64>| Tag::Long(id.unwrap_or(0) as i64);
        let _ = ctx.write_record(PACE, &Tag::map([("short", Tag::Int(pace.short as i32)), ("last", Tag::Long(pace.last)), ("token", Tag::Long(self.token_mark())), ("app", id(self.app.map(Id::get))), ("me", id(self.me))]));
        self.pace = pace;
    }

    pub fn on_socket(&mut self, ctx: Ctx, op: u64) {
        let result = ctx.result(op);
        if Some(op) != self.socket {
            // One that's being replaced may still speak. Resuming brings what it would say.
            if Some(op) != self.old_socket {
                ctx.cancel(op);
            } else if result.is_none_or(|result| result.int("ok") != Some(1)) {
                self.old_socket = None;
            }
            return;
        }
        match result {
            Some(Tag::Map(entries)) if entries.iter().any(|(name, value)| name == "ok" && *value == Tag::Byte(1)) => {
                self.frames.extend(entries.into_iter().find_map(|(name, value)| match value {
                    Tag::Bytes(data) if name == "data" => Some(Ok(data)),
                    _ => None,
                }));
            }
            result => self.frames.push_back(Err(result.as_ref().and_then(|result| result.text("error")).unwrap_or("no reason given").to_owned())),
        }
        if self.frames.len() > MAX_FRAMES
            && let Some(gateway) = &mut self.gateway
        {
            // A resume would only bring it all again.
            gateway.give_up(ctx.now(), ctx.random(1000), "Discord sent more than the server could read");
            self.frames.clear();
            self.socket.take().into_iter().for_each(|socket| ctx.cancel(socket));
            self.say(ctx, WARN, "Discord sent more than the server could read, so some messages were skipped");
        }
        self.read_frames(ctx);
    }

    /// Reads what the gateway sent, as much of it as a tick has time for.
    fn read_frames(&mut self, ctx: Ctx) {
        let now = ctx.now();
        // An empty server that has paused has no ticks, but still gets what the socket brings.
        if now - self.read.0 >= TICK_MS {
            self.read = (now, 0);
        }
        while self.read.1 < MAX_READ {
            let (Some(frame), Some(gateway)) = (self.frames.front(), &mut self.gateway) else { return };
            let jitter = ctx.random(1000);
            match frame {
                Ok(data) => {
                    self.read.1 += data.len() + READ_COST;
                    let steps = gateway.message(now, jitter, data);
                    self.follow(ctx, steps);
                    // Only now, so that it's read again if the host stops this call.
                    self.frames.pop_front();
                }
                Err(error) => {
                    let was_live = gateway.state == State::Live;
                    gateway.closed(now, jitter, error);
                    self.socket = None;
                    self.frames.clear();
                    let problem = gateway.problem.clone().unwrap_or_default();
                    if gateway.state == State::Refused {
                        self.refused(ctx);
                    } else if was_live {
                        self.say(ctx, INFO, &format!("Reconnecting to Discord: {problem}"));
                    }
                }
            }
        }
    }

    fn on_event(&mut self, ctx: Ctx, name: &str, data: Value) {
        match name {
            "READY" => {
                self.app = serde_json::from_value(data["application"]["id"].clone()).ok();
                self.me = number(&data["user"]["id"]);
                self.keep_pace(ctx, self.pace);
                self.register_commands();
                let held: Vec<_> = self.links.iter().filter(|link| link.held).map(|link| link.id.get()).collect();
                held.into_iter().for_each(|id| self.look_for_webhook(id));
            }
            "MESSAGE_CREATE" => self.on_message(ctx, data, false),
            "MESSAGE_UPDATE" => self.on_message(ctx, data, true),
            "INTERACTION_CREATE" => self.on_interaction(ctx, data),
            _ => {}
        }
    }

    // --- from Discord to the game -----------------------------------------------------------------

    fn on_message(&mut self, ctx: Ctx, data: Value, edited: bool) {
        let channel = number(&data["channel_id"]);
        if !self.links.iter().any(|link| link.settings.from_discord && Some(link.id.get()) == channel) {
            return;
        }
        // The bridge's own messages, which would go round in circles.
        let hook = number(&data["webhook_id"]);
        let app = number(&data["application_id"]);
        let own_hook = hook.is_some() && self.links.iter().any(|link| matches!(&link.way, Way::Webhook(own) if Some(own.id.get()) == hook) || link.settings.webhook().is_some_and(|own| Some(own.id.get()) == hook));
        if own_hook || number(&data["author"]["id"]) == self.me || (app.is_some() && app == self.app.map(Id::get)) {
            return;
        }
        let bot = hook.is_some() || data["author"]["bot"].as_bool() == Some(true);
        if bot && !self.config.to_minecraft.bots {
            return;
        }
        let Some(message) = incoming::read(&data) else {
            return self.say(ctx, WARN, "A message from Discord had a form the bridge doesn't know, so it was skipped");
        };
        if !incoming::is_said(&message) {
            return;
        }
        let id = message.id.get();
        // A session that's taken up again may repeat what already came.
        if !edited && self.seen.iter().any(|(seen, _)| *seen == id) {
            return;
        }
        if edited {
            // Discord also says a message changed when it adds a link's preview.
            let changed = self.config.to_minecraft.edits && self.seen.iter_mut().rev().find(|(seen, _)| *seen == id).is_some_and(|(_, content)| std::mem::replace(content, message.content.clone()) != message.content);
            if !changed {
                return;
            }
        } else {
            if incoming::is_blank(&message) && !std::mem::replace(&mut self.warned_blank, true) {
                self.say(ctx, WARN, "Discord sent a message without its text. Turn on Message Content Intent on the Bot page of the developer portal");
            }
            if self.seen.len() == MAX_SEEN {
                self.seen.pop_front();
            }
            self.seen.push_back((id, message.content.clone()));
        }
        let settings = &self.config.to_minecraft;
        let limits = Limits { length: settings.max_length, lines: settings.max_lines, role_colors: settings.role_colors };
        let empty = Guild::default();
        let guild_id = message.guild_id.map(Id::get).or_else(|| self.links.iter().find(|link| Some(link.id.get()) == channel).and_then(|link| link.guild).map(Id::get));
        let guild = guild_id.and_then(|id| self.guilds.get(&id)).unwrap_or(&empty);
        let shown = incoming::show(&message, &data, guild, &limits);
        let place = channel.and_then(|id| self.links.iter().find(|link| link.id.get() == id)?.name.clone()).unwrap_or_default();
        let (format, edit_format) = self.lines.get_or_insert_with(|| {
            let read = |markup: &str| ctx.parse_markup(markup).unwrap_or_else(|| Tag::str(markup));
            (read(&settings.format), read(&settings.edit_format))
        });
        let literal = |text: &str| vec![Tag::map([("text", Tag::Str(printable(text)))])];
        let values = [
            ("name", vec![shown.name]),
            ("username", literal(&shown.username)),
            ("role", literal(&shown.role)),
            ("channel", literal(&place)),
            ("message", shown.message),
        ];
        let line = fill(if edited { edit_format } else { format }, &values);
        self.received += 1;
        if self.to_game.len() == MAX_TO_GAME {
            self.to_game.pop_front();
            self.missed += 1;
        }
        self.to_game.push_back(line);
        if let Some(guild) = guild_id {
            let now = ctx.now();
            if shown.unknown_role {
                self.learn(now, guild);
            }
            self.learn_channels(now, guild, &shown.unknown_channels);
        }
    }

    /// Asks for the names of a server's roles, at most once a minute.
    fn learn(&mut self, now: i64, guild: u64) {
        let known = self.guilds.entry(guild).or_default();
        if known.asked_at.is_some_and(|at| now - at < MINUTE) {
            return;
        }
        known.asked_at = Some(now);
        self.ask(Kind::Roles(guild), "GET", format!("/guilds/{guild}/roles"), None);
    }

    /// Asks for the names of channels a message named, for the next one that does. The list of all of a
    /// server's channels can be too long to read in a tick.
    fn learn_channels(&mut self, now: i64, guild: u64, ids: &[u64]) {
        if now - self.lookups.0 >= MINUTE {
            self.lookups = (now, 0);
        }
        for &id in ids.iter().take(MAX_NAMED) {
            let known = &mut self.guilds.entry(guild).or_default().channels;
            if self.lookups.1 == MAX_LOOKUPS || known.contains_key(&id) {
                continue;
            }
            if known.len() >= MAX_CHANNELS {
                known.clear();
            }
            known.insert(id, None);
            self.lookups.1 += 1;
            self.ask(Kind::Named(guild, id), "GET", format!("/channels/{id}"), None);
        }
    }

    fn show_messages(&mut self, ctx: Ctx, now: i64) {
        if now - self.window.0 >= SECOND {
            self.window = (now, 0);
        }
        let limit = self.config.to_minecraft.max_per_second.max(1);
        let count = self.to_game.len().min((limit - self.window.1.min(limit)) as usize);
        if count == 0 {
            return;
        }
        if self.missed > 0 {
            let text = format!("{} messages from Discord came too fast and were skipped", self.missed);
            let _ = ctx.broadcast(&Tag::map([("text", Tag::Str(text)), ("color", Tag::str("gray")), ("italic", Tag::Byte(1))]));
        }
        for line in self.to_game.iter().take(count) {
            if ctx.broadcast(line).is_err() {
                self.say(ctx, WARN, &format!("A message from Discord couldn't be shown: {}", ctx.last_error()));
            }
        }
        // They're forgotten last. If the host stops this call, it shows none of them.
        self.to_game.drain(..count);
        self.missed = 0;
        self.window.1 += count as u32;
    }

    // --- slash commands ---------------------------------------------------------------------------

    fn register_commands(&mut self) {
        let Some(app) = self.app else { return };
        let guilds: Vec<_> = self.links.iter().filter_map(|link| link.guild).map(Id::get).filter(|guild| !self.commanded.contains(guild)).collect();
        for guild in guilds {
            if !self.commanded.insert(guild) {
                continue;
            }
            // Making a command that's there already replaces it, and others of the bot's stay.
            let path = format!("/applications/{app}/guilds/{guild}/commands");
            let name = &self.config.bot.players_command;
            if !name.is_empty() {
                let body = json!({"name": name, "description": "Show who is on the Minecraft server", "type": 1});
                self.ask(Kind::Command, "POST", path.clone(), Some(body));
            }
            if self.config.whitelist.enabled {
                let option = json!({"name": "player", "description": "Their Java Edition name", "type": 3, "required": true, "min_length": 1, "max_length": 16});
                // Discord shows it to who has every permission given here, so this names only one.
                let shown = Permissions::KICK_MEMBERS.bits().to_string();
                let body = json!({"name": "whitelist", "description": "Let a player join the Minecraft server", "type": 1, "default_member_permissions": shown, "options": [option]});
                self.ask(Kind::Command, "POST", path.clone(), Some(body));
            }
            if self.config.console.enabled {
                let option = json!({"name": "command", "description": "The command, without a slash", "type": 3, "required": true, "max_length": 256});
                // Hidden from everyone but administrators, until the server's settings say otherwise.
                let body = json!({"name": "console", "description": "Run a command on the Minecraft server", "type": 1, "default_member_permissions": "0", "options": [option]});
                self.ask(Kind::Command, "POST", path, Some(body));
            }
        }
    }

    fn on_interaction(&mut self, ctx: Ctx, data: Value) {
        let Ok(interaction) = serde_json::from_value::<Interaction>(data) else { return };
        let (InteractionType::ApplicationCommand, Some(InteractionData::ApplicationCommand(command))) = (interaction.kind, &interaction.data) else { return };
        let given = |name: &str| {
            command.options.iter().find_map(|option| match &option.value {
                CommandOptionValue::String(text) if option.name == name => Some(text.as_str()),
                _ => None,
            })
        };
        let ours = interaction.guild_id.is_some() && self.links.iter().any(|link| link.guild == interaction.guild_id);
        let (text, public) = if !ours {
            ("This Discord server isn't linked with the Minecraft server.".into(), false)
        } else if command.name == self.config.bot.players_command {
            (self.player_list(), self.config.bot.players_public)
        } else if command.name == "console" {
            (self.run_console(ctx, &interaction, given("command").unwrap_or_default()), false)
        } else if command.name == "whitelist" && self.config.whitelist.enabled {
            match self.listing(ctx, &interaction, given("player").unwrap_or_default()) {
                Ok(listing) => {
                    // 5 says the answer comes later, as Discord waits only 3 seconds for this one.
                    self.respond(ctx.now(), &interaction, Kind::Pending(listing), &json!({"type": 5, "data": {"flags": 64}}));
                    return;
                }
                Err(text) => (text, false),
            }
        } else {
            ("The Minecraft server doesn't use this command any more.".into(), false)
        };
        // 64 shows an answer only to who asked.
        let body = json!({"type": 4, "data": {"content": text, "flags": if public { 0 } else { 64 }, "allowed_mentions": {"parse": []}}});
        self.respond(ctx.now(), &interaction, Kind::Reply, &body);
    }

    fn respond(&mut self, now: i64, interaction: &Interaction, kind: Kind, body: &Value) {
        self.rest.push(Request {
            kind,
            method: "POST",
            path: format!("/interactions/{}/{}/callback", interaction.id, interaction.token),
            body: Some(body.to_string()),
            route: format!("reply {}", interaction.id),
            bot: false,
            expires: now + ANSWER_MS,
        });
    }

    /// Checks who used `/whitelist` and the name they gave, or says what to tell them.
    fn listing(&self, ctx: Ctx, interaction: &Interaction, name: &str) -> Result<Listing, String> {
        let who = asker(interaction);
        // Discord hides the command from others, but a server's settings can show it to anyone.
        if !interaction.member.as_ref().and_then(|member| member.permissions).is_some_and(moderates) {
            self.say(ctx, WARN, &format!("Discord user {who} isn't allowed to use /whitelist"));
            return Err("Only those who may kick, ban or time out members can add players.".into());
        }
        let name = name.trim();
        if !is_player_name(name) {
            return Err("That isn't a Java Edition name. They have up to 16 letters, digits and underscores.".into());
        }
        Ok(Listing { name: name.into(), who, interaction: interaction.id.get(), token: interaction.token.clone() })
    }

    /// Adds a player by the name their account has, and gives the answer.
    fn add_to_whitelist(&self, ctx: Ctx, listing: &Listing, name: &str) -> String {
        match ctx.run_console(&format!("whitelist add {name}")) {
            Ok(()) => {
                self.say(ctx, INFO, &format!("Discord user {} requested whitelist add {name}", listing.who));
                format!("Sent the server a request to add **{}** to the whitelist.", escape(name, Allowed::default()))
            }
            Err(_) => "The server didn't take the command. An operator may have denied the plugin the console capability.".into(),
        }
    }

    /// Replaces the answer that said to wait.
    fn finish(&mut self, now: i64, listing: &Listing, text: &str) {
        let Some(app) = self.app else { return };
        self.rest.push(Request {
            kind: Kind::Reply,
            method: "PATCH",
            path: format!("/webhooks/{app}/{}/messages/@original", listing.token),
            body: Some(json!({"content": text, "allowed_mentions": {"parse": []}}).to_string()),
            route: format!("reply {}", listing.interaction),
            bot: false,
            // The token works for 15 minutes.
            expires: now + 14 * MINUTE,
        });
    }

    fn player_list(&self) -> String {
        let names: Vec<_> = self.players.iter().map(|player| escape(&player.name, Allowed::default())).collect();
        let count = format!("**{}** of {} players online", names.len(), self.max_players);
        if names.is_empty() { count } else { cut(&format!("{count}: {}", names.join(", ")), 1900) }
    }

    /// Runs a command for someone in Discord, if they and it are allowed, and gives the answer.
    fn run_console(&mut self, ctx: Ctx, interaction: &Interaction, line: &str) -> String {
        let settings = &self.config.console;
        let member = interaction.member.as_ref();
        let line = line.trim().trim_start_matches('/').trim();
        let allowed_role = member.is_some_and(|member| member.roles.iter().any(|role| settings.roles.contains(role)));
        let who = asker(interaction);
        if !settings.enabled || !allowed_role {
            self.say(ctx, WARN, &format!("Discord user {who} isn't allowed to use /console"));
            return "You aren't allowed to run commands on the Minecraft server.".into();
        }
        if line.is_empty() || line.len() > 1024 || line != printable(line) {
            return "That isn't a command.".into();
        }
        if !settings.commands.iter().any(|allowed| allows(allowed, line)) {
            self.say(ctx, WARN, &format!("Discord user {who} tried a command that isn't allowed: {line}"));
            return "That command isn't one of those allowed from Discord.".into();
        }
        match ctx.run_console(line) {
            Ok(()) => {
                self.say(ctx, INFO, &format!("Discord user {who} ran: {line}"));
                "The command was sent to the server. Its output is in the server's console.".into()
            }
            Err(_) => "The server didn't take the command. An operator may have denied the plugin the console capability.".into(),
        }
    }

    // --- from the game to Discord -----------------------------------------------------------------

    fn push(&mut self, line: Line) {
        for link in &mut self.links {
            let wanted = if matches!(line, Line::Chat { .. }) { link.settings.chat } else { link.settings.events };
            if wanted {
                link.outbox.push(line.clone());
            }
        }
    }

    fn face(&self, ctx: Ctx, player: u64, name: &str) -> Option<String> {
        let texture = ctx.player_skin(player).as_ref().and_then(names::texture);
        names::avatar(&self.config.to_discord.avatar_url, name, ctx.player_uuid(player).unwrap_or(0), texture.as_deref())
    }

    /// Queues an event from its template, where `{player}` is the player and `values` the rest.
    fn event(&mut self, ctx: Ctx, template: &str, player: Option<u64>, values: &[(&str, &str)], color: u32) {
        if template.trim().is_empty() || self.links.is_empty() {
            return;
        }
        let name = player.and_then(|player| ctx.player_name(player).ok()).unwrap_or_default();
        let icon = player.and_then(|player| self.face(ctx, player, &name));
        let mut all = vec![("player", name.as_str())];
        all.extend(values);
        let text = printable_lines(&fill_text(template, &all));
        self.push(Line::Event { text, icon, color });
    }

    pub fn on_chat(&mut self, ctx: Ctx, input: &Tag) {
        // A plugin that took the message away from some players, as for a staff chat, didn't mean it
        // to be read in Discord.
        let hidden = matches!(input.get("excluded_recipients"), Some(Tag::List(players)) if !players.is_empty());
        if ctx.cancelled() || (hidden && !self.config.to_discord.partial_chat) || self.links.is_empty() {
            return;
        }
        let (Some(player), Some(message)) = (input.handle("player"), input.text("message")) else { return };
        let Some(message) = game::unmasked(message, input.get("filter_mask")) else { return };
        let Ok(name) = ctx.player_name(player) else { return };
        let to = &self.config.to_discord;
        let text = escape(&message, Allowed { markdown: to.markdown, everyone: to.ping_everyone, roles: to.ping_roles, users: to.ping_users });
        if text.trim().is_empty() {
            return;
        }
        let sender = Sender { name: names::webhook_name(&to.username, &name), avatar: self.face(ctx, player, &name) };
        self.push(Line::Chat { sender, player: name, text });
    }

    pub fn on_join(&mut self, ctx: Ctx, input: &Tag) {
        if let Some(player) = input.handle("player").filter(|_| self.wants_advancements()) {
            self.joined.push_back(player);
        }
        // A plugin takes the message out for a player who comes unseen.
        if let Some(player) = input.handle("player").filter(|_| input.get("message").is_some()) {
            let template = self.config.events.join.clone();
            self.event(ctx, &template, Some(player), &[], GREEN);
        }
    }

    pub fn on_quit(&mut self, ctx: Ctx, input: &Tag) {
        let Some(player) = input.handle("player") else { return };
        if let Some(uuid) = ctx.player_uuid(player) {
            self.done.remove(&uuid);
            self.hurt.remove(&uuid);
        }
        if input.get("message").is_some() {
            let template = self.config.events.leave.clone();
            self.event(ctx, &template, Some(player), &[], GRAY);
        }
    }

    pub fn wants_damage(&self) -> bool {
        !self.config.events.death.is_empty() && !self.links.is_empty()
    }

    /// Remembers which mob hurt a player, as a death only says which player did.
    pub fn on_damage(&mut self, ctx: Ctx, input: &Tag) {
        let Some(victim) = input.handle("entity").and_then(|entity| ctx.entity(entity)).filter(|entity| entity.player) else { return };
        let Some(source) = input.handle("source") else { return };
        let mob = input.handle("attacker").and_then(|entity| ctx.entity(entity)).filter(|entity| !entity.player);
        match mob.and_then(|mob| ctx.id_name(mob.kind).ok()) {
            Some(kind) => self.hurt.insert(victim.uuid, (game::mob_name(&kind), source, ctx.now())),
            None => self.hurt.remove(&victim.uuid),
        };
    }

    pub fn on_death(&mut self, ctx: Ctx, input: &Tag) {
        let Some(player) = input.handle("player") else { return };
        let name = ctx.player_name(player).unwrap_or_default();
        let source = input.handle("source").unwrap_or(0);
        let kind = ctx.id_name(source).unwrap_or_default();
        let mob = ctx.player_uuid(player).and_then(|uuid| self.hurt.remove(&uuid));
        let mob = mob.filter(|(_, by, at)| *by == source && ctx.now() - at < SECOND).map(|(mob, ..)| mob);
        let named = |key: &str| input.handle(key).and_then(|player| ctx.player_name(player).ok());
        let attacker = named("attacker").map(|name| Tag::map([("text", Tag::Str(name))]));
        let killer = named("killer");
        let cause = match (attacker.or(mob), &killer) {
            (Some(by), _) => Cause::Hit(by),
            (None, Some(killer)) if *killer != name => Cause::Credit(killer),
            _ => Cause::Alone,
        };
        let line = ctx.plain(&game::death(&name, &kind, cause)).unwrap_or_else(|_| format!("{name} died"));
        let template = self.config.events.death.clone();
        self.event(ctx, &template, Some(player), &[("death", &line)], RED);
    }

    fn wants_advancements(&self) -> bool {
        !self.config.events.advancement.is_empty() && !self.links.is_empty()
    }

    /// Has the players who just joined looked at, and some of the others in each tick, so that everyone has their turn every 3 seconds, or
    /// less often when there are many.
    fn go_round(&mut self, ctx: Ctx) {
        for _ in 0..self.joined.len().min(MAX_LOOKS) {
            self.joined.pop_front().into_iter().for_each(|player| ctx.soon(player, ON_ADVANCEMENTS));
        }
        let count = self.players.len();
        let round = ADVANCEMENT_TICKS.max(count.div_ceil(MAX_LOOKS));
        let turn = self.ticks as usize % round;
        for at in turn * count / round..(turn + 1) * count / round {
            ctx.soon(self.players[at].handle, ON_ADVANCEMENTS);
        }
    }

    /// Looks for advancements a player got since the last time, as the host has no event for them. The
    /// host answers this only in a task of the player's.
    pub fn on_advancements(&mut self, ctx: Ctx, player: u64) {
        let Some(uuid) = ctx.player_uuid(player) else { return };
        let before = self.done.get(&uuid).copied();
        let mut done = before.unwrap_or(0);
        let mut new = Vec::new();
        for at in (0..self.advancements.len()).filter(|at| done >> at & 1 == 0).collect::<Vec<_>>() {
            match ctx.advancement_done(player, self.advancements[at].id) {
                Ok(true) if before.is_some() => new.push(at),
                // The first look only learns what they had before.
                Ok(true) => done |= 1 << at,
                // -9 is one this server doesn't have. Anything else means the player isn't ready.
                Ok(false) | Err(crate::abi::Status(-9)) => {}
                Err(_) => {
                    if before.is_none() {
                        self.joined.push_back(player);
                    }
                    return;
                }
            }
        }
        self.done.insert(uuid, done);
        let name = ctx.player_name(player).unwrap_or_default();
        for at in new {
            let title = ctx.plain(&self.advancements[at].title()).unwrap_or_default();
            let line = ctx.plain(&self.advancements[at].line(&name, &title)).unwrap_or_default();
            let template = self.config.events.advancement.clone();
            self.event(ctx, &template, Some(player), &[("advancement", &line), ("title", &title)], GOLD);
            done |= 1 << at;
            self.done.insert(uuid, done);
        }
    }

    pub fn on_started(&mut self, ctx: Ctx) {
        let template = self.config.events.start.clone();
        self.event(ctx, &template, None, &[], GREEN);
    }

    fn send_chat(&mut self, now: i64) {
        for at in 0..self.links.len() {
            let Link { outbox, again, way, .. } = &self.links[at];
            if let Way::Blocked(_, until) = way && now >= *until {
                self.links[at].way = Way::Asking;
                self.look_up(at);
                continue;
            }
            if outbox.is_empty() && again.is_none() {
                continue;
            }
            let Some((path, route)) = self.links[at].path() else { continue };
            // Lines go on gathering while the route is held back, and then share a message.
            if !self.rest.ready(&route, now) {
                continue;
            }
            let link = &mut self.links[at];
            let format = Format { server: &self.server, webhook: matches!(link.way, Way::Webhook(_)), cards: self.config.events.cards, mentions: &self.mentions };
            let Some((mut body, simple)) = link.again.take().or_else(|| link.outbox.next(&format).map(|body| (body, false))) else { continue };
            let kind = Kind::Message(link.id.get(), simple);
            let bot = link.way == Way::Bot;
            if bot {
                // Sent again after an answer that got lost, Discord knows it by this. Webhooks have no such thing.
                self.nonce += 1;
                (body["nonce"], body["enforce_nonce"]) = (format!("{now}-{}", self.nonce).into(), true.into());
            }
            self.rest.push(Request { kind, method: "POST", path, body: Some(body.to_string()), route, bot, expires: i64::MAX });
        }
    }

    // --- the tick ---------------------------------------------------------------------------------

    pub fn on_tick(&mut self, ctx: Ctx) {
        if self.stopping {
            return;
        }
        if std::mem::take(&mut self.saved) {
            // The next version didn't take over, so this one still has its queues.
            ctx.remove_record(QUEUES);
        }
        let now = ctx.now();
        self.ticks += 1;
        if self.ticks % 20 == 1 {
            self.count_players(ctx, now);
        }
        self.read_frames(ctx);
        if let Some(gateway) = &mut self.gateway {
            let steps = gateway.tick(now, ctx.random(1000));
            self.follow(ctx, steps);
        }
        if now >= self.old_until && self.socket.is_some() && self.gateway.as_ref().is_some_and(|gateway| gateway.state == State::Live) {
            self.old_socket.take().into_iter().for_each(|socket| ctx.cancel(socket));
        }
        if self.wants_advancements() {
            self.go_round(ctx);
        }
        self.show_messages(ctx, now);
        self.pump(ctx, now);
    }

    /// Sends what can go out now.
    fn pump(&mut self, ctx: Ctx, now: i64) {
        self.send_chat(now);
        self.send_requests(ctx, now);
    }

    fn count_players(&mut self, ctx: Ctx, now: i64) {
        self.players = ctx.players();
        self.max_players = ctx.max_players();
        let counts = [("online", self.players.len().to_string()), ("max", self.max_players.to_string())];
        let values: Vec<_> = counts.iter().map(|(name, value)| (*name, value.as_str())).collect();
        let presence = fill_text(&self.config.bot.presence, &values);
        if presence != self.presence && now - self.presence_at >= 15 * SECOND {
            (self.presence, self.presence_at) = (presence, now);
            let activity: Activity = MinimalActivity { kind: ActivityType::Watching, name: cut(&self.presence, 128), url: None }.into();
            let shown = UpdatePresencePayload::new([activity], false, None, Presence::Online).ok().filter(|_| !self.presence.trim().is_empty());
            if let Some(gateway) = &mut self.gateway {
                let step = gateway.show(shown);
                self.follow(ctx, step.into_iter().collect());
            }
        }
        if !self.config.bot.topic.is_empty() {
            self.set_topics(now, &fill_text(&self.config.bot.topic, &values));
        }
    }

    fn set_topics(&mut self, now: i64, topic: &str) {
        let topic = cut(topic, 1024);
        let mut due = Vec::new();
        for link in &mut self.links {
            let changed = link.topic.as_deref() != Some(&topic);
            if link.settings.events && link.guild.is_some() && link.parent.is_none() && changed && now - link.topic_at >= 10 * MINUTE {
                (link.topic, link.topic_at) = (Some(topic.clone()), now);
                due.push(link.id);
            }
        }
        for id in due {
            self.ask(Kind::Topic, "PATCH", format!("/channels/{id}"), Some(json!({"topic": topic})));
        }
    }

    /// The server is stopping, so this is the last call that can send. The host lets what's under way
    /// finish, so each channel gets all it can in one message.
    pub fn on_stopping(&mut self, ctx: Ctx) {
        let template = self.config.events.stop.clone();
        self.event(ctx, &template, None, &[], RED);
        self.stopping = true;
        self.take_back();
        let now = ctx.now();
        let mut lost = 0;
        for at in 0..self.links.len() {
            let link = &mut self.links[at];
            let format = Format { server: &self.server, webhook: matches!(link.way, Way::Webhook(_)), cards: self.config.events.cards, mentions: &self.mentions };
            let dropped = link.outbox.dropped;
            let waiting = link.outbox.len() + usize::from(link.again.is_some());
            let reachable = link.path().filter(|(_, route)| !self.rest.failing(route));
            let Some((path, route)) = reachable else {
                lost += waiting;
                continue;
            };
            let room = self.rest.room(&route, now);
            let mut bodies: Vec<_> = link.again.take().map(|(body, _)| body).into_iter().collect();
            while bodies.len() + 1 < room && !link.outbox.fits() {
                bodies.extend(link.outbox.next(&format));
            }
            bodies.extend(link.outbox.last(&format));
            lost += link.outbox.dropped - dropped;
            let (kind, bot) = (Kind::Message(link.id.get(), true), link.way == Way::Bot);
            for (at, body) in bodies.into_iter().enumerate() {
                let request = Request { kind: kind.clone(), method: "POST", path: path.clone(), body: Some(body.to_string()), route: route.clone(), bot, expires: i64::MAX };
                // Discord likely refuses what goes over its limit, and there's no later to try again in.
                if self.submit(ctx, &request, LAST_WORDS_MS).is_err() || at >= room {
                    lost += lines_in(&body);
                }
            }
            let topic = &self.config.bot.topic_offline;
            if !topic.is_empty() && !self.config.bot.topic.is_empty() && self.links[at].settings.events && self.has_bot() {
                let id = self.links[at].id;
                let body = json!({"topic": cut(topic, 1024)}).to_string();
                let request = Request { kind: Kind::Topic, method: "PATCH", path: format!("/channels/{id}"), body: Some(body), route: String::new(), bot: true, expires: i64::MAX };
                let _ = self.submit(ctx, &request, LAST_WORDS_MS);
            }
        }
        if lost > 0 {
            self.say(ctx, WARN, &format!("{lost} messages may not have got to Discord"));
        }
    }

    // --- reloads ----------------------------------------------------------------------------------

    /// Keeps what waits for the next version of the plugin.
    pub fn save(&mut self, ctx: Ctx) {
        if self.stopping {
            return;
        }
        // A reload is asked for, so the sessions before it don't count as ones that ended too soon.
        self.keep_pace(ctx, Pace { short: self.pace.short.min(1), ..self.pace });
        self.take_back();
        let waits = |link: &&Link| !link.outbox.is_empty() || link.again.is_some();
        let queues: HashMap<_, _> = self.links.iter().filter(waits).map(|link| (link.id.get(), (link.again.as_ref().map(|(body, _)| body), link.outbox.lines()))).collect();
        if queues.is_empty() {
            return;
        }
        if let Ok(data) = serde_json::to_vec(&queues) {
            self.saved = ctx.write_record(QUEUES, &Tag::map([("lines", Tag::Bytes(data))])).is_ok();
        }
    }

    pub fn restore(&mut self, ctx: Ctx) {
        let Some(record) = ctx.read_record(QUEUES) else { return };
        let Some(Tag::Bytes(data)) = record.get("lines") else { return };
        let queues: HashMap<u64, (Option<Value>, Vec<Line>)> = serde_json::from_slice(data).unwrap_or_default();
        for (id, (again, lines)) in queues {
            if let Some(link) = self.link(id) {
                link.again = again.map(simplest);
                lines.into_iter().for_each(|line| link.outbox.push(line));
            }
        }
        ctx.remove_record(QUEUES);
    }

    /// Reads the config again. Gives what went wrong, with the old settings still in use.
    pub fn reload(&mut self, ctx: Ctx) -> Result<(), String> {
        let text = ctx.read_file("config.toml").map_err(|_| format!("config.toml can't be read: {}", ctx.last_error()))?;
        let config = read_config(ctx, &text)?;
        self.pace.short = self.pace.short.min(1);
        self.apply(ctx, config, None);
        Ok(())
    }

    /// What `/discord status` says, a line each, with whether it's good news.
    pub fn status(&self) -> Vec<(String, bool)> {
        let mut lines = Vec::new();
        let gateway = match (&self.problem, &self.gateway) {
            (Some(problem), _) => (format!("Not connected: {problem}"), false),
            (None, None) if self.config.channels.is_empty() => ("Not set up: config.toml has no channels".into(), false),
            (None, None) => ("No bot, so nothing comes from Discord".into(), true),
            (None, Some(gateway)) => {
                let problem = gateway.problem.as_ref().map(|problem| format!(": {problem}")).unwrap_or_default();
                match gateway.state {
                    State::Live => ("Connected to Discord".into(), true),
                    State::Refused => (format!("Not connected{problem}"), false),
                    _ => (format!("Connecting to Discord{problem}"), false),
                }
            }
        };
        lines.push(gateway);
        for link in &self.links {
            let name = link.name.as_ref().map_or_else(|| link.id.to_string(), |name| format!("#{name}"));
            let (way, good) = match &link.way {
                Way::Webhook(_) => ("as players, through a webhook".to_owned(), true),
                Way::Bot => ("under the bot's name. It may not manage webhooks".into(), true),
                Way::Asking => ("still being looked up".into(), true),
                Way::Blocked(why, _) => (format!("nothing gets there: {why}"), false),
            };
            let waiting = if link.outbox.is_empty() { String::new() } else { format!(", {} waiting", link.outbox.len()) };
            let dropped = if link.outbox.dropped == 0 { String::new() } else { format!(", {} dropped", link.outbox.dropped) };
            lines.push((format!("{name}: {way}{waiting}{dropped}"), good));
        }
        lines.push((format!("{} messages sent, {} received", self.sent, self.received), true));
        lines.into_iter().map(|(line, good)| (self.clean(&line), good)).collect()
    }
}

/// An ID, which ETF may carry as a number.
/// Who used a slash command, for the log.
fn asker(interaction: &Interaction) -> String {
    interaction.author().map(|user| format!("{} ({})", printable(&user.name), user.id)).unwrap_or_default()
}

/// Whether someone may remove members, in any of Discord's ways.
fn moderates(permissions: Permissions) -> bool {
    permissions.intersects(Permissions::ADMINISTRATOR | Permissions::KICK_MEMBERS | Permissions::BAN_MEMBERS | Permissions::MODERATE_MEMBERS)
}

/// Whether a Java Edition account can have the name. Such a name is also safe in a command.
fn is_player_name(name: &str) -> bool {
    (1..=16).contains(&name.len()) && name.bytes().all(|byte| byte.is_ascii_alphanumeric() || byte == b'_')
}

fn no_player(name: &str) -> String {
    format!("There is no Java Edition player named {}.", escape(name, Allowed::default()))
}

fn number(value: &Value) -> Option<u64> {
    value.as_u64().or_else(|| value.as_str()?.parse().ok())
}

fn webhook(hook: &Value) -> Option<Webhook> {
    Some(Webhook { id: Id::new_checked(number(&hook["id"])?)?, token: hook["token"].as_str()?.to_owned() })
}

/// A message in its plainest form: only text, under the server's own name.
fn simplest(mut body: Value) -> (Value, bool) {
    let name = body["username"].as_str().map(|name| escape(name, Allowed::default()));
    if let Some(cards) = body["embeds"].as_array() {
        let lines: Vec<_> = cards.iter().filter_map(|card| card["author"]["name"].as_str()).map(|text| escape(text, Allowed::default())).collect();
        body["content"] = cut(&lines.join("\n"), 2000).into();
    } else if let (Some(name), Some(text)) = (name, body["content"].as_str())
        && body["avatar_url"].is_string()
    {
        body["content"] = cut(&format!("**{name}**: {text}"), 2000).into();
    }
    if let Some(fields) = body.as_object_mut() {
        fields.retain(|name, _| name == "content" || name == "allowed_mentions");
    }
    (body, true)
}

/// How many lines of the outbox a message has, as far as can be told from it.
fn lines_in(body: &Value) -> usize {
    body["embeds"].as_array().map_or_else(|| body["content"].as_str().unwrap_or_default().lines().count(), Vec::len)
}

/// Whether `line` starts with all the words of `allowed`.
fn allows(allowed: &str, line: &str) -> bool {
    let mut words = line.split_whitespace();
    let mut wanted = allowed.split_whitespace().map(|word| word.trim_start_matches('/')).peekable();
    // Every way to write a command runs it, so `minecraft:op` is no way round a list without `op`.
    wanted.peek().is_some() && (allowed.trim() == "*" || wanted.all(|word| words.next() == Some(word)))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_moderators_may_add_players() {
        for permission in [Permissions::KICK_MEMBERS, Permissions::BAN_MEMBERS, Permissions::MODERATE_MEMBERS, Permissions::ADMINISTRATOR] {
            assert!(moderates(permission | Permissions::SEND_MESSAGES), "{permission:?}");
        }
        assert!(!moderates(Permissions::empty()));
        assert!(!moderates(Permissions::MANAGE_MESSAGES | Permissions::MANAGE_NICKNAMES | Permissions::MANAGE_GUILD));
    }

    #[test]
    fn a_name_can_hold_no_more_than_a_name() {
        for name in ["a", "Maple_x_", "0123456789abcdef"] {
            assert!(is_player_name(name), "{name}");
        }
        for name in ["", "0123456789abcdefg", "@a", ".Bedrock", "a b", "a\nop a", "Zo\u{eb}", "../x", "a?b"] {
            assert!(!is_player_name(name), "{name:?}");
        }
    }
}
