//! The gateway session: connecting, identifying, heartbeats, resuming and backing off. It only
//! decides. The bridge does what it's told in `Step`s and hands it what the socket got.

use serde_json::{Value, json};
use twilight_model::gateway::{
    Capabilities, Intents, OpCode,
    payload::outgoing::{
        Identify, Resume,
        identify::{IdentifyInfo, IdentifyProperties},
        update_presence::UpdatePresencePayload,
    },
};

use crate::{config::trusted, etf};

const QUERY: &str = "?v=10&encoding=etf";
/// How long a connection may take to say hello, and a session to start.
const PATIENCE_MS: i64 = 30_000;
const MAX_BACKOFF_MS: i64 = 120_000;
/// How many tries at resuming may fail in a row before a new session is started.
const MAX_RESUMES: u32 = 4;

#[derive(Debug)]
pub enum Step {
    /// Ask the API where the gateway is, and answer with `found`.
    Find,
    /// Open a socket. The one before stays open until the new one has taken the session over:
    /// closing it ends the session, as the host closes sockets with code 1000.
    Connect(String),
    Send(Vec<u8>),
    /// The session is up, so a socket kept from before can go.
    Settled { resumed: bool },
    Event { name: String, data: Value },
    /// Something for the log.
    Say(String),
}

#[derive(Clone, Copy, Debug, PartialEq)]
pub enum State {
    /// Between connections, until the time it holds.
    Waiting(i64),
    Finding(i64),
    /// Opened at the time it holds, with no hello yet.
    Opening(i64),
    /// Said hello and identified or resumed at the time it holds.
    Starting(i64),
    Live,
    /// Discord won't take the bot as it's set up.
    Refused,
}

struct Session {
    id: String,
    url: String,
}

struct Heart {
    every: i64,
    next: i64,
    answered: bool,
}

pub struct Gateway {
    token: String,
    pub state: State,
    /// Why the bot was refused, or what ended the last connection.
    pub problem: Option<String>,
    url: Option<String>,
    session: Option<Session>,
    seq: Option<u64>,
    heart: Option<Heart>,
    failures: u32,
    next_identify: i64,
    presence: Option<UpdatePresencePayload>,
}

impl Gateway {
    pub fn new(token: String) -> Gateway {
        Gateway {
            token,
            state: State::Waiting(0),
            problem: None,
            url: None,
            session: None,
            seq: None,
            heart: None,
            failures: 0,
            next_identify: 0,
            presence: None,
        }
    }

    /// The status shown for the bot, from its next session or, while it's live, at once.
    pub fn show(&mut self, presence: UpdatePresencePayload) -> Option<Step> {
        self.presence = Some(presence);
        (self.state == State::Live).then(|| self.send(OpCode::PresenceUpdate, json!(self.presence)))
    }

    /// Does what's due. `jitter` is a random number below 1000.
    pub fn tick(&mut self, now: i64, jitter: i64) -> Vec<Step> {
        let mut steps = Vec::new();
        match self.state {
            State::Waiting(until) if now >= until => match (&self.session, &self.url) {
                (Some(Session { url, .. }), _) => {
                    steps.push(Step::Connect(url.clone()));
                    self.state = State::Opening(now);
                }
                (None, None) => {
                    steps.push(Step::Find);
                    self.state = State::Finding(now);
                }
                // Discord takes one new session every 5 seconds.
                (None, Some(_)) if now < self.next_identify => self.state = State::Waiting(self.next_identify),
                (None, Some(url)) => {
                    steps.push(Step::Connect(url.clone()));
                    self.state = State::Opening(now);
                }
            },
            State::Opening(since) | State::Starting(since) if now - since > PATIENCE_MS => self.failed(now, jitter, "Discord's gateway didn't answer"),
            _ => {}
        }
        if let (Some(heart), State::Starting(_) | State::Live) = (&mut self.heart, self.state)
            && now >= heart.next
        {
            if heart.answered {
                heart.answered = false;
                heart.next = now + heart.every;
                steps.push(self.beat());
            } else {
                // The connection is dead, though nothing closed it.
                self.failed(now, jitter, "Discord's gateway stopped answering");
            }
        }
        steps
    }

