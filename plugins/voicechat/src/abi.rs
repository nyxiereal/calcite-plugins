//! The host's functions the plugin calls, through the table a native plugin is handed when it's
//! loaded. Each takes the call's context token, which is good only until the call returns.

use std::{
    ffi::c_void,
    sync::atomic::{AtomicPtr, Ordering::Relaxed},
};

use calcite_nbt::Tag;

pub const CALL_COMMAND: u32 = 1;
pub const CALL_LIVE: u32 = 15;

pub const LIVE_START: u64 = 1;
pub const LIVE_STOP: u64 = 2;
pub const LIVE_TICK_END: u64 = 4;
pub const LIVE_SAVE: u64 = 6;
pub const LIVE_PLAYER_JOIN: u64 = 21;
pub const LIVE_PLAYER_LEAVE: u64 = 22;
pub const LIVE_PAYLOAD: u64 = 23;

pub const CAPABILITIES: [(u32, &str); 4] = [(1, "commands"), (4, "persistence"), (17, "modded_clients"), (31, "live")];

pub const EVERYONE: u32 = 0;
pub const OPERATORS: u32 = 2;

pub const INFO: u32 = 2;
pub const WARN: u32 = 3;

pub const SPECTATOR: u32 = 3;

/// Major version 1, minor version 22: the first with live instances.
pub const ABI: u32 = 1 << 16 | 22;

const OWNER_GLOBAL: u32 = 0;
const LIFETIME_SESSION: u32 = 1;
const STATE_PLAY: u32 = 1 << 4;
const PLAYER_INFO_SIZE: usize = 88;

/// The head of `CalciteHostV1`. A pointer for each function comes after it, in the order of their
/// IDs, which never change.
#[repr(C)]
pub struct Host {
    major: u32,
    minor: u32,
    /// The table's bytes, this head included.
    size: u32,
    count: u32,
    features: u64,
    host: *mut c_void,
}

static HOST: AtomicPtr<Host> = AtomicPtr::new(std::ptr::null_mut());

const UNSUPPORTED: i32 = -4;

/// Keeps the host's table. It gives the ABI the plugin was made for, or 0 for a table it can't use.
///
/// # Safety
/// `table` is null or points to a `CalciteHostV1` that stays where it is.
pub unsafe fn bind(table: *const Host) -> u32 {
    let Some(head) = (unsafe { table.as_ref() }) else { return 0 };
    let room = (head.size as usize).saturating_sub(size_of::<Host>()) / size_of::<usize>();
    if head.major != ABI >> 16 || room < head.count as usize {
        return 0;
    }
    HOST.store(table.cast_mut(), Relaxed);
    ABI
}

macro_rules! host_functions {
    ($(fn $name:ident = $id:literal ($($arg:ident: $ty:ty),*);)*) => {
        mod raw {
            use super::{HOST, Host, Relaxed, UNSUPPORTED, c_void};
            $(#[allow(clippy::too_many_arguments)] // As many as the host's function takes.
            pub unsafe fn $name(ctx: u64, $($arg: $ty),*) -> i32 {
                type Function = unsafe extern "C" fn(*mut c_void, u64, $($ty),*) -> i32;
                // Outside a server, as in a unit test, there's no table.
                let table = HOST.load(Relaxed);
                unsafe {
                    let Some(head) = table.as_ref() else { return UNSUPPORTED };
                    if head.count <= $id {
                        return UNSUPPORTED;
                    }
                    match table.add(1).cast::<Option<Function>>().add($id).read() {
                        Some(function) => function(head.host, ctx, $($arg),*),
                        None => UNSUPPORTED,
                    }
                }
            })*
            const _: () = assert!(size_of::<Host>() == 32);
        }
    };
}

