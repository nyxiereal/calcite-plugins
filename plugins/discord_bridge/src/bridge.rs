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
    abi::{Ctx, INFO, Player, WARN},
    config::{Channel, Config, Webhook},
    game::{self, Advancement, Cause},
    gateway::{Gateway, Pace, State, Step},
    incoming::{self, Guild, Limits, Role},
    names,
    outbox::{Form, Format, Line, Outbox, Sender, mentions},
    rest::{Answer, Outcome, Request, Rest},
    template::{fill, fill_text},
    text::{Allowed, cut, escape, printable, printable_lines},
};

pub const ON_HTTP: u32 = 1;
pub const ON_SOCKET: u32 = 2;
pub const ON_ADVANCEMENTS: u32 = 3;

/// Discord's code for a channel or a thread that isn't there.
const UNKNOWN_CHANNEL: u64 = 10003;

const CONFIG_FILE: &str = "config.toml";
const TOKEN_FILE: &str = "token.txt";
/// The record the queues are kept in over a reload. What doesn't fit is in `queues.1` and so on.
const QUEUES: &str = "queues";
/// How much of the queues a record holds. The host refuses a record over 1 MiB.
const QUEUES_PART: usize = 512 * 1024;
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
/// How long to wait before the next try for what someone has to put right on Discord.
const BLOCKED_MS: i64 = 5 * MINUTE;
/// How long to wait before the next try for a list of roles that can't be used.
const NO_ROLES_MS: i64 = 10 * MINUTE;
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
    /// A message, by its channel.
    Message(u64, Form),
    Roles(u64),
    /// A channel that a message named, after its server.
    Named(u64, u64),
    Command,
    Reply,
    /// The answer to `/whitelist` that says a name is being looked up.
    Pending(Listing),
    /// Mojang profile lookup for the requested name.
    Lookup(Listing),
    Topic(u64),
}

/// A name that someone on Discord wants on the whitelist.
#[derive(Clone, Debug, PartialEq)]
pub struct Listing {
    name: String,
    bedrock: bool,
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
    /// A message to send before the rest, after it didn't get through.
    again: Option<(Value, Form)>,
    topic: Option<String>,
    topic_at: i64,
    /// Whether its webhooks are to be looked at once the gateway has said who the bot is.
    held: bool,
}

