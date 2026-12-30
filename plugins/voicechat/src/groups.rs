//! Shared group settings and records for commands and Simple Voice Chat's group menu.

use std::collections::BTreeMap;

use calcite_nbt::Tag;

use crate::{
    abi::{self, Ctx, EVERYONE, OPERATORS},
    hub::{Group, name_fits, password_fits},
    wire::{GroupKind, MAX_GROUP_NAME, MAX_PASSWORD},
};

pub const FLAGS: [&str; 4] = ["name", "password", "permissions", "persistent"];
const MANAGEMENT: [&str; 6] = ["set", "unset", "delete", "transfer", "kick", "ban"];

pub fn node(action: &str) -> String {
    format!("pv.addon.groups.{action}")
}

pub fn register(ctx: Ctx) -> abi::Result<()> {
    for action in ["command", "browse", "create", "join", "leave", "invite", "info"].into_iter().chain(MANAGEMENT) {
        ctx.register_permission(&node(action), EVERYONE)?;
    }
    for action in ["invite", "info"].into_iter().chain(MANAGEMENT) {
        ctx.register_permission(&node(&format!("{action}.owner")), EVERYONE)?;
    }
    for action in ["invite.member", "info.member", "flag.name", "flag.password"] {
        ctx.register_permission(&node(action), EVERYONE)?;
    }
    for action in ["browse", "join"].into_iter().chain(MANAGEMENT) {
        ctx.register_permission(&node(&format!("{action}.all")), OPERATORS)?;
    }
    for action in ["flag.permissions", "flag.persistent"] {
        ctx.register_permission(&node(action), OPERATORS)?;
    }
    Ok(())
}

pub fn may_manage(action: &str, owner: bool, may: impl Fn(&str) -> bool) -> bool {
    let tier = if matches!(action, "invite" | "info") { "member" } else { "all" };
    may(&format!("{action}.{tier}")) || owner && may(&format!("{action}.owner"))
}

pub fn allowed(permissions: &[String], may: impl Fn(&str) -> bool) -> bool {
    permissions.is_empty() || permissions.iter().any(|node| may(node))
}

fn valid_node(node: &str) -> bool {
    node.len() <= 128 && node.split('.').all(|part| !part.is_empty() && part.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || matches!(b, b'_' | b'-')))
}

impl Group {
    pub fn new(name: String, password: Option<String>, kind: GroupKind) -> Self {
        Self { name, password, kind, owner: None, persistent: false, permissions: vec![], members: BTreeMap::new(), banned: BTreeMap::new(), invites: BTreeMap::new() }
    }

    pub fn owns(&self, player: u128) -> bool {
        self.owner.as_ref().is_some_and(|(id, _)| *id == player)
    }

    pub fn remove_member(&mut self, player: u128) {
        self.members.remove(&player);
        if !self.persistent && self.owns(player) {
            self.owner = self.members.first_key_value().map(|(&id, name)| (id, name.clone()));
        }
    }

    pub fn create(name: &str, flags: &str, may: impl Fn(&str) -> bool) -> Result<Self, Tag> {
        let mut group = Self::new(format!("{name}'s group"), None, GroupKind::Normal);
        let mut seen = Vec::new();
        let mut rest = flags.trim();
        while !rest.is_empty() {
            let (flag, value) = rest.split_once(':').ok_or_else(|| Tag::str("Use /groups create name:My group password:example"))?;
            if !FLAGS.contains(&flag) || seen.contains(&flag) {
                return Err(Tag::str("Use each flag once. Choose name, password, permissions or persistent"));
            }
            if !may(flag) {
                return Err(Tag::str(format!("You can't set {flag}")));
            }
            seen.push(flag);
            let end = value.match_indices(' ').find(|(i, _)| value[i + 1..].split(' ').next().is_some_and(|word| word.contains(':'))).map_or(value.len(), |(i, _)| i);
            group.set(flag, Some(value[..end].trim()))?;
            rest = value[end..].trim_start();
        }
        Ok(group)
    }

