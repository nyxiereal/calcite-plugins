use std::{
    collections::HashMap,
    fs::OpenOptions,
    io::Read,
    net::{IpAddr, SocketAddr},
    os::unix::fs::{OpenOptionsExt, PermissionsExt},
};

use serde::{Deserialize, Serialize};

pub const DEFAULT: &str = include_str!("../assets/config.toml");
type Result<T> = std::result::Result<T, &'static str>;

#[derive(Deserialize, Serialize)]
#[serde(default, deny_unknown_fields, rename_all(serialize = "PascalCase"))]
pub struct Settings {
    proxy_protocol: bool,
    global_linking: bool,
    link_file: String,
    relays: Vec<String>,
    #[serde(rename(serialize = "MemoryLimitMiB"))]
    memory_limit_mib: u32,
    #[serde(rename(serialize = "MemoryCapMiB"))]
    memory_cap_mib: u32,
    bind: IpAddr,
    port: u16,
    advertised: Vec<String>,
    #[serde(rename(serialize = "TLSCert"))]
    tls_cert: String,
    #[serde(rename(serialize = "TLSKey"))]
    tls_key: String,
    view_distance: u8,
    #[serde(rename(serialize = "MOTD"))]
    motd: String,
    player_limit: u16,
    grace_seconds: u16,
    unverified: bool,
    #[serde(skip_serializing)]
    pub force_upgrade: bool,
    #[serde(skip_deserializing)]
    java_address: String,
}

impl Default for Settings {
    fn default() -> Self {
        Self {
            proxy_protocol: false,
            global_linking: true,
            link_file: String::new(),
            relays: Vec::new(),
            memory_limit_mib: 512,
            memory_cap_mib: 768,
            bind: IpAddr::from([127, 0, 0, 1]),
            port: 19132,
            advertised: Vec::new(),
            tls_cert: String::new(),
            tls_key: String::new(),
            view_distance: 8,
            motd: "A Calcite server".into(),
            player_limit: 20,
            grace_seconds: 60,
            unverified: false,
            force_upgrade: false,
            java_address: String::new(),
        }
    }
}

pub fn reread() -> Option<String> {
    let mut text = String::new();
    let file = OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open("plugins/isthmus/config.toml")
        .ok()?;
    if !file.metadata().ok()?.is_file() {
        return None;
    }
    file.take(16385).read_to_string(&mut text).ok()?;
    (text.len() <= 16384).then_some(text)
}

fn properties(path: &str) -> Result<(HashMap<String, String>, bool)> {
    let file = OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(path)
        .map_err(|_| "Cannot read Calcite properties")?;
    let info = file
        .metadata()
        .map_err(|_| "Cannot inspect Calcite properties")?;
    if !info.is_file() || info.len() > 1024 * 1024 {
        return Err("Expected a properties file under 1 MiB");
    }
    let mut values = HashMap::new();
    java_properties::PropertiesIter::new_with_encoding(file, encoding_rs::UTF_8)
        .read_into(|k, v| {
            values.insert(k, v);
        })
        .map_err(|_| "Invalid Calcite properties")?;
    Ok((values, info.permissions().mode() & 0o077 != 0))
}