impl Link {
    fn new(settings: Channel, id: Id<ChannelMarker>) -> Link {
        let way = first_way(&settings);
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

/// How messages go before anything is known: through the config's webhook, if it has one.
fn first_way(settings: &Channel) -> Way {
    settings.webhook().map_or(Way::Asking, Way::Webhook)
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
    /// The messages still under way from before the token changed.
    old_token: HashSet<u64>,
    links: Vec<Link>,
    guilds: HashMap<u64, Guild>,
    /// When a minute of asking for channels' names began, and how many were asked for.
    lookups: (i64, u32),
    app: Option<Id<ApplicationMarker>>,
    me: Option<u64>,
    /// The servers the slash commands were sent to.
    commanded: HashSet<u64>,
    /// The local whitelist helper answers in the plugin folder.
    bedrock: Option<(Listing, i64)>,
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
    looks: (i64, usize),
    /// The last mob that hurt each player, and when.
    hurt: HashMap<u128, (Tag, u64, i64)>,
    nonce: u64,
    sent: u64,
    received: u64,
    /// How many records the queues were just saved in for the next version, which may not have loaded.
    saved: usize,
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
        // After a crash the host still has the config from when it loaded the plugin, which /discord
        // reload may have replaced since. The file isn't there yet as the default is being written.
        let text = ctx.read_file(CONFIG_FILE).or_else(|_| ctx.config());
        let (config, problem) = match text.map_err(|_| "config.toml can't be read".into()).and_then(|text| read_config(ctx, &text)) {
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
            old_token: HashSet::new(),
            links: Vec::new(),
            guilds: HashMap::new(),
            lookups: (0, 0),
            app: None,
            me: None,
            commanded: HashSet::new(),
            bedrock: None,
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
            looks: (0, 0),
            hurt: HashMap::new(),
            nonce: 0,
            sent: 0,
            received: 0,
            saved: 0,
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
        if let Some(problem) = &problem {
            ctx.log(WARN, &format!("Not connected: {problem}. Fix it, then run /discord reload"));
        }
        self.take_back();
        // A message that's under way goes on. Cancelled, it might be lost, and sent again it might come twice.
        for op in self.rest.clear(|kind| matches!(kind, Kind::Message(..))) {
            ctx.cancel(op);
        }
        if config.token != self.config.token {
            self.old_token.extend(self.rest.under_way());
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
                (link.outbox, link.again) = (before.outbox, before.again.map(|(body, form)| simplest(body, form)));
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
    }

    /// Puts messages that wait for another try back with their channels.
    fn take_back(&mut self) {
        for request in self.rest.take(|kind| matches!(kind, Kind::Message(..))) {
            self.give_back(request);
        }
    }

    /// Puts a message back with its channel, to go before the rest in the way that's right by then.
    fn give_back(&mut self, request: Request<Kind>) {
        if let Kind::Message(id, form) = request.kind
            && let Some(link) = self.link(id)
        {
            link.again = request.body.and_then(|body| serde_json::from_str(&body).ok()).map(|body| (body, form));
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
        let request = Request { kind, method, path, body: body.map(|body| body.to_string()), route, bot: true, expires: i64::MAX };
        // Only the last of these counts. The others each make something.
        if method == "POST" { self.rest.push(request) } else { self.rest.renew(request) }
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
        self.rest.renew(Request { kind: Kind::Hook(id.get()), method: "GET", route: format!("GET {path}"), path, body: None, bot: false, expires: i64::MAX });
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
            match self.submit(ctx, &request, HTTP_MS) {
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
        let old_token = self.old_token.remove(&op);
        match (outcome, listing) {
            (Outcome::Done(request, answer), _) => self.done(ctx, now, request.kind, answer),
            // This says nothing of what the bot may do with the token it has now.
            (Outcome::Failed(request, answer), _) if old_token && request.bot && matches!(answer.status, 401 | 403 | 404) => self.give_back(request),
            (Outcome::Failed(request, answer), _) => self.failed(ctx, now, request, answer),
            (Outcome::Again(_), Some(listing)) => {
                // A moderator is waiting for this answer. Let them decide when to retry.
                self.rest.abandon(&listing.route());
                self.finish(now, &listing, "Minecraft's accounts can't be looked up now. Try again in a minute.");
            }
            (Outcome::Again(problem), None) => {
                // The config may have changed since, so a message is sent anew rather than again.
                self.take_back();
                if let Some(problem) = problem {
                    self.say(ctx, WARN, &format!("Discord can't be reached, so messages wait: {problem}"));
                }
            }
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
                let Some(channel) = number(&answer.json()["channel_id"]).and_then(Id::new_checked) else {
                    return self.not_placed(ctx, now, id, "Discord didn't say which channel it's in");
                };
                if let Some(link) = self.link(id).filter(|link| !link.placed) {
                    link.parent = Some(channel).filter(|channel| *channel != link.id);
                    (link.placed, link.guessed) = (true, true);
                }
            }
            Kind::Message(..) => self.sent += 1,
            Kind::Roles(guild) => {
                if answer.body.len() <= MAX_ROLES_BYTES
                    && let Ok(roles) = serde_json::from_slice::<Vec<Role>>(&answer.body)
                {
                    self.guilds.entry(guild).or_default().roles = roles.into_iter().map(|role| (role.id.get(), role)).collect();
                } else {
                    self.no_roles(now, guild);
                }
            }
            Kind::Named(guild, id) => {
                let json = answer.json();
                // The bot may see channels of other servers, whose names aren't for this one.
                if number(&json["guild_id"]) == Some(guild) {
                    self.guilds.entry(guild).or_default().channels.insert(id, json["name"].as_str().map(printable));
                }
            }
            Kind::Pending(listing) if listing.bedrock => {
                if !self.config.whitelist.enabled || !self.config.whitelist.bedrock || !ctx.has_capability(crate::abi::CAP_CONSOLE) {
                    self.finish(now, &listing, "Bedrock whitelisting is unavailable on this server.");
                } else if self.bedrock.is_some() {
                    self.finish(now, &listing, "Another Bedrock lookup is in progress. Try again shortly.");
                } else if ctx.write_file(&format!("bedrock-{}.request", listing.interaction), &listing.name).is_err() {
                    self.finish(now, &listing, "Couldn't reach the Bedrock whitelist helper.");
                } else {
                    self.say(ctx, INFO, &format!("Discord user {} requested Bedrock whitelist add {}", listing.who, listing.name));
                    self.bedrock = Some((listing, now + MINUTE));
                }
            }
            Kind::Pending(listing) => {
                let (path, route) = (format!("/{}", listing.name), listing.route());
                self.rest.push(Request { kind: Kind::Lookup(listing), method: "GET", path, body: None, route, bot: false, expires: now + MINUTE });
            }
            Kind::Lookup(listing) => {
                let text = match answer.json()["name"].as_str() {
                    Some(name) if listing.name.eq_ignore_ascii_case(name) => self.add_to_whitelist(ctx, &listing, name),
                    _ if answer.status == 204 => self.no_player(&listing.name),
                    _ => "The profile service didn't confirm that player name. Try again later.".into(),
                };
                self.finish(now, &listing, &text);
            }
            Kind::Command | Kind::Reply | Kind::Topic(_) => {}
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
        let name = link.name.clone().unwrap_or_else(|| id.to_string());
        self.say(ctx, WARN, &format!("Linked with #{name}, but chat is sent under the bot's own name: {why}. For players' names and faces, give the bot the Manage Webhooks permission and run /discord reload"));
    }

    fn failed(&mut self, ctx: Ctx, now: i64, request: Request<Kind>, answer: Answer) {
        let problem = answer.problem();
        if answer.status == 401 && request.bot {
            let known = !self.has_bot();
            self.give_back(request);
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
                    link.way = Way::Blocked(format!("the bot can't see the channel ({problem})"), now + BLOCKED_MS);
                }
                self.say(ctx, WARN, &format!("The bot can't see channel {id} ({problem}). Check its ID, and that the bot is in the server and has View Channel"));
            }
            Kind::Webhooks(id) | Kind::NewWebhook(id) => {
                let why = if answer.status == 403 { "it may not manage webhooks".to_owned() } else { problem };
                self.use_bot(ctx, id, &why);
            }
            // The webhook is gone, and sending says so more plainly.
            Kind::Hook(id) if matches!(answer.status, 401 | 404) => self.link(id).into_iter().for_each(|link| link.placed = true),
            Kind::Hook(id) => self.not_placed(ctx, now, id, &problem),
            Kind::Named(..) => {}
            Kind::Message(id, form) => self.message_failed(ctx, now, id, form, request, &answer),
            Kind::Lookup(listing) => {
                let text = if answer.status == 404 { self.no_player(&listing.name) } else { format!("Minecraft's accounts can't be looked up now ({}).", answer.status) };
                self.finish(now, &listing, &text);
            }
            Kind::Roles(guild) => {
                self.no_roles(now, guild);
                self.say(ctx, WARN, &format!("Discord didn't give the names of the server's roles ({problem})"));
            }
            Kind::Command | Kind::Reply | Kind::Pending(_) | Kind::Topic(_) => {
                let what = match request.kind {
                    Kind::Command => "Discord refused a slash command",
                    Kind::Reply | Kind::Pending(_) => "Discord refused an answer to a slash command",
                    _ => "Discord refused a new channel topic. The bot needs the Manage Channels permission",
                };
                self.say(ctx, WARN, &format!("{what} ({problem})"));
            }
        }
    }

    /// A server's roles can't be read, so they aren't asked for with every message.
    fn no_roles(&mut self, now: i64, guild: u64) {
        self.guilds.entry(guild).or_default().asked_at = Some(now + NO_ROLES_MS - MINUTE);
    }

    /// Holds messages back while it isn't known where the webhook sends to. For a thread that would be
    /// the channel it's in, where others may read them.
    fn not_placed(&mut self, ctx: Ctx, now: i64, id: u64, why: &str) {
        let Some(link) = self.link(id).filter(|link| !link.placed && matches!(link.way, Way::Webhook(_))) else { return };
        link.way = Way::Blocked(format!("its webhook can't be looked up ({why})"), now + BLOCKED_MS);
        self.say(ctx, WARN, &format!("The webhook for channel {id} can't be looked up ({why}), so messages wait"));
    }

    fn message_failed(&mut self, ctx: Ctx, now: i64, id: u64, form: Form, request: Request<Kind>, answer: &Answer) {
        let gone = answer.json()["code"] == UNKNOWN_CHANNEL;
        if gone || matches!(answer.status, 401 | 403 | 404) {
            // Sent before a reload, it says nothing of how messages go now.
            let current = self.link(id).and_then(|link| link.path()).is_some_and(|(path, _)| path == request.path);
            self.give_back(request);
            if current {
                self.way_failed(ctx, now, id, gone, &answer.problem());
            }
            return;
        }
        let body: Option<Value> = request.body.and_then(|body| serde_json::from_str(&body).ok());
        let Some(link) = self.link(id) else { return };
        match body {
            // Discord didn't like something in it, which may be the name or the picture.
            Some(body) if form != Form::Simple => link.again = Some(simplest(body, form)),
            _ => self.say(ctx, WARN, &format!("Discord refused a message, so it was dropped ({})", answer.problem())),
        }
    }

    /// Finds another way to a channel, or waits. `gone` is whether Discord doesn't know the channel.
    fn way_failed(&mut self, ctx: Ctx, now: i64, id: u64, gone: bool, problem: &str) {
        let has_bot = self.has_bot();
        let Some(link) = self.link(id) else { return };
        let own = link.settings.webhook().is_none();
        if !matches!(link.way, Way::Webhook(_)) {
            link.way = Way::Blocked(format!("the bot can't write there ({problem})"), now + BLOCKED_MS);
            self.say(ctx, WARN, &format!("The bot can't write in channel {id} ({problem}). It needs the Send Messages permission"));
        } else if gone && (own || link.guessed) {
            // Without the thread's ID the webhook would send to the channel it's in, where others may read it.
            link.way = Way::Blocked(format!("the thread isn't there ({problem})"), now + BLOCKED_MS);
            self.say(ctx, WARN, &format!("Channel {id} isn't in its webhook's channel ({problem}), so messages wait. Check that it still exists, and its ID in config.toml"));
        } else if own && now - link.remade_at > 10 * MINUTE {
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
            let link = &mut self.links[at];
            // One from the config needs no bot, whatever was tried since.
            if !matches!(link.way, Way::Webhook(_)) {
                link.way = first_way(&link.settings);
            }
            if matches!(link.way, Way::Webhook(_)) {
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
        // While Discord doesn't answer, the first ones wait and no more are asked for.
        if now - self.lookups.0 >= MINUTE && !self.rest.any(|kind| matches!(kind, Kind::Named(..))) {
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
                let bedrock = self.config.whitelist.bedrock;
                let description = if bedrock { "Java name, or a dot and the Xbox gamertag for Bedrock" } else { "Their Java Edition name" };
                let mut options = vec![json!({"name": "player", "description": description, "type": 3, "required": true, "min_length": 1, "max_length": if bedrock { 17 } else { 16 }})];
                if bedrock {
                    options.push(json!({"name": "edition", "description": "Minecraft edition (defaults to Java)", "type": 3,
                        "choices": [{"name": "Java", "value": "java"}, {"name": "Bedrock", "value": "bedrock"}]}));
                }
                // Discord shows it to who has every permission given here, so this names only one.
                let shown = Permissions::KICK_MEMBERS.bits().to_string();
                let body = json!({"name": "whitelist", "description": "Let a player join the Minecraft server", "type": 1, "default_member_permissions": shown, "options": options});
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
            match self.listing(ctx, &interaction, given("player").unwrap_or_default(), given("edition").unwrap_or("java")) {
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
    fn listing(&self, ctx: Ctx, interaction: &Interaction, name: &str, edition: &str) -> Result<Listing, String> {
        let who = asker(interaction);
        // Discord hides the command from others, but a server's settings can show it to anyone.
        if !interaction.member.as_ref().and_then(|member| member.permissions).is_some_and(moderates) {
            self.say(ctx, WARN, &format!("Discord user {who} isn't allowed to use /whitelist"));
            return Err("Only those who may kick, ban or time out members can add players.".into());
        }
        let mut name = name.trim().to_owned();
        let mut bedrock = edition == "bedrock";
        // In the game and the log, a Bedrock name has a dot in front and underscores for spaces. No Java name has a dot.
        if self.config.whitelist.bedrock && let Some(tag) = name.strip_prefix('.') {
            name = tag.replace('_', " ").trim().to_owned();
            bedrock = true;
        }
        if bedrock && !self.config.whitelist.bedrock || !matches!(edition, "java" | "bedrock") {
            return Err("That edition isn't available on this server.".into());
        }
        if bedrock && (!(1..=16).contains(&name.chars().count()) || name.contains(['.', '/']) || name.chars().any(char::is_control)) {
            return Err("That isn't an Xbox gamertag. They have up to 16 characters.".into());
        }
        if !bedrock && !is_player_name(&name) {
            return Err(format!("That isn't a Java Edition name. They have up to 16 letters, digits and underscores.{}", self.bedrock_hint(&name)));
        }
        Ok(Listing { name, bedrock, who, interaction: interaction.id.get(), token: interaction.token.clone() })
    }

    /// How to add the name as a Bedrock player, for someone who forgot to choose the edition.
    fn bedrock_hint(&self, name: &str) -> String {
        let gamertag = !name.is_empty() && name.chars().count() <= 16 && name.chars().all(|c| c.is_alphanumeric() || c == '_' || c == ' ');
        if !self.config.whitelist.bedrock || !gamertag {
            return String::new();
        }
        format!(" If they play on Bedrock, put a dot in front of the name: **.{}**", escape(name, Allowed::default()))
    }

    fn no_player(&self, name: &str) -> String {
        format!("There is no Java Edition player named {}.{}", escape(name, Allowed::default()), self.bedrock_hint(name))
    }

    fn check_bedrock(&mut self, ctx: Ctx, now: i64) {
        let Some((listing, deadline)) = self.bedrock.take() else { return };
        let path = format!("bedrock-{}.result", listing.interaction);
        let text = match ctx.read_file(&path) {
            Ok(name) => {
                let _ = ctx.remove_file(&path);
                if name.is_empty() {
                    "Couldn't whitelist that gamertag. Check the spelling or try again later.".into()
                } else if ctx.run_console("whitelist reload").is_err() {
                    "Saved the account, but an operator needs to reload the whitelist.".into()
                } else {
                    format!("Saved **{}** to the whitelist and requested a reload.", escape(&name, Allowed::default()))
                }
            }
            Err(_) if now < deadline => {
                self.bedrock = Some((listing, deadline));
                return;
            }
            Err(_) => {
                let _ = ctx.remove_file(&format!("bedrock-{}.request", listing.interaction));
                "The Bedrock helper timed out. Ask an operator to check the whitelist.".into()
            }
        };
        self.finish(now, &listing, &text);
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

    /// After lag, several ticks' player tasks can arrive together. Skip extra polls before
    /// copying the heap. The next round still checks every unfinished advancement.
    pub fn allow_look(&mut self, tick: i64) -> bool {
        if self.looks.0 != tick {
            self.looks = (tick, 0);
        }
        // One batch of new players and one regular batch can be due together.
        if self.looks.1 >= 2 * MAX_LOOKS {
            return false;
        }
        self.looks.1 += 1;
        true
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
            let Link { id, outbox, again, way, .. } = &self.links[at];
            if let Way::Blocked(_, until) = way && now >= *until {
                let link = &mut self.links[at];
                // Without the bot's word on where the channel is, only its webhook can tell.
                link.way = if link.guessed || !link.placed { first_way(&link.settings) } else { Way::Asking };
                self.look_up(at);
                continue;
            }
            if outbox.is_empty() && again.is_none() {
                continue;
            }
            // One at a time, also when a reload changed the way, as the one before may have to go again.
            if self.rest.any(|kind| matches!(kind, Kind::Message(of, _) if *of == id.get())) {
                continue;
            }
            let Some((path, route)) = self.links[at].path() else { continue };
            // Lines go on gathering while the route is held back, and then share a message.
            if !self.rest.ready(&route, now) {
                continue;
            }
            let link = &mut self.links[at];
            let format = Format { server: &self.server, webhook: matches!(link.way, Way::Webhook(_)), cards: self.config.events.cards, mentions: &self.mentions };
            let bot = link.way == Way::Bot;
            let again = link.again.take().map(|(body, form)| suited(body, form, bot));
            let Some((mut body, form)) = again.or_else(|| link.outbox.next(&format)) else { continue };
            let kind = Kind::Message(link.id.get(), form);
            if bot && body.get("nonce").is_none() {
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
        // The next version didn't take over, so this one still has its queues.
        remove_queues(ctx, std::mem::take(&mut self.saved));
        let now = ctx.now();
        self.ticks += 1;
        if self.bedrock.is_some() && self.ticks % 10 == 0 {
            self.check_bedrock(ctx, now);
        }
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
            self.ask(Kind::Topic(id.get()), "PATCH", format!("/channels/{id}"), Some(json!({"topic": topic})));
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
            let bot = link.way == Way::Bot;
            let mut bodies: Vec<_> = link.again.take().map(|(body, form)| suited(body, form, bot).0).into_iter().collect();
            while bodies.len() + 1 < room && !link.outbox.fits() {
                bodies.extend(link.outbox.next(&format).map(|(body, _)| body));
            }
            bodies.extend(link.outbox.last(&format));
            lost += link.outbox.dropped - dropped;
            let kind = Kind::Message(link.id.get(), Form::Simple);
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
                let request = Request { kind: Kind::Topic(id.get()), method: "PATCH", path: format!("/channels/{id}"), body: Some(body), route: String::new(), bot: true, expires: i64::MAX };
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
        let queues: HashMap<_, _> = self.links.iter().filter(waits).map(|link| (link.id.get(), (link.again.clone().map(|(body, form)| simplest(body, form).0), link.outbox.lines()))).collect();
        if queues.is_empty() {
            return;
        }
        let data = match serde_json::to_vec(&queues) {
            Ok(data) => data,
            Err(error) => return self.say(ctx, WARN, &format!("The messages that wait for Discord can't be kept over the reload: {error}")),
        };
        let parts = data.len().div_ceil(QUEUES_PART);
        for (part, lines) in data.chunks(QUEUES_PART).enumerate() {
            let record = Tag::map([("parts", Tag::Int(parts as i32)), ("lines", Tag::Bytes(lines.to_vec()))]);
            if ctx.write_record(&queues_record(part), &record).is_err() {
                let why = ctx.last_error();
                remove_queues(ctx, part);
                return self.say(ctx, WARN, &format!("The messages that wait for Discord can't be kept over the reload: {why}"));
            }
        }
        self.saved = parts;
    }

    pub fn restore(&mut self, ctx: Ctx) {
        let Some(first) = ctx.read_record(QUEUES) else { return };
        // Up to 0.1.2 there was only one, which didn't say so.
        let parts = first.int("parts").and_then(|parts| usize::try_from(parts).ok()).unwrap_or(1);
        let mut data = Some(Vec::new());
        for record in std::iter::once(Some(first)).chain((1..parts).map(|part| ctx.read_record(&queues_record(part)))) {
            data = data.zip(record).and_then(|(mut data, record)| match record.get("lines") {
                Some(Tag::Bytes(lines)) => {
                    data.extend(lines);
                    Some(data)
                }
                _ => None,
            });
        }
        remove_queues(ctx, parts);
        let Some(queues) = data.and_then(|data| serde_json::from_slice::<HashMap<u64, (Option<Value>, Vec<Line>)>>(&data).ok()) else {
            return self.say(ctx, WARN, "The messages that waited for Discord before the reload can't be read, so they're lost");
        };
        for (id, (again, lines)) in queues {
            if let Some(link) = self.link(id) {
                // Up to 0.1.2 a message was kept as it was, and only its picture says it's a player's.
                link.again = again.map(|body| {
                    let form = if body["avatar_url"].is_string() { Form::Player } else { Form::Server };
                    simplest(body, form)
                });
                lines.into_iter().for_each(|line| link.outbox.push(line));
            }
        }
    }

    /// Reads the config again. Gives what went wrong, with the old settings still in use.
    pub fn reload(&mut self, ctx: Ctx) -> Result<(), String> {
        let text = ctx.read_file(CONFIG_FILE).map_err(|_| format!("config.toml can't be read: {}", ctx.last_error()))?;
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

fn number(value: &Value) -> Option<u64> {
    value.as_u64().or_else(|| value.as_str()?.parse().ok())
}

fn webhook(hook: &Value) -> Option<Webhook> {
    Some(Webhook { id: Id::new_checked(number(&hook["id"])?)?, token: hook["token"].as_str()?.to_owned() })
}

fn queues_record(part: usize) -> String {
    if part == 0 { QUEUES.into() } else { format!("{QUEUES}.{part}") }
}

fn remove_queues(ctx: Ctx, parts: usize) {
    (0..parts).for_each(|part| ctx.remove_record(&queues_record(part)));
}

/// A message that was made for one way, as the way it goes now takes it.
fn suited(mut body: Value, form: Form, bot: bool) -> (Value, Form) {
    if bot && body.get("username").is_some() {
        return simplest(body, form);
    }
    if !bot && let Some(fields) = body.as_object_mut() {
        fields.retain(|name, _| name != "nonce" && name != "enforce_nonce");
    }
    (body, form)
}

/// A message in its plainest form: only text, under the server's own name.
fn simplest(mut body: Value, form: Form) -> (Value, Form) {
    let name = body["username"].as_str().map(|name| escape(name, Allowed::default()));
    if let Some(cards) = body["embeds"].as_array() {
        let lines: Vec<_> = cards.iter().filter_map(|card| card["author"]["name"].as_str()).map(|text| escape(text, Allowed::default())).collect();
        body["content"] = cut(&lines.join("\n"), 2000).into();
    } else if form == Form::Player
        && let (Some(name), Some(text)) = (name, body["content"].as_str())
    {
        body["content"] = cut(&format!("**{name}**: {text}"), 2000).into();
    }
    if let Some(fields) = body.as_object_mut() {
        fields.retain(|name, _| name == "content" || name == "allowed_mentions");
    }
    (body, Form::Simple)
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
    use crate::fake_host::{Sent, host};

    const CTX: Ctx = Ctx(0);
    const THREAD: u64 = 11;
    const PARENT: u64 = 10;

    /// A config with channels, each with a webhook if it's given one's ID.
    fn config(token: &str, channels: &[(u64, Option<u64>)]) -> String {
        let channels: String = channels
            .iter()
            .map(|(id, hook)| format!("[[channels]]\nid = \"{id}\"\nwebhook_url = \"{}\"\n", hook.map_or(String::new(), |hook| format!("https://discord.com/api/webhooks/{hook}/secret{hook}"))))
            .collect();
        format!("token = \"{token}\"\n{channels}[advanced]\napi_url = \"https://d\"\n")
    }

    fn set_config(text: String) {
        host(|host| host.files.insert(CONFIG_FILE.into(), text));
    }

    /// A bridge with this config, on a host where nothing has happened.
    fn started(text: String) -> Bridge {
        host(|host| *host = Default::default());
        set_config(text);
        let mut bridge = Bridge::start(CTX);
        bridge.on_tick(CTX);
        bridge
    }

    /// Lets time pass, and a tick after it.
    fn later(bridge: &mut Bridge, ms: i64) {
        host(|host| host.now += ms);
        bridge.on_tick(CTX);
    }

    fn say(bridge: &mut Bridge, text: &str) {
        let sender = Sender { name: "Ann".into(), avatar: None };
        bridge.push(Line::Chat { sender, player: "Ann".into(), text: text.into() });
        bridge.on_tick(CTX);
    }

    fn sent() -> Vec<Sent> {
        host(|host| host.sent.clone())
    }

    /// The messages under way, as where they go and what they say.
    fn messages() -> Vec<(String, String)> {
        let posts = sent().into_iter().filter(|sent| sent.method == "POST" && (sent.url.contains("/messages") || sent.url.contains("wait=true")));
        posts.map(|sent| (sent.url.trim_start_matches("https://d").into(), sent.body["content"].as_str().unwrap_or_default().into())).collect()
    }

    fn message(url: &str, content: &str) -> Vec<(String, String)> {
        vec![(url.into(), content.into())]
    }

    /// Answers the one request to `path`.
    fn answer(bridge: &mut Bridge, method: &str, path: &str, status: i32, body: Value) {
        let found: Vec<_> = sent().into_iter().filter(|sent| sent.method == method && sent.url == format!("https://d{path}")).collect();
        assert_eq!(found.len(), 1, "{method} {path} among {:?}", sent());
        host(|host| host.answer(found[0].op, status, &body));
        bridge.on_http(CTX, found[0].op);
    }

    fn unknown_channel() -> Value {
        json!({"message": "Unknown Channel", "code": UNKNOWN_CHANNEL})
    }

    fn blocked(bridge: &Bridge) -> bool {
        matches!(bridge.links[0].way, Way::Blocked(..))
    }

    const IN_THREAD: &str = "/webhooks/5/secret5?wait=true&thread_id=11";

    #[test]
    fn a_thread_that_is_gone_holds_its_messages_until_it_is_back() {
        let mut bridge = started(config("", &[(THREAD, Some(5))]));
        answer(&mut bridge, "GET", "/webhooks/5/secret5", 200, json!({"channel_id": PARENT.to_string()}));
        say(&mut bridge, "secret plans");
        for _ in 0..3 {
            assert_eq!(messages(), message(IN_THREAD, "secret plans"));
            answer(&mut bridge, "POST", IN_THREAD, 400, unknown_channel());
            later(&mut bridge, BLOCKED_MS - SECOND);
            assert!(blocked(&bridge) && messages().is_empty());
            // One tick finds that the wait is over, and the next sends.
            later(&mut bridge, SECOND);
            later(&mut bridge, SECOND);
        }
        answer(&mut bridge, "POST", IN_THREAD, 200, json!({}));
        say(&mut bridge, "more");
        assert_eq!(messages(), message(IN_THREAD, "more"));
    }

    #[test]
    fn nothing_is_sent_while_the_webhooks_channel_is_not_known() {
        let mut bridge = started(config("", &[(THREAD, Some(5))]));
        say(&mut bridge, "secret plans");
        for (status, body) in [(403, json!({})), (200, json!({}))] {
            answer(&mut bridge, "GET", "/webhooks/5/secret5", status, body);
            assert!(blocked(&bridge));
            later(&mut bridge, BLOCKED_MS);
            later(&mut bridge, SECOND);
            assert!(messages().is_empty());
        }
        answer(&mut bridge, "GET", "/webhooks/5/secret5", 200, json!({"channel_id": PARENT.to_string()}));
        assert_eq!(messages(), message(IN_THREAD, "secret plans"));
    }

    #[test]
    fn a_bridge_that_starts_over_has_the_newest_config() {
        let old = config("", &[(1, Some(5))]);
        let mut bridge = started(old.clone());
        host(|host| host.config = Some(old));
        set_config(config("", &[(2, Some(6))]));
        assert_eq!(bridge.reload(CTX), Ok(()));
        // The host starts a crashed plugin over with the config from when it was loaded.
        let bridge = Bridge::start(CTX);
        assert_eq!(bridge.links.iter().map(|link| link.id.get()).collect::<Vec<_>>(), [2]);
        // The file isn't there yet as the host writes the first one.
        host(|host| host.files.clear());
        assert_eq!(Bridge::start(CTX).links[0].id.get(), 1);
    }

    fn line(text: String) -> Line {
        Line::Chat { sender: Sender { name: "Ann".into(), avatar: None }, player: "Ann".into(), text }
    }

    #[test]
    fn a_long_backlog_outlives_a_reload() {
        let text = config("", &[(1, Some(5)), (2, Some(6)), (3, Some(7))]);
        let mut bridge = started(text);
        for number in 0..400 {
            bridge.push(line(format!("{number} {}", "\u{e9}".repeat(1000))));
        }
        let wanted: Vec<_> = bridge.links.iter().map(|link| (link.id, link.outbox.lines())).collect();
        bridge.save(CTX);
        assert!(host(|host| host.records.len()) > 4, "it fits in fewer records than the test is for");
        let mut next = Bridge::start(CTX);
        next.restore(CTX);
        assert_eq!(next.links.iter().map(|link| (link.id, link.outbox.lines())).collect::<Vec<_>>(), wanted);
        let left = host(|host| host.records.keys().cloned().collect::<Vec<_>>());
        assert_eq!(left, [PACE], "records stayed behind");
        // When the next version doesn't load, this one takes its records away.
        bridge.save(CTX);
        bridge.on_tick(CTX);
        assert_eq!(host(|host| host.records.len()), 1);
    }

    #[test]
    fn a_backlog_that_cannot_be_kept_is_reported() {
        let mut bridge = started(config("", &[(1, Some(5))]));
        (0..400).for_each(|_| bridge.push(line("x".repeat(1900))));
        host(|host| host.refused_record = Some("queues.1".into()));
        bridge.save(CTX);
        assert!(host(|host| host.log.iter().any(|line| line.contains("can't be kept over the reload: refused by the test"))));
        assert!(!host(|host| host.records.contains_key(QUEUES)));
        // A part that's missing is told of too.
        host(|host| host.refused_record = None);
        bridge.save(CTX);
        host(|host| host.records.remove("queues.1"));
        bridge.restore(CTX);
        assert!(host(|host| host.log.iter().any(|line| line.contains("can't be read, so they're lost"))));
        assert!(!host(|host| host.records.contains_key(QUEUES)));
    }

    #[test]
    fn the_record_of_an_older_version_is_read() {
        let mut bridge = started(config("", &[(1, Some(5))]));
        let again = json!({"content": "first", "username": "Ann", "avatar_url": "https://x.org/a", "allowed_mentions": {"parse": []}});
        let queues = HashMap::from([(1, (Some(again), vec![line("second".into())]))]);
        CTX.write_record(QUEUES, &Tag::map([("lines", Tag::Bytes(serde_json::to_vec(&queues).unwrap()))])).unwrap();
        bridge.restore(CTX);
        assert_eq!(bridge.links[0].again.as_ref().unwrap().0["content"], "**Ann**: first");
        assert_eq!(bridge.links[0].outbox.lines(), [line("second".into())]);
    }

    /// A bridge with a message under way through webhook 5 in channel 1.
    fn sending() -> Bridge {
        let mut bridge = started(config("", &[(1, Some(5))]));
        answer(&mut bridge, "GET", "/webhooks/5/secret5", 200, json!({"channel_id": "1"}));
        say(&mut bridge, "under way");
        assert_eq!(messages(), message("/webhooks/5/secret5?wait=true", "under way"));
        bridge
    }

    #[test]
    fn a_message_under_way_is_not_sent_again_to_a_channel_that_was_removed() {
        let mut bridge = sending();
        set_config(config("", &[(2, Some(6))]));
        bridge.reload(CTX).unwrap();
        answer(&mut bridge, "POST", "/webhooks/5/secret5?wait=true", 503, json!({}));
        for _ in 0..5 {
            later(&mut bridge, MINUTE);
            assert!(messages().is_empty());
        }
    }

    #[test]
    fn a_message_under_way_goes_to_the_new_webhook_and_before_the_rest() {
        for (status, body) in [(503, json!({})), (429, json!({"retry_after": 1})), (404, json!({"code": 10015}))] {
            let mut bridge = sending();
            set_config(config("", &[(1, Some(6))]));
            bridge.reload(CTX).unwrap();
            answer_new_hook(&mut bridge);
            say(&mut bridge, "behind it");
            assert_eq!(messages(), message("/webhooks/5/secret5?wait=true", "under way"));
            answer(&mut bridge, "POST", "/webhooks/5/secret5?wait=true", status, body);
            assert_eq!(messages(), message("/webhooks/6/secret6?wait=true", "under way"), "after a {status}");
            answer(&mut bridge, "POST", "/webhooks/6/secret6?wait=true", 200, json!({}));
            later(&mut bridge, SECOND);
            assert_eq!(messages(), message("/webhooks/6/secret6?wait=true", "behind it"));
        }
    }

    fn answer_new_hook(bridge: &mut Bridge) {
        bridge.on_tick(CTX);
        answer(bridge, "GET", "/webhooks/6/secret6", 200, json!({"channel_id": "1"}));
    }

    #[test]
    fn the_gateway_is_looked_for_however_many_channels_there_are() {
        let channels: Vec<_> = (1..=250).map(|id| (id, None)).collect();
        let mut bridge = started(config("token", &channels));
        bridge.on_tick(CTX);
        let urls: Vec<_> = sent().into_iter().map(|sent| sent.url).collect();
        assert_eq!(urls.iter().filter(|url| url.starts_with("https://d/channels/")).count(), 250);
        assert!(urls.contains(&"https://d/gateway/bot".into()));
    }

    /// A bridge that writes as the bot in channel 1, which has no webhook.
    fn as_bot() -> Bridge {
        let mut bridge = started(config("token", &[(1, None)]));
        bridge.app = Id::new_checked(7);
        answer(&mut bridge, "GET", "/channels/1", 200, json!({"type": 0, "name": "chat", "guild_id": "3"}));
        bridge.on_tick(CTX);
        answer(&mut bridge, "GET", "/channels/1/webhooks", 403, json!({}));
        assert_eq!(bridge.links[0].way, Way::Bot);
        bridge
    }

    #[test]
    fn a_message_the_bot_may_not_send_yet_is_kept() {
        for status in [403, 404] {
            let mut bridge = as_bot();
            say(&mut bridge, "first");
            say(&mut bridge, "second");
            answer(&mut bridge, "POST", "/channels/1/messages", status, json!({"message": "Missing Permissions"}));
            assert!(blocked(&bridge) && messages().is_empty());
            later(&mut bridge, BLOCKED_MS);
            answer(&mut bridge, "GET", "/channels/1", 200, json!({"type": 0, "name": "chat", "guild_id": "3"}));
            answer(&mut bridge, "GET", "/channels/1/webhooks", 403, json!({}));
            assert_eq!(messages(), message("/channels/1/messages", "**Ann**: first"));
            answer(&mut bridge, "POST", "/channels/1/messages", 200, json!({}));
            later(&mut bridge, SECOND);
            assert_eq!(messages(), message("/channels/1/messages", "**Ann**: second"));
        }
    }

    /// `as_bot` with a message under way and one behind it, after a reload with a new token.
    fn with_new_token(channel: u64) -> Bridge {
        let mut bridge = as_bot();
        say(&mut bridge, "first");
        say(&mut bridge, "second");
        set_config(config("new", &[(channel, None)]));
        bridge.reload(CTX).unwrap();
        bridge.app = Id::new_checked(8);
        bridge.on_tick(CTX);
        answer(&mut bridge, "GET", &format!("/channels/{channel}"), 200, json!({"type": 0, "name": "chat", "guild_id": "3"}));
        answer(&mut bridge, "GET", &format!("/channels/{channel}/webhooks"), 403, json!({}));
        assert_eq!(bridge.links[0].way, Way::Bot);
        assert_eq!(messages(), message("/channels/1/messages", "**Ann**: first"));
        bridge
    }

    #[test]
    fn a_refusal_of_the_old_token_does_not_stop_the_new_one() {
        for status in [401, 403, 404] {
            let mut bridge = with_new_token(1);
            answer(&mut bridge, "POST", "/channels/1/messages", status, json!({}));
            assert!(bridge.has_bot() && bridge.links[0].way == Way::Bot, "after a {status}");
            for text in ["**Ann**: first", "**Ann**: second"] {
                assert_eq!(messages(), message("/channels/1/messages", text));
                answer(&mut bridge, "POST", "/channels/1/messages", 200, json!({}));
                later(&mut bridge, SECOND);
            }
            assert!(messages().is_empty());
        }
        // A message for a channel that was removed isn't sent anywhere else.
        let mut bridge = with_new_token(2);
        answer(&mut bridge, "POST", "/channels/1/messages", 401, json!({}));
        assert!(bridge.has_bot() && messages().is_empty());
    }

    #[test]
    fn a_message_the_old_token_sent_is_not_sent_twice() {
        let mut bridge = with_new_token(1);
        answer(&mut bridge, "POST", "/channels/1/messages", 200, json!({}));
        later(&mut bridge, SECOND);
        assert_eq!(messages(), message("/channels/1/messages", "**Ann**: second"));
        // The new token can still be refused.
        answer(&mut bridge, "POST", "/channels/1/messages", 401, json!({}));
        assert!(!bridge.has_bot());
    }

    #[test]
    fn a_message_that_is_tried_again_keeps_the_nonce_discord_knows_it_by() {
        let mut bridge = as_bot();
        say(&mut bridge, "hello");
        let nonce = || sent().into_iter().find(|sent| sent.url.ends_with("/messages")).map(|sent| sent.body["nonce"].clone()).unwrap();
        let first = nonce();
        answer(&mut bridge, "POST", "/channels/1/messages", 503, json!({}));
        later(&mut bridge, MINUTE);
        assert_eq!(nonce(), first);
        // A webhook has no use for it.
        assert_eq!(suited(json!({"content": "x", "nonce": first, "enforce_nonce": true}), Form::Server, false).0, json!({"content": "x"}));
    }

    #[test]
    fn a_player_without_a_picture_is_still_named_by_the_bot() {
        let server = Sender { name: "Server".into(), avatar: Some("https://x.org/s".into()) };
        let nobody = mentions(false, false, false);
        let format = Format { server: &server, webhook: true, cards: true, mentions: &nobody };
        let plain = |lines: usize| {
            let mut outbox = Outbox::default();
            (0..lines).for_each(|_| outbox.push(line("hi".into())));
            let (body, form) = outbox.next(&format).unwrap();
            let (body, form) = suited(body, form, true);
            assert_eq!((form, body.get("username")), (Form::Simple, None));
            body["content"].as_str().unwrap().to_owned()
        };
        assert_eq!(plain(1), "**Ann**: hi");
        // These name their players already, whatever picture the server has.
        assert_eq!(plain(30).lines().next(), Some("**Ann**: hi"));
    }

    #[test]
    fn roles_that_cannot_be_read_are_not_asked_for_with_every_message() {
        let mut bridge = as_bot();
        let asked = || sent().iter().filter(|sent| sent.url.ends_with("/roles")).count();
        bridge.on_tick(CTX);
        answer(&mut bridge, "GET", "/guilds/3/roles", 403, json!({}));
        let now = host(|host| host.now);
        for (wait, wanted) in [(MINUTE, 0), (NO_ROLES_MS - 1, 0), (NO_ROLES_MS, 1)] {
            bridge.learn(now + wait, 3);
            bridge.on_tick(CTX);
            assert_eq!(asked(), wanted, "after {wait} ms");
        }
    }

    #[test]
    fn delayed_advancement_tasks_share_one_tick_limit() {
        let mut bridge = Bridge::start(Ctx(0));
        for tick in [12, 13, 30] {
            assert_eq!((0..300).filter(|_| bridge.allow_look(tick)).count(), 2 * MAX_LOOKS);
        }
    }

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