    /// What asking for the gateway's address gave: the URL and how long to wait before a new
    /// session, or a problem that may pass.
    pub fn found(&mut self, now: i64, jitter: i64, answer: Result<(String, i64), String>) {
        if !matches!(self.state, State::Finding(_)) {
            return;
        }
        match answer {
            Ok((url, _)) if !trusted(&url) => self.refuse("Discord's API gave a gateway address that isn't encrypted".into()),
            Ok((url, wait)) => {
                self.url = Some(address(&url));
                self.next_identify = self.next_identify.max(now + wait);
                self.state = State::Waiting(now);
            }
            Err(problem) => self.failed(now, jitter, &problem),
        }
    }

    pub fn refuse(&mut self, problem: String) {
        self.problem = Some(problem);
        self.state = State::Refused;
        self.session = None;
        self.heart = None;
    }

    /// The socket closed, or didn't open.
    pub fn closed(&mut self, now: i64, jitter: i64, error: &str) {
        if self.state == State::Refused {
            return;
        }
        let code = error.split_once("closed: ").and_then(|(_, rest)| rest.split(' ').next()?.parse::<u16>().ok());
        let refused = match code {
            Some(4004) => "Discord doesn't accept the bot's token. Copy a new one from the Bot page of the developer portal",
            Some(4013 | 4014) => "Turn on Message Content Intent on the Bot page of the developer portal",
            Some(4010..=4012) => "Discord doesn't accept this version of the bridge",
            _ => {
                // 1000 and 1001 end a session, as do a bad sequence number and a timeout.
                if matches!(code, Some(1000 | 1001 | 4003 | 4007 | 4009)) {
                    self.session = None;
                }
                return self.failed(now, jitter, &format!("the connection to Discord's gateway ended: {error}"));
            }
        };
        self.refuse(refused.into());
    }

    fn failed(&mut self, now: i64, jitter: i64, problem: &str) {
        self.problem = Some(problem.to_owned());
        self.heart = None;
        self.failures += 1;
        if self.failures > MAX_RESUMES {
            self.session = None;
        }
        if self.failures > 2 * MAX_RESUMES {
            // The address may have changed too.
            self.url = None;
        }
        // The first try comes at once, as most disconnects are routine.
        let wait = if self.failures == 1 { 0 } else { (1000 << self.failures.min(8)).min(MAX_BACKOFF_MS) };
        self.state = State::Waiting(now + wait + wait * jitter / 2000 + jitter);
    }

    /// A message from the socket.
    pub fn message(&mut self, now: i64, jitter: i64, data: &[u8]) -> Vec<Step> {
        let Some(payload) = etf::decode(data) else {
            return vec![Step::Say("A message from Discord's gateway couldn't be read".into())];
        };
        let body = &payload["d"];
        match payload["op"].as_u64() {
            Some(10) => {
                let every = body["heartbeat_interval"].as_i64().unwrap_or(41_250).max(1000);
                self.heart = Some(Heart { every, next: now + every * jitter / 1000, answered: true });
                self.state = State::Starting(now);
                vec![self.start(now)]
            }
            Some(1) => vec![self.beat()],
            Some(11) => {
                if let Some(heart) = &mut self.heart {
                    heart.answered = true;
                }
                Vec::new()
            }
            Some(7) => {
                // Discord asks for a new connection now and then. The session goes on.
                self.heart = None;
                self.state = State::Waiting(now);
                Vec::new()
            }
            Some(9) => {
                if body != &Value::Bool(true) {
                    self.session = None;
                    self.seq = None;
                }
                self.heart = None;
                self.problem = Some("Discord ended the session".into());
                self.state = State::Waiting(now + 1000 + 4 * jitter);
                Vec::new()
            }
            Some(0) => self.event(payload),
            _ => Vec::new(),
        }
    }

    fn event(&mut self, mut payload: Value) -> Vec<Step> {
        self.seq = payload["s"].as_u64().or(self.seq);
        let name = payload["t"].as_str().unwrap_or_default().to_owned();
        let data = payload["d"].take();
        let mut steps = Vec::new();
        if name == "READY" || name == "RESUMED" {
            if name == "READY" {
                let text = |key: &str| data[key].as_str().map(str::to_owned);
                let url = text("resume_gateway_url").filter(|url| trusted(url)).map(|url| address(&url)).or_else(|| self.url.clone());
                self.session = text("session_id").zip(url).map(|(id, url)| Session { id, url });
            }
            self.state = State::Live;
            self.failures = 0;
            self.problem = None;
            steps.push(Step::Settled { resumed: name == "RESUMED" });
        }
        steps.push(Step::Event { name, data });
        steps
    }

