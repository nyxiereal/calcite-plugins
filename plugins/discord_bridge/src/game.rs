//! What happens in the game, in words: deaths, advancements and chat a filter touched.

use calcite_nbt::Tag;

/// The advancements the game announces: `t`ask, `g`oal or `c`hallenge, the ID, and the name's key
/// where it isn't the ID's.
const ADVANCEMENTS: &str = include_str!("../assets/advancements.txt");

pub struct Advancement {
    pub id: &'static str,
    frame: &'static str,
    key: String,
}

/// Every advancement that's announced, in a fixed order.
pub fn advancements() -> Vec<Advancement> {
    ADVANCEMENTS
        .lines()
        .filter_map(|line| {
            let mut words = line.split(' ');
            let frame = match words.next()? {
                "c" => "challenge",
                "g" => "goal",
                _ => "task",
            };
            let id = words.next()?;
            Some(Advancement { id, frame, key: words.next().map_or_else(|| id.replace('/', "."), str::to_owned) })
        })
        .collect()
}

fn translate(key: String, with: Vec<Tag>) -> Tag {
    let mut entries = vec![("translate".to_owned(), Tag::Str(key))];
    if !with.is_empty() {
        entries.push(("with".into(), Tag::List(with)));
    }
    Tag::Map(entries)
}

fn literal(text: &str) -> Tag {
    Tag::map([("text", Tag::str(text))])
}

impl Advancement {
    pub fn title(&self) -> Tag {
        translate(format!("advancements.{}.title", self.key), Vec::new())
    }

    /// The game's own line for a player who got it.
    pub fn line(&self, player: &str, title: &str) -> Tag {
        translate(format!("chat.type.advancement.{}", self.frame), vec![literal(player), literal(&format!("[{title}]"))])
    }
}

/// What killed a player.
pub enum Cause<'a> {
    /// A player or a mob whose hit it was, by name.
    Hit(Tag),
    /// The player who is credited for it, though something else did it.
    Credit(&'a str),
    Alone,
}

pub fn mob_name(kind: &str) -> Tag {
    translate(format!("entity.{}", kind.replacen(':', ".", 1).replace('/', ".")), Vec::new())
}

/// The game's own line for a death by the damage type `source`, such as `minecraft:lava`.
///
/// The host doesn't give plugins the line itself. This follows the game's rules for it, apart from
/// the ones about falls and the names of weapons.
pub fn death(player: &str, source: &str, cause: Cause) -> Tag {
    let name = source.strip_prefix("minecraft:").unwrap_or("generic");
    let key = match name {
        "bad_respawn_point" => "badRespawnPoint.message",
        "campfire" => "inFire",
        "dragon_breath" => "dragonBreath",
        "dry_out" => "dryout",
        "ender_pearl" => "fall",
        "falling_anvil" => "anvil",
        "falling_block" => "fallingBlock",
        "falling_stalactite" => "fallingStalactite",
        "fly_into_wall" => "flyIntoWall",
        "generic_kill" => "genericKill",
        "hot_floor" => "hotFloor",
        "in_fire" => "inFire",
        "in_wall" => "inWall",
        "indirect_magic" => "indirectMagic",
        "lightning_bolt" => "lightningBolt",
        "mob_attack" | "mob_attack_no_aggro" | "mob_projectile" | "spit" | "wind_charge" => "mob",
        "on_fire" | "unattributed_fireball" => "onFire",
        "out_of_world" => "outOfWorld",
        "outside_border" => "outsideBorder",
        "player_attack" => "player",
        "player_explosion" => "explosion.player",
        "sulfur_cube_hot" => "sulfurCubeHot",
        "sweet_berry_bush" => "sweetBerryBush",
        "wither_skull" => "witherSkull",
        other => other,
    };
    let player = literal(player);
    let key = format!("death.attack.{key}");
    // These lines name who did it, so they need someone even when nobody is known.
    let needs_someone = matches!(
        name,
        "arrow" | "fireball" | "indirect_magic" | "mace_smash" | "mob_attack" | "mob_attack_no_aggro" | "mob_projectile" | "player_attack" | "player_explosion" | "spear" | "spit" | "sting" | "thorns" | "thrown" | "trident" | "wind_charge" | "wither_skull"
    );
    match cause {
        _ if name == "bad_respawn_point" => translate(key, vec![player, literal("[Intentional Game Design]")]),
        Cause::Hit(by) => translate(key, vec![player, by]),
        Cause::Credit(by) if !needs_someone => translate(format!("{key}.player"), vec![player, literal(by)]),
        Cause::Credit(by) => translate(key, vec![player, literal(by)]),
        Cause::Alone if needs_someone => translate(key, vec![player, literal("something")]),
        Cause::Alone => translate(key, vec![player]),
    }
}