    pub fn set(&mut self, flag: &str, value: Option<&str>) -> Result<(), Tag> {
        match (flag, value) {
            ("name", Some(name)) => {
                if !name_fits(name) || name.encode_utf16().count() < 3 {
                    return Err(Tag::str(format!("Use a name with 3 to {MAX_GROUP_NAME} visible characters")));
                }
                self.name = name.to_owned();
            }
            ("password", password) => {
                if password.is_some_and(|word| !password_fits(word)) {
                    return Err(Tag::str(format!("Use a password with 1 to {MAX_PASSWORD} visible characters")));
                }
                self.password = password.map(str::to_owned);
                self.invites.clear();
            }
            ("permissions", permissions) => {
                let mut nodes: Vec<_> = permissions.into_iter().flat_map(|list| list.split(',')).map(str::trim).collect();
                if !nodes.iter().all(|node| valid_node(node)) {
                    return Err(Tag::str("Use comma-separated permission nodes"));
                }
                nodes.sort_unstable();
                nodes.dedup();
                self.permissions = nodes.into_iter().map(str::to_owned).collect();
            }
            ("persistent", Some(word)) => self.persistent = word.parse().map_err(|_| Tag::str("Use true or false"))?,
            _ => return Err(Tag::str("Unknown group setting")),
        }
        Ok(())
    }

    pub fn save(&self, id: u128) -> Tag {
        let profile = |id: u128, name: &str| Tag::map([("uuid", Tag::str(format!("{id:032x}"))), ("name", Tag::str(name))]);
        let profiles = |items: &BTreeMap<u128, String>| Tag::List(items.iter().map(|(&id, name)| profile(id, name)).collect());
        let mut fields = vec![
            ("id".to_owned(), Tag::Longs(vec![(id >> 64) as i64, id as i64])),
            ("name".to_owned(), Tag::str(&self.name)),
            ("kind".to_owned(), Tag::Int(self.kind.number().into())),
            ("persistent".to_owned(), Tag::Byte(self.persistent.into())),
            ("permissions".to_owned(), Tag::List(self.permissions.iter().map(Tag::str).collect())),
            ("members".to_owned(), profiles(&self.members)),
            ("banned".to_owned(), profiles(&self.banned)),
        ];
        fields.extend(self.password.as_ref().map(|word| ("password".to_owned(), Tag::str(word))));
        fields.extend(self.owner.as_ref().map(|(id, name)| ("owner".to_owned(), profile(*id, name))));
        Tag::Map(fields)
    }