    fn start(&mut self, now: i64) -> Step {
        if let (Some(session), Some(seq)) = (&self.session, self.seq) {
            let resume = Resume::new(seq, session.id.clone(), self.token.clone());
            return Step::Send(etf::encode(&json!(resume)));
        }
        self.next_identify = now + 5500;
        let library = "calcite-discord-bridge";
        let identify = Identify::new(IdentifyInfo {
            capabilities: Capabilities::empty(),
            compress: false,
            // Messages and their text. Without the guilds intent, large servers send no member or
            // channel lists, so nothing big is ever read on the server's tick.
            intents: Intents::GUILD_MESSAGES | Intents::MESSAGE_CONTENT,
            large_threshold: 50,
            presence: self.presence.clone(),
            properties: IdentifyProperties::new(library, library, "calcite"),
            shard: None,
            token: self.token.clone(),
        });
        Step::Send(etf::encode(&json!(identify)))
    }

    fn beat(&self) -> Step {
        self.send(OpCode::Heartbeat, json!(self.seq))
    }

    fn send(&self, op: OpCode, data: Value) -> Step {
        Step::Send(etf::encode(&json!({"op": op as u8, "d": data})))
    }
}

/// A gateway URL with the version and the encoding the bridge speaks.
fn address(url: &str) -> String {
    let base = url.split('?').next().unwrap_or_default().trim_end_matches('/');
    format!("{base}/{QUERY}")
}

#[cfg(test)]
mod tests {
    use super::*;

    const URL: &str = "wss://gateway.example";

    fn frame(payload: Value) -> Vec<u8> {
        etf::encode(&payload)
    }

    fn sent(steps: &[Step]) -> Value {
        steps.iter().find_map(|step| if let Step::Send(data) = step { etf::decode(data) } else { None }).expect("nothing was sent")
    }

    /// A gateway that has found its address, connected and got a session.
    fn live() -> Gateway {
        let mut gateway = Gateway::new("secret".into());
        assert!(matches!(gateway.tick(0, 0)[..], [Step::Find]));
        gateway.found(0, 0, Ok((URL.into(), 0)));
        let steps = gateway.tick(0, 0);
        assert!(matches!(&steps[..], [Step::Connect(url)] if url == "wss://gateway.example/?v=10&encoding=etf"));
        let steps = gateway.message(0, 500, &frame(json!({"op": 10, "d": {"heartbeat_interval": 40_000}})));
        let identify = sent(&steps);
        assert_eq!((&identify["op"], &identify["d"]["token"], &identify["d"]["intents"]), (&json!(2), &json!("secret"), &json!(33_280)));
        gateway.message(0, 0, &frame(json!({"op": 0, "s": 1, "t": "READY", "d": {"session_id": "abc", "resume_gateway_url": "wss://resume.example"}})));
        assert_eq!(gateway.state, State::Live);
        gateway
    }

    /// The first connection made from `now` on, looking every tick.
    fn next_connect(gateway: &mut Gateway, mut now: i64) -> (i64, String) {
        for _ in 0..10_000 {
            for step in gateway.tick(now, 500) {
                match step {
                    Step::Connect(url) => return (now, url),
                    Step::Find => gateway.found(now, 500, Ok((URL.into(), 0))),
                    _ => {}
                }
            }
            now += 50;
        }
        panic!("it never connected");
    }