/// The part of a chat message everyone may read, or none for one the filter hid altogether.
/// A masked character becomes `#`, as it does in the game.
pub fn unmasked(message: &str, mask: Option<&Tag>) -> Option<String> {
    let Some(mask) = mask else { return Some(message.to_owned()) };
    match mask.text("type") {
        Some("partially_filtered") => {
            let Some(Tag::Longs(words)) = mask.get("mask") else { return None };
            let mut at = 0;
            let shown = message.chars().map(|c| {
                let hidden = (at..at + c.len_utf16()).any(|unit| words.get(unit / 64).is_some_and(|word| word >> (unit % 64) & 1 == 1));
                at += c.len_utf16();
                if hidden { '#' } else { c }
            });
            Some(shown.collect())
        }
        Some("pass_through") => Some(message.to_owned()),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_advancement_list_is_read() {
        let all = advancements();
        assert_eq!(all.len(), 122);
        // One bit each in a `u128`.
        assert!(all.len() <= 128);
        let found = all.iter().find(|one| one.id == "husbandry/obtain_netherite_hoe").unwrap();
        assert_eq!(found.title().text("translate"), Some("advancements.husbandry.netherite_hoe.title"));
        assert_eq!(found.line("Ann", "Serious Dedication").text("translate"), Some("chat.type.advancement.challenge"));
    }

    #[test]
    fn deaths_use_the_games_lines() {
        let line = |source: &str, cause| {
            let tag = death("Ann", source, cause);
            let count = if let Some(Tag::List(with)) = tag.get("with") { with.len() } else { 0 };
            (tag.text("translate").unwrap().trim_start_matches("death.attack.").to_owned(), count)
        };
        assert_eq!(line("minecraft:lava", Cause::Alone), ("lava".into(), 1));
        assert_eq!(line("minecraft:lava", Cause::Credit("Bob")), ("lava.player".into(), 2));
        assert_eq!(line("minecraft:mob_attack", Cause::Hit(mob_name("minecraft:zombie"))), ("mob".into(), 2));
        assert_eq!(line("minecraft:mob_attack", Cause::Alone), ("mob".into(), 2));
        assert_eq!(line("minecraft:arrow", Cause::Credit("Bob")), ("arrow".into(), 2));
        assert_eq!(line("pack:laser", Cause::Alone), ("generic".into(), 1));
        assert_eq!(mob_name("minecraft:cave_spider").text("translate"), Some("entity.minecraft.cave_spider"));
    }

    #[test]
    fn filtered_chat_stays_filtered() {
        let mask = |kind: &str, words| Tag::map([("type", Tag::str(kind)), ("mask", Tag::Longs(words))]);
        assert_eq!(unmasked("hello", None).as_deref(), Some("hello"));
        assert_eq!(unmasked("a😀bad!", Some(&mask("partially_filtered", vec![0b111000]))).as_deref(), Some("a😀###!"));
        assert_eq!(unmasked("hello", Some(&mask("fully_filtered", vec![]))), None);
        assert_eq!(unmasked("hello", Some(&mask("odd", vec![]))), None);
    }
}
