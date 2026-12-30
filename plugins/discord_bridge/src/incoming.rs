//! A Discord message, as the parts of a line of chat.

use std::{
    cell::{Cell, RefCell},
    collections::HashMap,
};

use serde::Deserialize;
use serde_json::{Value, json};
use twilight_model::{
    channel::{Attachment, Message, message::{MessageType, sticker::MessageSticker}},
    id::{Id, marker::{RoleMarker, UserMarker}},
};

use calcite_nbt::Tag;

use crate::{
    markdown::{Names, Span, Style, render},
    text::{cut, is_visible, printable},
};

/// The parts of a role the bridge shows. Discord sends far more.
#[derive(Clone, Debug, Deserialize)]
pub struct Role {
    pub id: Id<RoleMarker>,
    pub name: String,
    #[serde(default)]
    pub color: u32,
    #[serde(default)]
    pub position: i64,
}

/// What the bridge knows of a Discord server.
#[derive(Default)]
pub struct Guild {
    pub roles: HashMap<u64, Role>,
    /// The channels that were asked for, and none for one that has no name to give.
    pub channels: HashMap<u64, Option<String>>,
    /// When its roles were last asked for.
    pub asked_at: Option<i64>,
}

pub struct Limits {
    pub length: usize,
    pub lines: usize,
    pub role_colors: bool,
}

/// The values a template can use.
pub struct Shown {
    pub name: Tag,
    pub username: String,
    pub role: String,
    pub message: Vec<Tag>,
    /// Whether it named a role that `Guild` doesn't have, or its author has one.
    pub unknown_role: bool,
    /// The channels it named that `Guild` doesn't have.
    pub unknown_channels: Vec<u64>,
}

struct Lookup<'a> {
    guild: &'a Guild,
    users: HashMap<u64, String>,
    unknown_role: Cell<bool>,
    unknown_channels: RefCell<Vec<u64>>,
}

impl Names for Lookup<'_> {
    fn user(&self, id: u64) -> Option<String> {
        self.users.get(&id).cloned()
    }

    fn role(&self, id: u64) -> Option<(String, Option<u32>)> {
        let role = self.guild.roles.get(&id);
        self.unknown_role.set(self.unknown_role.get() || role.is_none());
        role.map(|role| (role.name.clone(), (role.color != 0).then_some(role.color)))
    }

    fn channel(&self, id: u64) -> Option<String> {
        self.guild.channels.get(&id).cloned().unwrap_or_else(|| {
            self.unknown_channels.borrow_mut().push(id);
            None
        })
    }
}

/// A message from its JSON. The library wants more of a mention than Discord always sends, so those
/// are read apart, and a message with something else it doesn't know is read without its extras.
pub fn read(raw: &Value) -> Option<Message> {
    let mut message = raw.clone();
    message["mentions"] = json!([]);
    if let Some(original) = message["referenced_message"].as_object_mut() {
        original.insert("mentions".into(), json!([]));
    }
    if let Ok(message) = serde_json::from_value(message.clone()) {
        return Some(message);
    }
    let basics = ["id", "channel_id", "guild_id", "author", "content", "timestamp", "edited_timestamp", "type", "tts", "pinned", "mention_everyone", "mentions", "mention_roles", "attachments"];
    message.as_object_mut()?.retain(|name, _| basics.contains(&name.as_str()));
    message["embeds"] = json!([]);
    serde_json::from_value(message).ok()
}

/// Whether it's something a person said, not a notice such as a pin or a boost.
pub fn is_said(message: &Message) -> bool {
    matches!(message.kind, MessageType::Regular | MessageType::Reply)
}

/// Whether Discord left everything out of the message, as it does for a bot that may not read them.
pub fn is_blank(message: &Message) -> bool {
    message.content.is_empty()
        && message.attachments.is_empty()
        && message.embeds.is_empty()
        && message.sticker_items.is_empty()
        && message.components.is_empty()
        && message.message_snapshots.is_empty()
        && message.poll.is_none()
}