host_functions! {
    fn has_capability = 2(capability: u32);
    fn last_error = 3(out: *mut u8, cap: usize);
    fn log = 4(level: u32, text: *const u8, len: usize);
    fn invocation_input = 6(out: *mut u8, cap: usize);
    fn invocation_output = 7(data: *const u8, len: usize);
    fn server_players = 12(out: *mut u8, cap: usize);
    fn player_name = 27(player: u64, out: *mut u8, cap: usize);
    fn player_uuid = 28(player: u64, out: *mut u8, cap: usize);
    fn player_send = 30(player: u64, text: *const u8, len: usize, overlay: u32);
    fn command_register = 80(spec: *const u8, len: usize, out: *mut u64);
    fn command_reply = 81(text: *const u8, len: usize, failure: u32);
    fn permission_register = 83(node: *const u8, len: usize, granted_to: u32);
    fn permission_check = 84(player: u64, node: *const u8, len: usize);
    fn data_read = 85(owner: u32, key: u64, lifetime: u32, name: *const u8, len: usize, out: *mut u8, cap: usize);
    fn data_write = 86(owner: u32, key: u64, lifetime: u32, name: *const u8, len: usize, data: *const u8, data_len: usize);
    fn data_remove = 87(owner: u32, key: u64, lifetime: u32, name: *const u8, len: usize);
    fn config_read = 88(out: *mut u8, cap: usize);
    fn config_write_default = 89(text: *const u8, len: usize);
    fn channel_register = 129(channel: *const u8, len: usize, states: u32);
    fn custom_payload_send = 130(connection: u64, channel: *const u8, len: usize, data: *const u8, data_len: usize);
    fn take_result = 135(out: *mut u8, cap: usize);
    fn live_player = 351(player: u64, out: *mut u8, cap: usize);
}

/// A failed call's status, such as -9 for something that isn't there.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Status(pub i32);

pub type Result<T> = std::result::Result<T, Status>;

/// One call from the host, by its context token.
#[derive(Clone, Copy)]
pub struct Ctx(pub u64);

/// A player as the tick began.
pub struct PlayerInfo {
    pub handle: u64,
    pub world: u64,
    pub at: [f64; 3],
    pub game_mode: u32,
}

fn check(status: i32) -> Result<i32> {
    if status < 0 { Err(Status(status)) } else { Ok(status) }
}

fn u64_at(bytes: &[u8], at: usize) -> Option<u64> {
    Some(u64::from_le_bytes(bytes.get(at..at + 8)?.try_into().ok()?))
}

impl Ctx {
    /// A result of any length: `call` fills a buffer and gives the whole result's length, and the
    /// host keeps one that didn't fit.
    fn bytes(self, call: impl FnOnce(*mut u8, usize) -> i32) -> Result<Vec<u8>> {
        let mut out = vec![0; 1024];
        let len = check(call(out.as_mut_ptr(), out.len()))? as usize;
        if len > out.len() {
            out.resize(len, 0);
            check(unsafe { raw::take_result(self.0, out.as_mut_ptr(), len) })?;
        }
        out.truncate(len);
        Ok(out)
    }

    fn string(self, call: impl FnOnce(*mut u8, usize) -> i32) -> Result<String> {
        self.bytes(call).map(|bytes| String::from_utf8_lossy(&bytes).into_owned())
    }

    pub fn log(self, level: u32, text: &str) {
        unsafe { raw::log(self.0, level, text.as_ptr(), text.len()) };
    }

    pub fn last_error(self) -> String {
        self.string(|out, cap| unsafe { raw::last_error(self.0, out, cap) }).unwrap_or_default()
    }

    pub fn has_capability(self, capability: u32) -> bool {
        unsafe { raw::has_capability(self.0, capability) == 1 }
    }

    pub fn input(self, len: usize) -> Vec<u8> {
        let mut out = vec![0; len];
        let read = unsafe { raw::invocation_input(self.0, out.as_mut_ptr(), len) };
        out.truncate(usize::try_from(read).unwrap_or(0));
        out
    }

    pub fn output(self, data: &[u8]) {
        unsafe { raw::invocation_output(self.0, data.as_ptr(), data.len()) };
    }