    pub fn restore(entry: &Tag) -> Option<Self> {
        fn profile(tag: &Tag) -> Option<(u128, String)> {
            Some((u128::from_str_radix(tag.text("uuid")?, 16).ok()?, tag.text("name")?.to_owned()))
        }
        let list = |key| match entry.get(key) {
            Some(Tag::List(items)) => Some(items.as_slice()),
            None => Some(&[][..]),
            _ => None,
        };
        let name = entry.text("name")?;
        if !name_fits(name) {
            return None;
        }
        let mut group = Self::new(name.to_owned(), None, GroupKind::of(entry.int("kind").unwrap_or(0) as i16));
        if entry.get("password").is_some() {
            group.set("password", Some(entry.text("password")?)).ok()?;
        }
        group.persistent = entry.int("persistent") == Some(1);
        group.owner = entry.get("owner").and_then(profile);
        group.members = list("members")?.iter().map(profile).collect::<Option<_>>()?;
        group.banned = list("banned")?.iter().map(profile).collect::<Option<_>>()?;
        for node in list("permissions")? {
            let Tag::Str(node) = node else { return None };
            if !valid_node(node) {
                return None;
            }
            group.permissions.push(node.clone());
        }
        Some(group)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{config::Config, hub::Hub, wire::Request};
    use std::time::Instant;

    fn hub() -> Hub {
        let mut hub = Hub::new(Config::default());
        for (i, name) in ["Ann", "Bob", "Cid"].into_iter().enumerate() {
            let handle = i as u64 + 1;
            hub.join(u128::from(handle), handle, name.into(), Instant::now());
            assert!(hub.greet(handle, 20 + i as i32 % 2));
        }
        hub.payloads();
        hub
    }

    #[test]
    fn flags_check_permissions_and_client_limits() {
        let create = |flags: &str| Group::create("Ann", flags, |flag| matches!(flag, "name" | "password"));
        assert_eq!(create("").unwrap().name, "Ann's group");
        for bad in ["name:xy", "name:abc name:def", "persistent:true", "permissions:test", "password:", "unknown:1", "name:abc\nxyz"] {
            assert!(create(bad).is_err(), "{bad}");
        }
        assert!(create(&format!("name:{}", "a".repeat(MAX_GROUP_NAME + 1))).is_err());
        assert!(create(&format!("password:{}", "x".repeat(MAX_PASSWORD + 1))).is_err());
        let mut group = Group::create("Ann", "name: Team A password:a:b persistent:true permissions:build.one, build.two", |_| true).unwrap();
        assert_eq!(group.name, "Team A");
        assert_eq!(group.password.as_deref(), Some("a:b"));
        assert!(group.persistent && allowed(&group.permissions, |node| node == "build.two"));
        assert!(!allowed(&group.permissions, |_| false));
        assert!(group.set("permissions", Some("build.,ok")).is_err());
        assert!(group.set("persistent", Some("ok")).is_err());
        group.set("permissions", None).unwrap();
        group.set("password", None).unwrap();
        assert!(group.password.is_none() && allowed(&group.permissions, |_| false));
        assert!(may_manage("ban", true, |node| node == "ban.owner"));
        assert!(!may_manage("ban", false, |node| node == "ban.owner"));
        assert!(may_manage("ban", false, |node| node == "ban.all"));
        assert!(may_manage("invite", false, |node| node == "invite.member"));
    }

    #[test]
    fn menu_and_commands_share_moderation_and_ownership() {
        let mut hub = hub();
        hub.request(1, Request::Create { name: "Team".into(), password: Some("pw".into()), kind: GroupKind::Open }, true);
        let id = hub.group_of(1).unwrap().0;
        assert!(hub.group(id).unwrap().owns(1));
        assert!(hub.join_group(2, id, Some("pw")));
        assert!(hub.moderate(id, 1, "transfer", "Cid").is_err());
        hub.moderate(id, 1, "transfer", "Bob").unwrap();
        assert!(hub.moderate(id, 1, "ban", "Bob").is_err());
        hub.moderate(id, 2, "ban", "Ann").unwrap();
        hub.request(1, Request::Join { group: id, password: Some("pw".into()) }, true);
        assert!(hub.group_of(1).is_none());
        hub.moderate(id, 2, "unban", "ann").unwrap();
        assert!(!hub.join_group(1, id, None));
        assert!(hub.join_group(1, id, Some("pw")));
        hub.leave_group(2);
        assert!(hub.group(id).unwrap().owns(1));
        assert!(hub.join_group(3, id, Some("pw")));
        hub.moderate(id, 1, "kick", "Cid").unwrap();
        assert!(hub.group_of(3).is_none());
        assert!(hub.join_group(3, id, Some("pw")));
        hub.delete_group(id);
        assert!(hub.group(id).is_none() && hub.group_of(1).is_none() && hub.group_of(3).is_none());
    }

    #[test]
    fn invitations_work_once_for_the_recipient_and_expire_on_password_change() {
        let mut hub = hub();
        let id = hub.create_group(Some(1), Group::create("Ann", "password:pw", |_| true).unwrap());
        let code = hub.invite(id, 2).unwrap().unwrap();
        assert_ne!(code, "pw");
        assert!(!hub.join_group(3, id, Some(&code)));
        assert!(!hub.join_group(2, id, None));
        assert!(hub.join_group(2, id, Some(&code)));
        hub.leave_group(2);
        assert!(!hub.join_group(2, id, Some(&code)));
        let next = hub.invite(id, 2).unwrap().unwrap();
        hub.update_group(id, |g| g.set("password", Some("new"))).unwrap();
        assert!(!hub.join_group(2, id, Some(&next)));
        assert!(hub.join_group(2, id, Some("new")));
    }

    #[test]
    fn only_persistent_groups_survive_a_cold_start() {
        let mut hub = hub();
        let group = Group::create("Ann", "password:pw persistent:true permissions:team.a", |_| true).unwrap();
        let id = hub.create_group(Some(1), group);
        assert!(hub.join_group(2, id, Some("pw")));
        hub.moderate(id, 1, "ban", "Cid").unwrap();
        let payloads = hub.payloads();
        let packet = payloads.iter().find(|p| p.channel == "voicechat:add_group").unwrap();
        assert_eq!(&packet.data[packet.data.len() - 5..], &[1, 1, 1, 0, 0]);
        hub.leave(1);
        hub.leave(2);
        hub.create_group(Some(3), Group::create("Cid", "", |_| true).unwrap());
        let saved = Tag::decode(&hub.persistent_groups().encode()).unwrap();
        let mut restored = Hub::new(Config::default());
        restored.restore(&saved);
        restored.settle();
        assert_eq!(restored.groups().count(), 1);
        let group = restored.group(id).unwrap();
        assert!(group.owns(1) && group.banned.contains_key(&3));
        assert_eq!(group.permissions, ["team.a"]);
        restored.join(1, 11, "Ann".into(), Instant::now());
        restored.moderate(id, 1, "kick", "Bob").unwrap();
        restored.join(2, 12, "Bob".into(), Instant::now());
        assert!(restored.group_of(12).is_none());
        assert!(!restored.join_group(12, id, Some("wrong")));
        assert_eq!(restored.group_of(11).unwrap().0, id);
        restored.update_group(id, |g| g.set("persistent", Some("false"))).unwrap();
        restored.leave(11);
        assert!(restored.group(id).is_none());
    }

    #[test]
    fn a_group_that_stops_being_persistent_forgets_who_is_offline() {
        let mut hub = hub();
        let id = hub.create_group(Some(1), Group::create("Ann", "persistent:true", |_| true).unwrap());
        for player in [2, 3] {
            assert!(hub.join_group(player, id, None));
        }
        hub.leave(1);
        hub.leave(3);
        hub.update_group(id, |g| g.set("name", Some("Still here"))).unwrap();
        assert_eq!(hub.group(id).unwrap().members.len(), 3);
        hub.update_group(id, |g| g.set("persistent", Some("false"))).unwrap();
        let group = hub.group(id).unwrap();
        assert!(group.members.keys().eq([&2]) && group.owns(2), "someone who's there owns it");
        hub.join(3, 13, "Cid".into(), Instant::now());
        assert!(hub.group_of(13).is_none());
        assert!(hub.join_group(13, id, None));
    }

    #[test]
    fn a_reload_waits_for_members_before_it_forgets_them() {
        let mut old = hub();
        let id = old.create_group(Some(1), Group::create("Ann", "persistent:true", |_| true).unwrap());
        for player in [2, 3] {
            assert!(old.join_group(player, id, None));
        }
        let mut hub = Hub::new(Config::default());
        hub.restore(&old.save());
        hub.join(1, 11, "Ann".into(), Instant::now());
        hub.update_group(id, |g| g.set("persistent", Some("false"))).unwrap();
        hub.join(2, 12, "Bob".into(), Instant::now());
        assert_eq!(hub.group_of(12).unwrap().0, id);
        hub.settle();
        hub.join(3, 13, "Cid".into(), Instant::now());
        assert!(hub.group_of(13).is_none());
    }
}