/// The name people see: the nickname on this server, else the display name, else the username.
fn display(nick: Option<&str>, global: Option<&str>, name: &str, id: Id<UserMarker>) -> String {
    let named = |name: &str| Some(cut(printable(name).trim(), 32)).filter(|name| is_visible(name));
    [nick, global, Some(name)].into_iter().flatten().find_map(named).unwrap_or_else(|| id.to_string())
}

/// The names of the users a message mentions, from its JSON, as the library drops display names.
fn mentioned(raw: &Value) -> HashMap<u64, String> {
    let users = raw["mentions"].as_array().into_iter().flatten();
    users
        .filter_map(|user| {
            let id: Id<UserMarker> = serde_json::from_value(user["id"].clone()).ok()?;
            let text = |value: &Value| value.as_str().map(str::to_owned);
            Some((id.get(), display(text(&user["member"]["nick"]).as_deref(), text(&user["global_name"]).as_deref(), user["username"].as_str()?, id)))
        })
        .collect()
}

fn author(message: &Message) -> String {
    let nick = message.member.as_ref().and_then(|member| member.nick.as_deref());
    display(nick, message.author.global_name.as_deref(), &message.author.name, message.author.id)
}

pub fn show(message: &Message, raw: &Value, guild: &Guild, limits: &Limits) -> Shown {
    let names = Lookup { guild, users: mentioned(raw), unknown_role: false.into(), unknown_channels: RefCell::default() };
    let mut spans = Vec::new();
    if let Some(original) = &message.referenced_message {
        // A quote is short, so there's no need to read the whole message for it.
        let (start, rest) = original.content.split_at(original.content.char_indices().nth(400).map_or(original.content.len(), |(at, _)| at));
        let (quote, more) = render(start, &names, 100, 1);
        let more = more || !rest.is_empty();
        let quote: String = quote.into_iter().map(|span| span.text).collect();
        let hover = format!("{}{}", if quote.is_empty() { "(no text)" } else { &quote }, if more { "…" } else { "" });
        spans.push(Span::new(format!("(to {}) ", author(original)), Style { hover: Some(hover), ..Span::gray("").style }));
    }
    let mut cut_short = body(&mut spans, &message.content, &message.attachments, &message.sticker_items, &names, limits);
    for snapshot in &message.message_snapshots {
        let forwarded = &snapshot.message;
        spans.push(Span::gray("(forwarded) "));
        cut_short |= body(&mut spans, &forwarded.content, &forwarded.attachments, &forwarded.sticker_items, &names, limits);
    }
    if let Some(question) = message.poll.as_ref().and_then(|poll| poll.question.text.as_deref()) {
        spans.push(Span::gray(format!("[poll: {}]", cut(&printable(question), 100))));
    }
    // A bot's message may be only an embed.
    if message.content.is_empty() && message.author.bot {
        for text in message.embeds.iter().filter_map(|embed| embed.title.as_deref().or(embed.description.as_deref())).take(3) {
            let (shown, more) = render(text, &names, limits.length / 2, 2);
            spans.extend(shown);
            spans.push(Span::gray(" "));
            cut_short |= more;
        }
    }
    let url = format!("https://discord.com/channels/{}/{}/{}", message.guild_id.map_or("@me".into(), |id| id.to_string()), message.channel_id, message.id);
    if cut_short {
        spans.push(Span::gray("… "));
        spans.push(Span::link("[more]", &url, Some("Open the message in Discord".into())));
    } else if spans.iter().all(|span| span.text.trim().is_empty()) {
        spans.push(Span::link("[message]", &url, Some("Open the message in Discord".into())));
    }

    let roles = message.member.as_ref().map(|member| &member.roles[..]).unwrap_or_default();
    let had = roles.len();
    let mut roles: Vec<&Role> = roles.iter().filter_map(|id| guild.roles.get(&id.get())).collect();
    let unknown_role = names.unknown_role.get() || roles.len() < had;
    roles.sort_by_key(|role| (std::cmp::Reverse(role.position), role.id));
    let color = roles.iter().map(|role| role.color).find(|&color| color != 0).filter(|_| limits.role_colors);
    let username = printable(&message.author.name);
    let name = Span::new(author(message), Style { color, hover: Some(format!("@{username} on Discord")), ..Style::default() });
    Shown {
        name: name.component(),
        username,
        role: roles.first().map(|role| printable(&role.name)).unwrap_or_default(),
        message: spans.iter().map(Span::component).collect(),
        unknown_role,
        unknown_channels: names.unknown_channels.into_inner(),
    }
}

