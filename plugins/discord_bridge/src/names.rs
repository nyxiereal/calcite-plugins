//! What a player's messages are signed with in Discord: a webhook name it accepts, and a face.

use base64::{Engine, engine::general_purpose::STANDARD};
use serde_json::Value;

use calcite_nbt::Tag;

use crate::text::printable;

/// The longest name a webhook's message can have.
const MAX_NAME: usize = 80;

/// `template` with the player's name in it, changed as little as it takes for Discord to accept it.
/// It refuses the names `everyone` and `here`, and any that contain `discord` or `clyde`.
pub fn webhook_name(template: &str, player: &str) -> String {
    let mut name = printable(&template.replace("{name}", player)).split_whitespace().collect::<Vec<_>>().join(" ");
    for (word, letter) in [("discord", 1), ("clyde", 2)] {
        while let Some(at) = name.to_ascii_lowercase().find(word) {
            name.replace_range(at + letter..at + letter + 1, "*");
        }
    }
    if let Some((end, _)) = name.char_indices().nth(MAX_NAME) {
        name.truncate(name[..end].trim_end().len());
    }
    if matches!(name.to_ascii_lowercase().as_str(), "everyone" | "here") {
        name.push('_');
    }
    if twilight_validate::request::webhook_username(&name).is_err() {
        name = "Minecraft".into();
    }
    name
}

/// The hash of the skin that `player_skin` gave, which names it on Mojang's texture server.
pub fn texture(skin: &Tag) -> Option<String> {
    let data = STANDARD.decode(skin.text("value")?).ok()?;
    let textures: Value = serde_json::from_slice(&data).ok()?;
    let hash = textures["textures"]["SKIN"]["url"].as_str()?.rsplit('/').next()?;
    let valid = (32..=64).contains(&hash.len()) && hash.bytes().all(|b| b.is_ascii_hexdigit());
    valid.then(|| hash.to_owned())
}

/// The address of a player's face, or none where `template` needs something the server doesn't know.
pub fn avatar(template: &str, name: &str, uuid: u128, texture: Option<&str>) -> Option<String> {
    if template.contains("{texture}") && texture.is_none() {
        return None;
    }
    let id = format!("{uuid:032x}");
    // Mojang's accounts have version 4 UUIDs, and Bedrock players from Floodgate have an empty first
    // half. An offline-mode UUID is made from the name, so a face service doesn't know it.
    let known = uuid >> 76 & 15 == 4 || (uuid != 0 && uuid >> 64 == 0);
    let name: String = name.bytes().map(|b| if b.is_ascii_alphanumeric() || b"_-.".contains(&b) { char::from(b).to_string() } else { format!("%{b:02X}") }).collect();
    let skin = texture.unwrap_or(if known { &id } else { &name });
    let url = template.trim().replace("{skin}", skin).replace("{texture}", texture.unwrap_or_default()).replace("{uuid}", &id).replace("{name}", &name);
    let web = url.starts_with("https://") || url.starts_with("http://");
    (web && url.len() <= 2048 && url.bytes().all(|b| b.is_ascii_graphic())).then_some(url)
}

#[cfg(test)]
mod tests {
    use super::*;

    const ONLINE: u128 = 0x069a79f4_44e9_4726_a5be_fca90e38aaf5;
    const OFFLINE: u128 = 0xb50ad385_829d_3141_a216_7e7d7539ba7f;
    const TEXTURE: &str = "7fd9ba42a7c81eeea22f1524271ae85a8e045ce0af5a6ae16c6406ae917e68b5";
    const FACE: &str = "https://mc-heads.net/avatar/{skin}/128";

    #[test]
    fn names_discord_refuses_are_changed() {
        for (player, want) in [
            ("Steve_99", "Steve_99"),
            ("DiscordMod", "D*scordMod"),
            ("xCLYDEx", "xCL*DEx"),
            ("discorddiscord", "d*scordd*scord"),
            ("here", "here_"),
            ("Everyone", "Everyone_"),
            ("", "Minecraft"),
            (" .Bedrock  Kid ", ".Bedrock Kid"),
        ] {
            assert_eq!(webhook_name("{name}", player), want);
        }
        assert_eq!(webhook_name("[Survival] {name}", "Steve"), "[Survival] Steve");
        assert_eq!(webhook_name(&"é".repeat(100), "").chars().count(), 80);
    }

    #[test]
    fn a_face_is_found_for_every_kind_of_player() {
        assert_eq!(avatar(FACE, "Notch", ONLINE, Some(TEXTURE)).unwrap(), format!("https://mc-heads.net/avatar/{TEXTURE}/128"));
        assert_eq!(avatar(FACE, "Notch", ONLINE, None).unwrap(), "https://mc-heads.net/avatar/069a79f444e94726a5befca90e38aaf5/128");
        assert_eq!(avatar(FACE, "Maple", OFFLINE, None).unwrap(), "https://mc-heads.net/avatar/Maple/128");
        assert_eq!(avatar(FACE, ".Kid", 0x0009_0000_1234_5678, None).unwrap(), "https://mc-heads.net/avatar/00000000000000000009000012345678/128");
        assert_eq!(avatar("https://x.org/{name}", "a b/../?", OFFLINE, None).unwrap(), "https://x.org/a%20b%2F..%2F%3F");
        assert_eq!(avatar("https://x.org/{texture}", "Maple", OFFLINE, None), None);
        assert_eq!(avatar("", "Maple", OFFLINE, None), None);
    }

    #[test]
    fn the_texture_is_read_from_the_skin_property() {
        let property = |json: String| Tag::map([("value", Tag::Str(STANDARD.encode(json)))]);
        let skin = format!(r#"{{"textures":{{"SKIN":{{"url":"http://textures.minecraft.net/texture/{TEXTURE}"}}}}}}"#);
        assert_eq!(texture(&property(skin)).as_deref(), Some(TEXTURE));
        assert_eq!(texture(&property(r#"{"textures":{"SKIN":{"url":"http://x/../../evil"}}}"#.into())), None);
        assert_eq!(texture(&property("{}".into())), None);
        assert_eq!(texture(&Tag::Map(vec![])), None);
    }
}
