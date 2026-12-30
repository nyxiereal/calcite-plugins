//! What waits to be sent to one Discord channel, and how it's packed into messages.
//!
//! A webhook takes about 5 messages every 2 seconds. Each player's consecutive lines share a
//! message, and once `CROWD` lines wait, everyone's do, so a busy chat arrives late and plainer, but
//! arrives. Past `MAX_LINES` the oldest lines are dropped, and Discord is told how many.

use std::collections::VecDeque;

use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use twilight_model::channel::message::{AllowedMentions, MentionType};

use crate::text::{MAX_MESSAGE, cut, escape, len, split};

const MAX_LINES: usize = 500;
/// How many lines may wait before players share messages.
const CROWD: usize = 20;
const MAX_CARDS: usize = 10;
/// The longest text of a card's top line.
const MAX_CARD: usize = 256;

/// The name and picture a message is sent with.
#[derive(Clone, Debug, Default, Deserialize, PartialEq, Serialize)]
pub struct Sender {
    pub name: String,
    pub avatar: Option<String>,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
pub enum Line {
    /// Something a player said, already escaped.
    Chat { sender: Sender, player: String, text: String },
    /// Something that happened, as plain text.
    Event { text: String, icon: Option<String>, color: u32 },
}

/// What a message is, which says how to make it plainer.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Form {
    /// One player's lines, where only the webhook's name says who it is.
    Player,
    /// Lines that say themselves who they're from.
    Server,
    /// As plain as it gets.
    Simple,
}

/// How messages are made from lines.
pub struct Format<'a> {
    pub server: &'a Sender,
    /// Whether they go through a webhook, which can take a player's name and face.
    pub webhook: bool,
    pub cards: bool,
    pub mentions: &'a AllowedMentions,
}

#[derive(Default)]
pub struct Outbox {
    lines: VecDeque<Line>,
    /// How many lines were dropped since Discord was last told.
    missed: usize,
    /// How many were dropped in all.
    pub dropped: usize,
}

impl Outbox {
    pub fn push(&mut self, line: Line) {
        match line {
            Line::Chat { sender, player, text } => {
                let pieces = split(&text, MAX_MESSAGE);
                self.lines.extend(pieces.into_iter().map(|text| Line::Chat { sender: sender.clone(), player: player.clone(), text }));
            }
            event => self.lines.push_back(event),
        }
        while self.lines.len() > MAX_LINES {
            self.lines.pop_front();
            self.missed += 1;
            self.dropped += 1;
        }
    }

    pub fn len(&self) -> usize {
        self.lines.len()
    }

    pub fn is_empty(&self) -> bool {
        self.lines.is_empty()
    }

    /// Every line, to keep them over a reload.
    pub fn lines(&self) -> Vec<Line> {
        self.lines.iter().cloned().collect()
    }

    /// The next message's body, or none when nothing waits.
    pub fn next(&mut self, format: &Format) -> Option<(Value, Form)> {
        if self.missed > 0 {
            let text = format!("{} messages from the game were dropped, as Discord couldn't take them in time", self.missed);
            self.missed = 0;
            self.lines.push_front(Line::Event { text, icon: None, color: 0xF0B232 });
        }
        let crowded = self.lines.len() > CROWD;
        match self.lines.front()? {
            Line::Chat { sender, .. } if format.webhook && !crowded => {
                let sender = sender.clone();
                let content = self.fill(|line| match line {
                    Line::Chat { sender: other, text, .. } if *other == sender => Some(text.clone()),
                    _ => None,
                });
                Some((message(&sender, json!({"content": content}), format), Form::Player))
            }
            Line::Event { .. } if format.cards && !crowded => Some((message(format.server, json!({"embeds": self.cards()}), format), Form::Server)),
            _ => {
                let content = self.fill(|line| Some(plain(line)));
                Some((message(format.server, json!({"content": content}), format), Form::Server))
            }
        }
    }