    #[test]
    fn heartbeats_carry_the_sequence_and_a_missed_answer_resumes() {
        let mut gateway = live();
        assert!(gateway.tick(19_999, 0).is_empty());
        assert_eq!(sent(&gateway.tick(20_000, 0)), json!({"op": 1, "d": 1}));
        gateway.message(20_100, 0, &frame(json!({"op": 11})));
        assert_eq!(sent(&gateway.tick(60_000, 0)), json!({"op": 1, "d": 1}));
        // No answer to that one.
        gateway.tick(100_000, 0);
        let (_, url) = next_connect(&mut gateway, 100_000);
        assert!(url.starts_with("wss://resume.example/"));
        let steps = gateway.message(101_000, 0, &frame(json!({"op": 10, "d": {"heartbeat_interval": 40_000}})));
        assert_eq!(sent(&steps), json!({"op": 6, "d": {"token": "secret", "session_id": "abc", "seq": 1}}));
        let steps = gateway.message(101_100, 0, &frame(json!({"op": 0, "s": 2, "t": "RESUMED", "d": {}})));
        assert!(matches!(steps[0], Step::Settled { resumed: true }));
    }

    #[test]
    fn discord_can_ask_for_a_heartbeat_and_a_reconnect() {
        let mut gateway = live();
        assert_eq!(sent(&gateway.message(10, 0, &frame(json!({"op": 1, "d": null})))), json!({"op": 1, "d": 1}));
        gateway.message(20, 0, &frame(json!({"op": 7, "d": null})));
        assert_eq!(next_connect(&mut gateway, 20), (20, "wss://resume.example/?v=10&encoding=etf".into()));
    }

    #[test]
    fn an_invalid_session_starts_a_new_one() {
        let mut gateway = live();
        gateway.message(10_000, 500, &frame(json!({"op": 9, "d": false})));
        let (at, url) = next_connect(&mut gateway, 10_000);
        assert!((11_000..=15_100).contains(&at) && url.starts_with(URL), "{at} {url}");
        assert_eq!(sent(&gateway.message(at, 0, &frame(json!({"op": 10, "d": {"heartbeat_interval": 40_000}}))))["op"], 2);
        let mut gateway = live();
        gateway.message(10_000, 500, &frame(json!({"op": 9, "d": true})));
        assert!(next_connect(&mut gateway, 10_000).1.starts_with("wss://resume.example"));
    }

    #[test]
    fn close_codes_decide_what_comes_next() {
        for (error, resumes) in [("closed: 1006", true), ("closed: 4000 oops", true), ("timed out", true), ("closed: 1000 bye", false), ("closed: 4009", false)] {
            let mut gateway = live();
            gateway.closed(10_000, 0, error);
            assert_eq!(next_connect(&mut gateway, 10_000).1.contains("resume"), resumes, "{error}");
        }
        for (error, word) in [("closed: 4004 Authentication failed.", "token"), ("closed: 4014 Disallowed intent(s).", "Message Content")] {
            let mut gateway = live();
            gateway.closed(10_000, 0, error);
            assert_eq!(gateway.state, State::Refused);
            assert!(gateway.problem.as_ref().unwrap().contains(word));
            assert!((0..1000).all(|n| gateway.tick(10_000 + n * 1000, 0).is_empty()));
        }
    }

    #[test]
    fn it_backs_off_while_discord_is_down() {
        let mut gateway = live();
        let (mut now, mut waits) = (10_000, Vec::new());
        for _ in 0..12 {
            gateway.closed(now, 500, "refused");
            let (at, _) = next_connect(&mut gateway, now);
            waits.push(at - now);
            now = at;
        }
        assert!(waits[0] <= 550 && waits[1] >= 4000, "{waits:?}");
        assert!(waits.iter().all(|&wait| wait <= 160_000) && *waits.last().unwrap() >= 120_000, "{waits:?}");
    }

    #[test]
    fn new_sessions_are_spaced_and_silence_ends() {
        let mut gateway = Gateway::new("secret".into());
        gateway.tick(0, 0);
        gateway.found(0, 0, Ok((URL.into(), 60_000)));
        assert!(next_connect(&mut gateway, 0).0 >= 60_000);
        assert_eq!(gateway.state, State::Opening(60_000));
        gateway.tick(90_001, 0);
        assert!(matches!(gateway.state, State::Waiting(_)));
    }

    #[test]
    fn the_token_is_not_sent_in_the_clear() {
        let mut gateway = Gateway::new("secret".into());
        gateway.tick(0, 0);
        gateway.found(0, 0, Ok(("ws://gateway.example".into(), 0)));
        assert_eq!(gateway.state, State::Refused);
    }
}