impl Settings {
    fn parse(text: &str) -> Result<Self> {
        let s: Self = toml::from_str(text).map_err(
            |_| "Invalid Bedrock config.toml. Check the names and types of the settings",
        )?;
        if s.unverified && !s.bind.is_loopback() {
            return Err("Unverified Bedrock logins require a loopback bind");
        }
        if s.bind.is_multicast()
            || s.bind.is_unspecified() && s.advertised.is_empty()
            || s.advertised.iter().any(|a| {
                !a.parse::<IpAddr>().is_ok_and(|ip| {
                    ip.is_ipv4() == s.bind.is_ipv4() && !ip.is_unspecified() && !ip.is_multicast()
                })
            })
        {
            return Err("Supply advertised IP addresses of the bind family for a wildcard bind");
        }
        if s.memory_limit_mib < 16 || s.memory_cap_mib <= s.memory_limit_mib {
            return Err("Set memory_limit_mib to at least 16 and memory_cap_mib above it");
        }
        if s.proxy_protocol && s.relays.is_empty() {
            return Err("proxy_protocol requires trusted relays");
        }
        if s.relays.iter().any(|relay| {
            !relay.split_once('/').is_some_and(|(address, bits)| {
                address.parse::<IpAddr>().is_ok_and(|ip| {
                    ip.is_ipv4() == s.bind.is_ipv4()
                        && !matches!(ip, IpAddr::V6(v6) if v6.to_ipv4_mapped().is_some())
                        && bits.parse::<u8>().is_ok_and(|b| {
                            b > 0
                                && b <= if ip.is_ipv4() { 32 } else { 128 }
                                && bits == b.to_string()
                        })
                })
            })
        }) {
            return Err("Use CIDR prefixes for trusted Bedrock relays");
        }
        if s.port == 0
            || s.tls_cert.is_empty() != s.tls_key.is_empty()
            || !(2..=32).contains(&s.view_distance)
            || !(1..=10000).contains(&s.player_limit)
            || !(5..=3600).contains(&s.grace_seconds)
        {
            return Err(
                "Invalid Bedrock port, TLS pair, view distance, player limit or grace period",
            );
        }
        Ok(s)
    }

    pub fn load(text: &str, warn: impl FnOnce(&str)) -> Result<(Self, String)> {
        let (mut p, exposed) = properties("calcite.properties")?;
        if !p
            .get("velocity-forwarding")
            .is_some_and(|v| v.eq_ignore_ascii_case("true"))
        {
            return Err(
                "Bedrock is off. Set velocity-forwarding=true and velocity-secret in calcite.properties",
            );
        }
        if exposed {
            warn("Other users can access velocity-secret. Run chmod 600 calcite.properties");
        }
        let secret = p
            .remove("velocity-secret")
            .filter(|s| !s.is_empty())
            .ok_or("Bedrock requires velocity-secret in calcite.properties")?;
        let mut s = Self::parse(text)?;
        let (p, _) = properties("server.properties")?;
        let host = p.get("server-ip").map(String::as_str).unwrap_or("");
        let addr: IpAddr = match host {
            "" | "0.0.0.0" | "localhost" => "127.0.0.1",
            "::" => "::1",
            other => other,
        }
        .parse()
        .map_err(|_| "Bedrock needs a numeric server-ip or localhost")?;
        let port = p
            .get("server-port")
            .map(String::as_str)
            .unwrap_or("25565")
            .parse::<u16>()
            .ok()
            .filter(|n| *n != 0)
            .ok_or("Invalid server-port")?;
        s.java_address = SocketAddr::new(addr, port).to_string();
        Ok((s, secret))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn defaults_and_limits() {
        assert_eq!(
            serde_json::to_value(Settings::parse(DEFAULT).unwrap()).unwrap(),
            serde_json::to_value(Settings::default()).unwrap()
        );
        for bad in [
            "port=0",
            "bind='0.0.0.0'\nunverified=true",
            "tls_cert='cert'",
            "grace_seconds=0",
            "view_distance=33",
            "player_limit=0",
            "typo=true",
            "memory_limit_mib=1",
            "memory_cap_mib=512",
            "relays=['127.0.0.1/33']",
            "proxy_protocol=true",
            "relays=['0.0.0.0/0']",
            "relays=['::1/128']",
            "relays=['127.0.0.1/01']",
        ] {
            assert!(Settings::parse(bad).is_err(), "{bad}");
        }
        assert!(Settings::parse("proxy_protocol=true\nrelays=['10.0.0.1/32']").is_ok());
        assert!(Settings::parse("bind='::1'\nunverified=true").is_ok());
    }
}