    /// Whether what waits fits in one message.
    pub fn fits(&self) -> bool {
        self.lines.iter().map(|line| len(&plain(line)) + 1).sum::<usize>() <= MAX_MESSAGE
    }

    /// Everything that's left in one message, for a server that's stopping. When it doesn't all fit,
    /// the newest stays.
    pub fn last(&mut self, format: &Format) -> Option<Value> {
        if self.lines.len() < 2 {
            return self.next(format).map(|(body, _)| body);
        }
        let mut lines: Vec<String> = Vec::new();
        let mut room = MAX_MESSAGE;
        while let Some(line) = self.lines.back().map(plain) {
            let size = len(&line) + 1;
            if size > room {
                break;
            }
            room -= size;
            lines.push(line);
            self.lines.pop_back();
        }
        self.dropped += self.lines.len();
        self.lines.clear();
        lines.reverse();
        Some(message(format.server, json!({"content": lines.join("\n")}), format))
    }

    /// Takes lines off the front while `text` has something for them and they fit in one message.
    fn fill(&mut self, text: impl Fn(&Line) -> Option<String>) -> String {
        let mut content = String::new();
        while let Some(more) = self.lines.front().and_then(&text) {
            if !content.is_empty() && len(&content) + 1 + len(&more) > MAX_MESSAGE {
                break;
            }
            if !content.is_empty() {
                content.push('\n');
            }
            content.push_str(&cut(&more, MAX_MESSAGE - len(&content)));
            self.lines.pop_front();
        }
        content
    }

    fn cards(&mut self) -> Vec<Value> {
        let mut cards = Vec::new();
        while cards.len() < MAX_CARDS
            && let Some(Line::Event { text, icon, color }) = self.lines.front()
        {
            cards.push(json!({"color": color, "author": {"name": cut(text, MAX_CARD), "icon_url": icon}}));
            self.lines.pop_front();
        }
        cards
    }
}

/// A line that says itself who it's from.
fn plain(line: &Line) -> String {
    match line {
        Line::Chat { player, text, .. } => format!("**{}**: {text}", escape(player, Default::default())),
        Line::Event { text, .. } => escape(text, Default::default()),
    }
}

fn message(sender: &Sender, mut body: Value, format: &Format) -> Value {
    body["allowed_mentions"] = json!(format.mentions);
    if format.webhook {
        body["username"] = sender.name.as_str().into();
        if let Some(avatar) = &sender.avatar {
            body["avatar_url"] = avatar.as_str().into();
        }
    }
    body
}