    pub fn players(self) -> Vec<PlayerInfo> {
        let data = self.bytes(|out, cap| unsafe { raw::server_players(self.0, out, cap) }).unwrap_or_default();
        let read = |info: &[u8]| {
            let axis = |at| u64_at(info, at).map(f64::from_bits);
            Some(PlayerInfo {
                handle: u64_at(info, 0)?,
                world: u64_at(info, 8)?,
                at: [axis(32)?, axis(40)?, axis(48)?],
                game_mode: u32::from_le_bytes(info.get(56..60)?.try_into().ok()?),
            })
        };
        data.as_chunks::<PLAYER_INFO_SIZE>().0.iter().filter_map(|info| read(info)).collect()
    }

    pub fn player_name(self, player: u64) -> Result<String> {
        self.string(|out, cap| unsafe { raw::player_name(self.0, player, out, cap) })
    }

    pub fn player_uuid(self, player: u64) -> Result<u128> {
        let bytes = self.bytes(|out, cap| unsafe { raw::player_uuid(self.0, player, out, cap) })?;
        let (Some(most), Some(least)) = (u64_at(&bytes, 0), u64_at(&bytes, 8)) else { return Err(Status(UNSUPPORTED)) };
        Ok(u128::from(most) << 64 | u128::from(least))
    }

    /// Tells a player something, in chat or over the hotbar.
    pub fn tell(self, player: u64, text: &Tag, overlay: bool) {
        let data = text.encode();
        unsafe { raw::player_send(self.0, player, data.as_ptr(), data.len(), overlay.into()) };
    }

    pub fn register_command(self, spec: &Tag) -> Result<()> {
        let (data, mut out) = (spec.encode(), 0);
        check(unsafe { raw::command_register(self.0, data.as_ptr(), data.len(), &mut out) }).map(drop)
    }

    pub fn reply(self, text: &Tag, failure: bool) {
        let data = text.encode();
        unsafe { raw::command_reply(self.0, data.as_ptr(), data.len(), failure.into()) };
    }

    pub fn register_permission(self, node: &str, granted_to: u32) -> Result<()> {
        check(unsafe { raw::permission_register(self.0, node.as_ptr(), node.len(), granted_to) }).map(drop)
    }

    /// Whether the player has a permission. One the host can't answer for counts as a no.
    pub fn may(self, player: u64, node: &str) -> bool {
        unsafe { raw::permission_check(self.0, player, node.as_ptr(), node.len()) == 1 }
    }

    pub fn config(self) -> Result<String> {
        self.string(|out, cap| unsafe { raw::config_read(self.0, out, cap) })
    }

    pub fn write_default_config(self, text: &str) -> Result<()> {
        check(unsafe { raw::config_write_default(self.0, text.as_ptr(), text.len()) }).map(drop)
    }

    /// Registers a channel that's open while a client is in the game.
    pub fn register_channel(self, channel: &str) -> Result<()> {
        check(unsafe { raw::channel_register(self.0, channel.as_ptr(), channel.len(), STATE_PLAY) }).map(drop)
    }

    /// Sends a payload to a player's client once the call ends.
    pub fn send(self, player: u64, channel: &str, data: &[u8]) -> Result<()> {
        let now = self.bytes(|out, cap| unsafe { raw::live_player(self.0, player, out, cap) })?;
        let connection = u64_at(&now, 16).ok_or(Status(UNSUPPORTED))?;
        check(unsafe { raw::custom_payload_send(self.0, connection, channel.as_ptr(), channel.len(), data.as_ptr(), data.len()) }).map(drop)
    }

    /// Takes a record the host keeps in memory until the server stops, so it outlives a reload.
    pub fn take_record(self, name: &str) -> Option<Tag> {
        let data = self.bytes(|out, cap| unsafe { raw::data_read(self.0, OWNER_GLOBAL, 0, LIFETIME_SESSION, name.as_ptr(), name.len(), out, cap) }).ok()?;
        unsafe { raw::data_remove(self.0, OWNER_GLOBAL, 0, LIFETIME_SESSION, name.as_ptr(), name.len()) };
        Tag::decode(&data)
    }

    pub fn write_record(self, name: &str, record: &Tag) -> Result<()> {
        let data = record.encode();
        check(unsafe { raw::data_write(self.0, OWNER_GLOBAL, 0, LIFETIME_SESSION, name.as_ptr(), name.len(), data.as_ptr(), data.len()) }).map(drop)
    }
}
