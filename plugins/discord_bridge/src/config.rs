//! The settings in `config.toml`. Every key has its default here, and `assets/config.toml` writes
//! the same ones with comments.

use serde::Deserialize;
use twilight_model::id::{
    Id,
    marker::{ChannelMarker, RoleMarker, WebhookMarker},
};

pub const DEFAULT: &str = include_str!("../assets/config.toml");

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Config {
    pub token: String,
    pub channels: Vec<Channel>,
    pub to_discord: ToDiscord,
    pub to_minecraft: ToMinecraft,
    pub events: Events,
    pub bot: Bot,
    pub whitelist: Whitelist,
    pub console: Console,
    pub advanced: Advanced,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct Channel {
    pub id: String,
    pub from_discord: bool,
    pub chat: bool,
    pub events: bool,
    pub webhook_url: String,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct ToDiscord {
    pub username: String,
    pub avatar_url: String,
    pub server_name: String,
    pub server_avatar_url: String,
    pub markdown: bool,
    pub partial_chat: bool,
    pub ping_everyone: bool,
    pub ping_roles: bool,
    pub ping_users: bool,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct ToMinecraft {
    pub format: String,
    pub role_colors: bool,
    pub edits: bool,
    pub edit_format: String,
    pub bots: bool,
    pub max_length: usize,
    pub max_lines: usize,
    pub max_per_second: u32,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct Events {
    pub join: String,
    pub leave: String,
    pub death: String,
    pub advancement: String,
    pub start: String,
    pub stop: String,
    pub cards: bool,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct Bot {
    pub presence: String,
    pub topic: String,
    pub topic_offline: String,
    pub players_command: String,
    pub players_public: bool,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Whitelist {
    pub enabled: bool,
    pub bedrock: bool,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct Console {
    pub enabled: bool,
    pub roles: Vec<Id<RoleMarker>>,
    pub commands: Vec<String>,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct Advanced {
    pub api_url: String,
    pub profiles_url: String,
}

impl Default for Channel {
    fn default() -> Self {
        Channel { id: String::new(), from_discord: true, chat: true, events: true, webhook_url: String::new() }
    }
}

impl Default for ToDiscord {
    fn default() -> Self {
        ToDiscord {
            username: "{name}".into(),
            avatar_url: "https://mc-heads.net/avatar/{skin}/128".into(),
            server_name: "Minecraft".into(),
            server_avatar_url: String::new(),
            markdown: false,
            partial_chat: false,
            ping_everyone: false,
            ping_roles: false,
            ping_users: false,
        }
    }
}

impl Default for ToMinecraft {
    fn default() -> Self {
        ToMinecraft {
            format: "<#5865f2>Discord</#5865f2> <gray>|</gray> {name}<gray>:</gray> {message}".into(),
            role_colors: true,
            edits: true,
            edit_format: "<#5865f2>Discord</#5865f2> <gray>|</gray> {name} <gray>edited:</gray> {message}".into(),
            bots: false,
            max_length: 500,
            max_lines: 6,
            max_per_second: 10,
        }
    }
}

impl Default for Events {
    fn default() -> Self {
        Events {
            join: "{player} joined the game".into(),
            leave: "{player} left the game".into(),
            death: "{death}".into(),
            advancement: "{advancement}".into(),
            start: "The server has started".into(),
            stop: "The server has stopped".into(),
            cards: true,
        }
    }
}

impl Default for Bot {
    fn default() -> Self {
        Bot {
            presence: "{online}/{max} players".into(),
            topic: String::new(),
            topic_offline: String::new(),
            players_command: "players".into(),
            players_public: false,
        }
    }
}

impl Default for Console {
    fn default() -> Self {
        Console { enabled: false, roles: Vec::new(), commands: vec!["list".into(), "say".into()] }
    }
}

impl Default for Advanced {
    fn default() -> Self {
        Advanced { api_url: "https://discord.com/api/v10".into(), profiles_url: "https://api.mojang.com/users/profiles/minecraft".into() }
    }
}

/// A webhook to send through, by its ID and its secret token.
#[derive(Clone, Debug, PartialEq)]
pub struct Webhook {
    pub id: Id<WebhookMarker>,
    pub token: String,
}

impl Channel {
    /// The channel's ID, once `Config::read` has checked it.
    pub fn id(&self) -> Option<Id<ChannelMarker>> {
        self.id.trim().parse().ok()
    }

    pub fn webhook(&self) -> Option<Webhook> {
        let path = self.webhook_url.trim().split(['?', '#']).next()?;
        let (_, tail) = path.split_once("/webhooks/")?;
        let (id, token) = tail.trim_end_matches('/').split_once('/')?;
        let safe = !token.is_empty() && token.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_');
        safe.then_some(Webhook { id: id.parse().ok()?, token: token.into() })
    }
}

/// Whether the bot's token may be sent to `url`: over TLS, or to this machine.
pub fn trusted(url: &str) -> bool {
    let (local, rest) = match url.split_once("://") {
        Some(("https" | "wss", rest)) => (false, rest),
        Some(("http" | "ws", rest)) => (true, rest),
        _ => return false,
    };
    let host = rest.split(['/', '?', '#']).next().unwrap_or_default();
    !host.is_empty() && !host.contains('@') && (!local || matches!(host.split(':').next(), Some("127.0.0.1" | "localhost")))
}

impl Config {
    /// Reads the settings, with the token from `token_file` when the config has none, or says what's
    /// wrong with them. The reason never quotes the file, which holds secrets.
    pub fn read(text: &str, token_file: Option<&str>) -> Result<Config, String> {
        let mut config: Config = toml::from_str(text).map_err(|error| {
            let line = error.span().map_or(0, |span| text[..span.start.min(text.len())].matches('\n').count() + 1);
            // The first line of the message is what was expected. The rest shows the line itself.
            let quoted = error.message().contains(['"', '`']);
            let why = if quoted { "a value has the wrong form" } else { error.message().lines().next().unwrap_or("it isn't TOML") };
            format!("config.toml, line {line}: {why}")
        })?;
        if config.token.trim().is_empty() {
            config.token = token_file.unwrap_or_default().into();
        }
        let token = config.token.trim();
        config.token = token.strip_prefix("Bot ").unwrap_or(token).trim().into();
        for url in [&mut config.advanced.api_url, &mut config.advanced.profiles_url] {
            url.truncate(url.trim_end_matches('/').len());
        }
        config.check().map(|()| config)
    }

    fn check(&self) -> Result<(), String> {
        if !self.token.bytes().all(|b| b.is_ascii_graphic()) {
            return Err("the token has a space or a character no token has".into());
        }
        if !trusted(&self.advanced.api_url) {
            return Err("advanced.api_url must start with https://".into());
        }
        // Whoever answers here decides which names may be added.
        if !trusted(&self.advanced.profiles_url) {
            return Err("advanced.profiles_url must start with https://".into());
        }
        for (at, channel) in self.channels.iter().enumerate() {
            let place = format!("channel {} in config.toml", at + 1);
            let id = channel.id().ok_or_else(|| format!("{place} needs an `id`, in quotes"))?;
            if !channel.webhook_url.trim().is_empty() && channel.webhook().is_none() {
                return Err(format!("{place} has a `webhook_url` that isn't a webhook's address"));
            }
            if self.channels[..at].iter().any(|other| other.id() == Some(id)) {
                return Err(format!("{place} has the same `id` as another"));
            }
        }
        for name in [&self.bot.players_command].into_iter().filter(|name| !name.is_empty()) {
            twilight_validate::command::chat_input_name(name).map_err(|_| "bot.players_command must be 1 to 32 lowercase letters, digits, - or _")?;
            if name == "console" || (self.whitelist.enabled && name == "whitelist") {
                return Err(format!("bot.players_command can't be `{name}`"));
            }
        }
        Ok(())
    }

    /// What the plugin would have to hide if it showed up in a log line.
    pub fn secrets(&self) -> impl Iterator<Item = String> {
        let hooks = self.channels.iter().filter_map(Channel::webhook).map(|hook| hook.token);
        std::iter::once(self.token.clone()).chain(hooks).filter(|secret| secret.len() > 4)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_default_file_says_what_the_code_does() {
        assert_eq!(Config::read(DEFAULT, None).unwrap(), Config::default());
    }

    #[test]
    fn channels_and_webhooks_are_read() {
        let text = "[[channels]]\nid = \"123\"\nchat = false\nwebhook_url = \"https://discord.com/api/webhooks/9/ab-C_1?wait=true\"";
        let config = Config::read(text, Some("Bot secret-token\n")).unwrap();
        assert_eq!(config.token, "secret-token");
        assert!(!config.channels[0].chat && config.channels[0].events);
        assert_eq!(config.channels[0].webhook(), Some(Webhook { id: Id::new(9), token: "ab-C_1".into() }));
        assert_eq!(config.secrets().collect::<Vec<_>>(), ["secret-token", "ab-C_1"]);
    }

    #[test]
    fn existing_player_list_commands_still_work_when_whitelisting_is_off() {
        assert!(Config::read("[bot]\nplayers_command = \"whitelist\"", None).is_ok());
    }

    #[test]
    fn mistakes_are_explained_without_quoting_the_file() {
        for (text, want) in [
            ("token = \"hunter2secret", "line 1"),
            ("a = 1\ntoken = 5", "line 2"),
            ("[[channels]]\nchat = true", "needs an `id`"),
            ("[[channels]]\nid = \"general\"", "needs an `id`"),
            ("[[channels]]\nid = \"1\"\n[[channels]]\nid = \"1\"", "same `id`"),
            ("[[channels]]\nid = \"1\"\nwebhook_url = \"https://example.org/hunter2secret\"", "webhook's address"),
            ("[advanced]\napi_url = \"http://example.org\"", "https://"),
            ("[advanced]\nprofiles_url = \"http://example.org\"", "https://"),
            ("[bot]\nplayers_command = \"Who Is On\"", "players_command"),
            ("[bot]\nplayers_command = \"whitelist\"\n[whitelist]\nenabled = true", "can't be `whitelist`"),
            ("token = \"hunter2 secret\"", "space"),
            ("[to_minecraft]\nmax_length = \"hunter2secret\"", "line 2"),
        ] {
            let error = Config::read(text, None).unwrap_err();
            assert!(error.contains(want), "{text}: {error}");
            assert!(!error.contains("hunter2"), "{error}");
        }
    }

    #[test]
    fn the_token_goes_only_over_tls_or_to_this_machine() {
        for url in ["https://discord.com/api", "wss://gateway.discord.gg", "http://127.0.0.1:25840/api", "ws://localhost:1"] {
            assert!(trusted(url), "{url}");
        }
        for url in ["http://discord.com", "ws://10.0.0.1", "http://127.0.0.1.example.org", "http://localhost@example.org", "ftp://x", ""] {
            assert!(!trusted(url), "{url}");
        }
    }
}