/// The mentions that may notify someone. Nothing is pinged that isn't named here.
pub fn mentions(everyone: bool, roles: bool, users: bool) -> AllowedMentions {
    let parse = [(everyone, MentionType::Everyone), (roles, MentionType::Roles), (users, MentionType::Users)];
    AllowedMentions { parse: parse.into_iter().filter(|(on, _)| *on).map(|(_, kind)| kind).collect(), replied_user: false, roles: Vec::new(), users: Vec::new() }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn chat(name: &str, text: &str) -> Line {
        Line::Chat { sender: Sender { name: name.into(), avatar: Some(format!("https://x.org/{name}")) }, player: name.into(), text: text.into() }
    }

    fn event(text: &str) -> Line {
        Line::Event { text: text.into(), icon: None, color: 1 }
    }

    fn drain(outbox: &mut Outbox, webhook: bool, cards: bool) -> Vec<Value> {
        let server = Sender { name: "Server".into(), avatar: None };
        let mentions = mentions(false, false, false);
        std::iter::from_fn(|| outbox.next(&Format { server: &server, webhook, cards, mentions: &mentions }).map(|(body, _)| body)).collect()
    }

    fn outbox(lines: Vec<Line>) -> Outbox {
        let mut outbox = Outbox::default();
        lines.into_iter().for_each(|line| outbox.push(line));
        outbox
    }

    #[test]
    fn players_speak_through_the_webhook_as_themselves() {
        let sent = drain(&mut outbox(vec![chat("Ann", "one"), chat("Ann", "two"), chat("Bob", "three"), event("Bob left")]), true, true);
        assert_eq!(sent.len(), 3);
        assert_eq!(sent[0], json!({"content": "one\ntwo", "username": "Ann", "avatar_url": "https://x.org/Ann", "allowed_mentions": {"parse": []}}));
        assert_eq!(sent[2]["embeds"], json!([{"color": 1, "author": {"name": "Bob left", "icon_url": null}}]));
        assert_eq!(sent[2]["username"], "Server");
    }

    #[test]
    fn a_bot_message_names_the_player() {
        let sent = drain(&mut outbox(vec![chat("A_n", "one"), chat("Bob", "two"), event("Bob *left*")]), false, false);
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0]["content"], "**A\\_n**: one\n**Bob**: two\nBob \\*left\\*");
        assert_eq!(sent[0].get("username"), None);
    }

    #[test]
    fn a_crowd_shares_messages_and_nothing_is_lost() {
        let lines: Vec<_> = (0..400).map(|n| chat(["Ann", "Bob"][n % 2], &format!("{n}: {}", "x".repeat(200)))).collect();
        let sent = drain(&mut outbox(lines), true, true);
        assert!(sent.len() < 70, "{}", sent.len());
        let text: String = sent.iter().map(|body| body["content"].as_str().unwrap()).inspect(|content| assert!(len(content) <= MAX_MESSAGE)).collect();
        assert!((0..400).all(|n| text.contains(&format!("{n}: x"))));
    }

    #[test]
    fn a_full_queue_drops_the_oldest_and_says_so() {
        let mut outbox = outbox((0..MAX_LINES + 7).map(|n| chat("Ann", &format!("line {n}."))).collect());
        assert_eq!((outbox.len(), outbox.dropped), (MAX_LINES, 7));
        let sent = drain(&mut outbox, true, true);
        let first = sent[0]["content"].as_str().unwrap();
        assert!(first.starts_with("7 messages from the game were dropped") && first.contains("line 7.") && !first.contains("line 6."), "{first}");
        assert_eq!(outbox.missed, 0);
        // A line that splits in two is still held to the limit.
        (0..MAX_LINES).for_each(|_| outbox.push(chat("Ann", &"x".repeat(MAX_MESSAGE + 1))));
        assert_eq!(outbox.len(), MAX_LINES);
    }

    #[test]
    fn long_lines_and_many_cards_are_split() {
        let sent = drain(&mut outbox(vec![chat("Ann", &"y".repeat(4500))]), true, true);
        assert_eq!(sent.len(), 3);
        let sent = drain(&mut outbox((0..12).map(|_| event(&"z".repeat(300))).collect()), true, true);
        assert_eq!(sent.iter().map(|body| body["embeds"].as_array().unwrap().len()).collect::<Vec<_>>(), [10, 2]);
        assert_eq!(len(sent[0]["embeds"][0]["author"]["name"].as_str().unwrap()), 256);
        // An event too long for a message of text is cut rather than refused.
        let sent = drain(&mut outbox(vec![event(&"*".repeat(1500))]), true, false);
        assert!(len(sent[0]["content"].as_str().unwrap()) <= MAX_MESSAGE);
    }

    #[test]
    fn a_stopping_server_sends_what_is_left_at_once() {
        let mut outbox = outbox((0..30).map(|n| chat("Ann", &format!("{n}: {}", "x".repeat(100)))).chain([event("Stopped")]).collect());
        let server = Sender::default();
        let mentions = mentions(false, false, false);
        let body = outbox.last(&Format { server: &server, webhook: true, cards: true, mentions: &mentions }).unwrap();
        let content = body["content"].as_str().unwrap();
        assert!(content.ends_with("x\nStopped") && content.contains("29: x") && len(content) <= MAX_MESSAGE);
        assert!(outbox.is_empty());
    }
}