/// Adds a message's text and what's attached to it, and says whether it was cut short.
fn body(spans: &mut Vec<Span>, content: &str, attachments: &[Attachment], stickers: &[MessageSticker], names: &Lookup, limits: &Limits) -> bool {
    let (text, cut_short) = render(content, names, limits.length, limits.lines);
    spans.extend(text);
    let mut add = |span: Span| {
        if spans.last().is_some_and(|last| !last.text.ends_with(' ')) {
            spans.push(Span::gray(" "));
        }
        spans.push(span);
    };
    for file in attachments {
        let size = match file.size {
            0..1024 => format!("{} B", file.size),
            1024..1_048_576 => format!("{} KB", file.size / 1024),
            _ => format!("{:.1} MB", file.size as f64 / 1_048_576.0),
        };
        let about = file.description.as_deref().map(|text| format!("\n{}", cut(&printable(text), 200))).unwrap_or_default();
        let name = cut(&printable(&file.filename), 60);
        add(Span::link(format!("[{name}]"), &file.url, Some(format!("{name}, {size}{about}"))));
    }
    for sticker in stickers {
        add(Span::gray(format!("[sticker: {}]", printable(&sticker.name))));
    }
    cut_short
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::template::plain;

    fn guild() -> Guild {
        let role = |id, name: &str, color, position| (id, Role { id: Id::new(id), name: name.into(), color, position });
        Guild { roles: HashMap::from([role(20, "Mods", 0xFF0000, 5), role(21, "Everyone's friend", 0, 9)]), channels: HashMap::from([(30, Some("general".into()))]), asked_at: None }
    }

    /// A message as the gateway sends it, with `more` in place of what it has.
    fn message(more: Value) -> Value {
        let mut message = json!({
            "id": "100", "channel_id": "30", "guild_id": "40", "type": 0, "content": "", "tts": false, "pinned": false,
            "author": {"id": 50, "username": "ann_1", "global_name": "Ann", "discriminator": "0", "avatar": null},
            "member": {"roles": ["20", "21"], "nick": null, "joined_at": "2024-01-01T00:00:00+00:00", "deaf": false, "mute": false, "flags": 0},
            "timestamp": "2026-12-26T03:00:00.000000+00:00", "edited_timestamp": null, "mention_everyone": false,
            "mentions": [], "mention_roles": [], "attachments": [], "embeds": [], "components": []
        });
        for (key, value) in more.as_object().unwrap() {
            message[key] = value.clone();
        }
        message
    }

    fn shown(more: Value) -> Shown {
        let raw = message(more);
        let parsed = read(&raw).unwrap();
        show(&parsed, &raw, &guild(), &Limits { length: 100, lines: 3, role_colors: true })
    }

    fn text(shown: &Shown) -> String {
        shown.message.iter().map(plain).collect()
    }

    #[test]
    fn the_sender_is_named_and_coloured() {
        let found = shown(json!({"content": "hi"}));
        assert_eq!((plain(&found.name), found.name.text("color"), text(&found)), ("Ann".into(), Some("#FF0000"), "hi".into()));
        assert_eq!((found.username.as_str(), found.role.as_str()), ("ann_1", "Everyone's friend"));
        let member = json!({"roles": [], "nick": "§kAnn\nBee", "joined_at": null, "deaf": false, "mute": false, "flags": 0});
        assert_eq!(plain(&shown(json!({"member": member})).name), "kAnn Bee");
        let author = json!({"id": "50", "username": "\u{202e}", "global_name": "\u{3164}\u{200d}", "discriminator": "0", "avatar": null});
        assert_eq!(plain(&shown(json!({"author": author})).name), "50");
    }

    #[test]
    fn mentions_use_display_names() {
        let found = shown(json!({"content": "<@51> <@&20> <#30>", "mentions": [{"id": "51", "username": "bob", "global_name": "Bob", "discriminator": "0", "avatar": null, "member": {"nick": "Bobby"}}]}));
        assert_eq!((text(&found), found.unknown_role, &found.unknown_channels[..]), ("@Bobby @Mods #general".into(), false, &[][..]));
        assert_eq!(shown(json!({"content": "<#31>"})).unknown_channels, [31]);
        assert!(shown(json!({"content": "<@&31>"})).unknown_role);
    }

    #[test]
    fn a_role_of_the_author_that_is_not_known_is_noticed() {
        let member = |roles: Value| json!({"member": {"roles": roles, "nick": null, "joined_at": null, "deaf": false, "mute": false, "flags": 0}});
        assert!(!shown(member(json!([]))).unknown_role && !shown(member(json!(["20"]))).unknown_role);
        let found = shown(member(json!(["20", "22"])));
        assert_eq!((found.unknown_role, found.role.as_str()), (true, "Mods"));
    }

    #[test]
    fn a_message_with_unknown_parts_is_still_read() {
        assert_eq!(text(&shown(json!({"content": "hi", "embeds": "new", "referenced_message": 5}))), "hi");
        assert!(read(&json!({})).is_none());
    }

    #[test]
    fn replies_and_attachments_are_shown() {
        let original = message(json!({"content": "the **first** message"}));
        let file = |name: &str| json!({"id": "1", "filename": name, "size": 2_500_000, "url": "https://cdn.example/a b.png?x=1", "proxy_url": ""});
        let found = shown(json!({"type": 19, "content": "yes", "referenced_message": original, "attachments": [file("cat.png"), file("dog.png")], "sticker_items": [{"id": "1", "name": "Wave", "format_type": 1}]}));
        assert_eq!(text(&found), "(to Ann) yes [cat.png] [dog.png] [sticker: Wave]");
        let hover = |at: usize| found.message[at].get("hover_event").and_then(|event| event.get("value")).map(plain).unwrap();
        assert_eq!((hover(0), hover(3)), ("the first message".into(), "cat.png, 2.4 MB".into()));
        assert_eq!(found.message[3].get("click_event").unwrap().text("url"), Some("https://cdn.example/a%20b.png?x=1"));
    }

    #[test]
    fn long_and_empty_messages_link_to_discord() {
        let found = shown(json!({"content": "x".repeat(150)}));
        assert!(text(&found).ends_with("x… [more]"));
        assert_eq!(found.message.last().unwrap().get("click_event").unwrap().text("url"), Some("https://discord.com/channels/40/30/100"));
        assert_eq!(text(&shown(json!({}))), "[message]");
    }

    #[test]
    fn forwards_and_polls_are_shown() {
        let inner = json!({"type": 0, "content": "news", "mentions": [], "mention_roles": [], "attachments": [], "embeds": [], "timestamp": "2026-12-26T03:00:00+00:00", "edited_timestamp": null, "flags": 0, "components": []});
        assert_eq!(text(&shown(json!({"message_snapshots": [{"message": inner}]}))), "(forwarded) news");
        let poll = json!({"question": {"text": "Tea?"}, "answers": [], "expiry": null, "allow_multiselect": false, "layout_type": 1});
        assert_eq!(text(&shown(json!({"poll": poll}))), "[poll: Tea?]");
    }

    #[test]
    fn only_what_people_say_is_relayed() {
        let parsed = |more| read(&message(more)).unwrap();
        assert!(is_said(&parsed(json!({}))) && is_said(&parsed(json!({"type": 19}))));
        assert!(!is_said(&parsed(json!({"type": 7}))) && !is_said(&parsed(json!({"type": 20}))));
        assert!(is_blank(&parsed(json!({}))) && !is_blank(&parsed(json!({"content": "x"}))));
    }
}
