//! Shared voice settings and server add-ons.

use std::net::IpAddr;

use serde::Deserialize;

pub const DEFAULT: &str = include_str!("../assets/config.toml");

#[derive(Clone, Copy, Debug, Deserialize, PartialEq)]
pub enum Codec {
    #[serde(rename = "VOIP")]
    Voip = 0,
    #[serde(rename = "AUDIO")]
    Audio = 1,
    #[serde(rename = "RESTRICTED_LOWDELAY")]
    RestrictedLowdelay = 2,
}

#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default)]
pub struct Config {
    pub port: u16,
    pub bind_address: String,
    pub voice_host: String,
    pub max_voice_distance: f64,
    pub whisper_distance: f64,
    pub broadcast_range: f64,
    pub enable_plasmo: bool,
    pub enable_sculk: bool,
    pub sculk_threshold_db: f64,
    pub sculk_sneaking: bool,
    pub sculk_event: String,
    pub sculk_activations: Vec<String>,
    pub spectator_icon: bool,
    pub enable_broadcast: bool,
    pub enable_whisper: bool,
    pub whisper_percent: u8,
    pub enable_priority: bool,
    pub priority_distance: i16,
    pub priority_default_distance: i16,
    pub enable_groups: bool,
    pub allow_recording: bool,
    pub spectator_interaction: bool,
    pub codec: Codec,
    pub mtu_size: i32,
    pub keep_alive: i32,
    pub allow_pings: bool,
}

impl Default for Config {
    fn default() -> Config {
        Config {
            port: 24454,
            bind_address: String::new(),
            voice_host: String::new(),
            max_voice_distance: 48.0,
            whisper_distance: 24.0,
            broadcast_range: -1.0,
            enable_plasmo: true,
            enable_sculk: false,
            sculk_threshold_db: -30.0,
            sculk_sneaking: true,
            sculk_event: "minecraft:eat".into(),
            sculk_activations: ["proximity", "priority", "whisper"].map(String::from).into(),
            spectator_icon: true,
            enable_broadcast: true,
            enable_whisper: true,
            whisper_percent: 50,
            enable_priority: true,
            priority_distance: 128,
            priority_default_distance: 48,
            enable_groups: true,
            allow_recording: true,
            spectator_interaction: false,
            codec: Codec::Voip,
            mtu_size: 1275,
            keep_alive: 1000,
            allow_pings: true,
        }
    }
}

impl Config {
    /// The settings `text` has, each held to what a client can take, or why it can't be read.
    pub fn read(text: &str) -> Result<Config, String> {
        let mut config: Config = toml::from_str(text).map_err(|error| error.to_string())?;
        if config.port == 0 {
            return Err("port can't be 0, as clients have to be told it".into());
        }
        if !config.max_voice_distance.is_finite() || !config.whisper_distance.is_finite() || !config.broadcast_range.is_finite() {
            return Err("a distance has to be a number".into());
        }
        config.max_voice_distance = config.max_voice_distance.clamp(1.0, 1_000_000.0);
        config.whisper_distance = config.whisper_distance.clamp(1.0, config.max_voice_distance);
        config.mtu_size = config.mtu_size.clamp(512, 2048);
        config.keep_alive = config.keep_alive.clamp(1000, 60_000);
        if !(1..=100).contains(&config.whisper_percent) || !(1..=1024).contains(&config.priority_distance) {
            return Err("whisper_percent must be 1 to 100 and priority_distance 1 to 1024".into());
        }
        config.priority_default_distance = config.priority_default_distance.clamp(1, config.priority_distance);
        if !(-60.0..=0.0).contains(&config.sculk_threshold_db) || config.sculk_event.trim().is_empty() {
            return Err("sculk_threshold_db must be -60 to 0 and sculk_event must name a game event".into());
        }
        for name in &config.sculk_activations {
            if !crate::plasmo::LINES.iter().any(|line| line.name() == name) {
                return Err(format!("Unknown sculk activation {name:?}"));
            }
        }
        config.address()?;
        Ok(config)
    }

    /// The address to listen on, or none for all of them.
    pub fn address(&self) -> Result<Option<IpAddr>, String> {
        match self.bind_address.trim() {
            "" | "*" => Ok(None),
            text => text.parse().map(Some).map_err(|_| format!("bind_address: {text:?} isn't an IP address")),
        }
    }

    /// How far from a speaker packets are sent, who can be heard `distance` blocks away. The block
    /// more is for listeners whose client is ahead of the server.
    pub fn range(&self, distance: f64) -> f64 {
        let range = if self.broadcast_range < 0.0 { distance + 1.0 } else { self.broadcast_range };
        range.max(distance)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_file_written_first_has_the_defaults() {
        assert_eq!(Config::read(DEFAULT), Ok(Config::default()));
        assert_eq!(Config::read(""), Ok(Config::default()));
    }

    #[test]
    fn numbers_are_held_to_their_limits() {
        let config = Config::read("max_voice_distance = 0\nmtu_size = 9\nkeep_alive = 1").unwrap();
        assert_eq!((config.max_voice_distance, config.mtu_size, config.keep_alive), (1.0, 512, 1000));
        for (settings, whisper) in [("max_voice_distance = 10", 10.0), ("max_voice_distance = 10\nwhisper_distance = 3", 3.0), ("max_voice_distance = 100", 24.0)] {
            assert_eq!(Config::read(settings).unwrap().whisper_distance, whisper, "{settings}");
        }
    }

    #[test]
    fn what_makes_no_sense_is_refused() {
        for bad in ["sculk_threshold_db = nan", "sculk_activations = ['none']", "priority_distance = 0", "whisper_percent = 101", "port = 0", "port = 70000", "codec = \"MP3\"", "bind_address = \"here\"", "max_voice_distance = nan", "port = "] {
            assert!(Config::read(bad).is_err(), "{bad}");
        }
    }
}
