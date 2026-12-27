//! The host's functions the plugin calls, from `calcite_v1`. Every one takes the call's context
//! token first, which is good only until the call returns.

use std::sync::atomic::{AtomicBool, AtomicU64, Ordering::Relaxed};

use calcite_nbt::Tag;

pub const EVENT_PLAYER_JOIN: u64 = 3;
pub const EVENT_PLAYER_QUIT: u64 = 4;
pub const EVENT_PLAYER_CHAT: u64 = 10;
pub const EVENT_ENTITY_DAMAGE: u64 = 25;
pub const EVENT_TICK_START: u64 = 39;
pub const EVENT_SERVER_STARTED: u64 = 42;
pub const EVENT_SERVER_STOPPING: u64 = 43;
pub const EVENT_PLAYER_DEATH: u64 = 53;

pub const CALL_EVENT: u32 = 0;
pub const CALL_COMMAND: u32 = 1;
pub const CALL_TASK: u32 = 2;
pub const CALL_ASYNC: u32 = 6;

pub const CAP_CONSOLE: u32 = 12;
pub const CAP_NET_HTTP: u32 = 13;
pub const CAP_SOCKETS: u32 = 14;

pub const INFO: u32 = 2;
pub const WARN: u32 = 3;

const PRIORITY_OBSERVE: u32 = 3;
const OWNER_GLOBAL: u32 = 0;
const TASK_ON_PLAYER: u32 = 1;
const LIFETIME_SESSION: u32 = 1;
const SOCKET_WEBSOCKET: u32 = 2;
const PLAYER_INFO_SIZE: usize = 88;

macro_rules! host_functions {
    ($(fn $name:ident($($arg:ident: $ty:ty),*);)*) => {
        #[cfg(target_arch = "wasm32")]
        mod raw {
            mod host {
                #[link(wasm_import_module = "calcite_v1")]
                unsafe extern "C" {
                    $(pub fn $name(ctx: u64, $($arg: $ty),*) -> i32;)*
                }
            }
            $(pub unsafe fn $name(ctx: u64, $($arg: $ty),*) -> i32 {
                super::AT_HOST.store(true, super::Relaxed);
                let status = unsafe { host::$name(ctx, $($arg),*) };
                super::AT_HOST.store(false, super::Relaxed);
                status
            })*
        }
        // Unit tests run outside a server, where every call says it's unsupported.
        #[cfg(not(target_arch = "wasm32"))]
        mod raw {
            $(pub unsafe fn $name(_: u64, $(_: $ty),*) -> i32 { -4 })*
        }
    };
}

host_functions! {
    fn log(level: u32, text: *const u8, len: usize);
    fn last_error(out: *mut u8, cap: usize);
    fn invocation_input(out: *mut u8, cap: usize);
    fn take_result(out: *mut u8, cap: usize);
    fn has_capability(capability: u32);
    fn event_subscribe(event: u32, priority: u32, out: *mut u64);
    fn event_cancelled();
    fn server_now_millis(out: *mut i64);
    fn server_players(out: *mut u8, cap: usize);
    fn server_max_players();
    fn server_broadcast(text: *const u8, len: usize, node: *const u8, node_len: usize);
    fn random_bytes(len: u32, out: *mut u8, cap: usize);
    fn id_name(entry: u64, out: *mut u8, cap: usize);
    fn text_parse(text: *const u8, len: usize, out: *mut u8, cap: usize);
    fn text_plain(text: *const u8, len: usize, out: *mut u8, cap: usize);
    fn player_name(player: u64, out: *mut u8, cap: usize);
    fn player_uuid(player: u64, out: *mut u8, cap: usize);
    fn player_skin(player: u64, out: *mut u8, cap: usize);
    fn player_advancement_done(player: u64, id: *const u8, len: usize, out: *mut u32);
    fn entity_snapshot(entity: u64, out: *mut u8, cap: usize);
    fn command_register(spec: *const u8, len: usize, out: *mut u64);
    fn command_reply(text: *const u8, len: usize, failure: u32);
    fn command_run_console(line: *const u8, len: usize);
    fn permission_register(node: *const u8, len: usize, granted_to: u32);
    fn config_read(out: *mut u8, cap: usize);
    fn config_write_default(text: *const u8, len: usize);
    fn data_folder_read(path: *const u8, len: usize, out: *mut u8, cap: usize);
    fn data_read(owner: u32, key: u64, lifetime: u32, name: *const u8, len: usize, out: *mut u8, cap: usize);
    fn data_write(owner: u32, key: u64, lifetime: u32, name: *const u8, len: usize, data: *const u8, data_len: usize);
    fn data_remove(owner: u32, key: u64, lifetime: u32, name: *const u8, len: usize);
    fn task_schedule(owner: u32, key: u64, delay: u32, period: u32, callback: u32, data: *const u8, len: usize, out: *mut u64);
    fn async_http(request: *const u8, len: usize, callback: u32, out: *mut u64);
    fn async_socket(kind: u32, address: *const u8, len: usize, callback: u32, out: *mut u64);
    fn async_send(op: u64, data: *const u8, len: usize);
    fn async_result(op: u64, out: *mut u8, cap: usize);
    fn async_cancel(op: u64);
}

/// Whether the plugin is in one of the host's functions, or was when the host stopped it.
static AT_HOST: AtomicBool = AtomicBool::new(false);
/// The last operation the host started, kept here for a call that's stopped before it can read it.
static LAST_OP: AtomicU64 = AtomicU64::new(0);

pub fn stopped_at_host() -> bool {
    AT_HOST.load(Relaxed)
}

pub fn last_op() -> u64 {
    LAST_OP.load(Relaxed)
}

const BAD_HANDLE: Status = Status(-2);
const STALE_HANDLE: Status = Status(-3);
const NOT_FOUND: Status = Status(-9);

/// A failed call's status, such as -9 for something that isn't there.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Status(pub i32);

pub type Result<T> = std::result::Result<T, Status>;

/// One call from the host, by its context token.
#[derive(Clone, Copy)]
pub struct Ctx(pub u64);

pub struct Player {
    pub handle: u64,
    pub name: String,
}

/// What `entity_snapshot` says of an entity that the plugin uses.
pub struct Entity {
    pub kind: u64,
    pub uuid: u128,
    pub player: bool,
}

fn check(status: i32) -> Result<i32> {
    if status < 0 { Err(Status(status)) } else { Ok(status) }
}

fn uuid(bytes: &[u8]) -> Option<u128> {
    let half = |at: usize| Some(u64::from_le_bytes(bytes.get(at..at + 8)?.try_into().ok()?));
    Some(u128::from(half(0)?) << 64 | u128::from(half(8)?))
}

impl Ctx {
    /// A result of any length: `call` fills a buffer and gives the whole result's length, and the
    /// host keeps one that didn't fit.
    fn bytes(self, call: impl FnOnce(*mut u8, usize) -> i32) -> Result<Vec<u8>> {
        let mut out = vec![0; 512];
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

    fn handle(self, call: impl FnOnce(*mut u64) -> i32) -> Result<u64> {
        let mut out = 0;
        check(call(&mut out)).map(|_| out)
    }

    pub fn log(self, level: u32, text: &str) {
        unsafe { raw::log(self.0, level, text.as_ptr(), text.len()) };
    }

    pub fn last_error(self) -> String {
        self.string(|out, cap| unsafe { raw::last_error(self.0, out, cap) }).unwrap_or_default()
    }

    pub fn input(self, len: usize) -> Vec<u8> {
        let mut out = vec![0; len];
        let read = unsafe { raw::invocation_input(self.0, out.as_mut_ptr(), len) };
        out.truncate(usize::try_from(read).unwrap_or(0));
        out
    }

    pub fn has_capability(self, capability: u32) -> bool {
        unsafe { raw::has_capability(self.0, capability) == 1 }
    }

    /// Hears an event after every plugin that can still change or cancel it.
    pub fn observe(self, event: u64) -> Result<()> {
        self.handle(|out| unsafe { raw::event_subscribe(self.0, event as u32, PRIORITY_OBSERVE, out) }).map(drop)
    }

    pub fn cancelled(self) -> bool {
        unsafe { raw::event_cancelled(self.0) == 1 }
    }

    pub fn now(self) -> i64 {
        let mut out = 0;
        unsafe { raw::server_now_millis(self.0, &mut out) };
        out
    }

    pub fn players(self) -> Vec<Player> {
        let data = self.bytes(|out, cap| unsafe { raw::server_players(self.0, out, cap) }).unwrap_or_default();
        data.chunks_exact(PLAYER_INFO_SIZE)
            .map(|info| {
                let handle = u64::from_le_bytes(info[..8].try_into().unwrap());
                let len = info[64].min(16) as usize;
                let name = if len > 0 { String::from_utf8_lossy(&info[68..68 + len]).into_owned() } else { self.player_name(handle).unwrap_or_default() };
                Player { handle, name }
            })
            .collect()
    }

    pub fn max_players(self) -> i32 {
        unsafe { raw::server_max_players(self.0) }.max(0)
    }

    pub fn broadcast(self, text: &Tag) -> Result<()> {
        let data = text.encode();
        check(unsafe { raw::server_broadcast(self.0, data.as_ptr(), data.len(), std::ptr::null(), 0) }).map(drop)
    }

    /// A random number below `below`.
    pub fn random(self, below: u32) -> i64 {
        let mut out = [0; 4];
        unsafe { raw::random_bytes(self.0, 4, out.as_mut_ptr(), 4) };
        i64::from(u32::from_le_bytes(out) % below.max(1))
    }

    pub fn id_name(self, entry: u64) -> Result<String> {
        self.string(|out, cap| unsafe { raw::id_name(self.0, entry, out, cap) })
    }

    pub fn parse_markup(self, markup: &str) -> Option<Tag> {
        let data = self.bytes(|out, cap| unsafe { raw::text_parse(self.0, markup.as_ptr(), markup.len(), out, cap) });
        Tag::decode(&data.ok()?)
    }

    /// A component's text in English.
    pub fn plain(self, text: &Tag) -> Result<String> {
        let data = text.encode();
        self.string(|out, cap| unsafe { raw::text_plain(self.0, data.as_ptr(), data.len(), out, cap) })
    }

    pub fn player_name(self, player: u64) -> Result<String> {
        self.string(|out, cap| unsafe { raw::player_name(self.0, player, out, cap) })
    }

    pub fn player_uuid(self, player: u64) -> Option<u128> {
        uuid(&self.bytes(|out, cap| unsafe { raw::player_uuid(self.0, player, out, cap) }).ok()?)
    }

    pub fn player_skin(self, player: u64) -> Option<Tag> {
        Tag::decode(&self.bytes(|out, cap| unsafe { raw::player_skin(self.0, player, out, cap) }).ok()?)
    }

    pub fn advancement_done(self, player: u64, id: &str) -> Result<bool> {
        let mut out = 0;
        check(unsafe { raw::player_advancement_done(self.0, player, id.as_ptr(), id.len(), &mut out) }).map(|_| out == 1)
    }

    pub fn entity(self, entity: u64) -> Option<Entity> {
        let data = self.bytes(|out, cap| unsafe { raw::entity_snapshot(self.0, entity, out, cap) }).ok()?;
        let flags = u32::from_le_bytes(data.get(92..96)?.try_into().ok()?);
        Some(Entity { kind: u64::from_le_bytes(data[8..16].try_into().ok()?), uuid: uuid(&data[16..32])?, player: flags & 128 != 0 })
    }

    pub fn register_command(self, spec: &Tag) -> Result<()> {
        let data = spec.encode();
        self.handle(|out| unsafe { raw::command_register(self.0, data.as_ptr(), data.len(), out) }).map(drop)
    }

    pub fn reply(self, text: &Tag, failure: bool) {
        let data = text.encode();
        unsafe { raw::command_reply(self.0, data.as_ptr(), data.len(), failure.into()) };
    }

    pub fn run_console(self, line: &str) -> Result<()> {
        check(unsafe { raw::command_run_console(self.0, line.as_ptr(), line.len()) }).map(drop)
    }

    /// Registers a node that operators of `level` and up have.
    pub fn register_permission(self, node: &str, level: u32) -> Result<()> {
        check(unsafe { raw::permission_register(self.0, node.as_ptr(), node.len(), level) }).map(drop)
    }

    pub fn config(self) -> Result<String> {
        self.string(|out, cap| unsafe { raw::config_read(self.0, out, cap) })
    }

    pub fn write_default_config(self, text: &str) -> Result<()> {
        check(unsafe { raw::config_write_default(self.0, text.as_ptr(), text.len()) }).map(drop)
    }

    pub fn read_file(self, path: &str) -> Result<String> {
        self.string(|out, cap| unsafe { raw::data_folder_read(self.0, path.as_ptr(), path.len(), out, cap) })
    }

    /// A record the host keeps in memory until the server stops, so it outlives a reload.
    pub fn read_record(self, name: &str) -> Option<Tag> {
        let data = self.bytes(|out, cap| unsafe { raw::data_read(self.0, OWNER_GLOBAL, 0, LIFETIME_SESSION, name.as_ptr(), name.len(), out, cap) });
        Tag::decode(&data.ok()?)
    }

    pub fn write_record(self, name: &str, record: &Tag) -> Result<()> {
        let data = record.encode();
        check(unsafe { raw::data_write(self.0, OWNER_GLOBAL, 0, LIFETIME_SESSION, name.as_ptr(), name.len(), data.as_ptr(), data.len()) }).map(drop)
    }

    pub fn remove_record(self, name: &str) {
        unsafe { raw::data_remove(self.0, OWNER_GLOBAL, 0, LIFETIME_SESSION, name.as_ptr(), name.len()) };
    }

    /// Runs `callback` once for `player`, with their handle, where they are in the next tick.
    pub fn soon(self, player: u64, callback: u32) {
        let (data, mut task) = (player.to_le_bytes(), 0);
        // It fails for a player who left, and then there's nothing to do.
        unsafe { raw::task_schedule(self.0, TASK_ON_PLAYER, player, 1, 0, callback, data.as_ptr(), data.len(), &mut task) };
    }

    pub fn http(self, request: &Tag, callback: u32) -> Result<u64> {
        let data = request.encode();
        LAST_OP.store(0, Relaxed);
        check(unsafe { raw::async_http(self.0, data.as_ptr(), data.len(), callback, LAST_OP.as_ptr()) }).map(|_| last_op())
    }

    /// Whether the host doesn't have an operation, as one from a call it stopped.
    pub fn is_gone(self, op: u64) -> bool {
        let status = unsafe { raw::async_result(self.0, op, std::ptr::null_mut(), 0) };
        op == 0 || matches!(Status(status), STALE_HANDLE | BAD_HANDLE | NOT_FOUND)
    }

    pub fn websocket(self, url: &str, callback: u32) -> Result<u64> {
        self.handle(|out| unsafe { raw::async_socket(self.0, SOCKET_WEBSOCKET, url.as_ptr(), url.len(), callback, out) })
    }

    pub fn send(self, socket: u64, data: &[u8]) -> Result<()> {
        check(unsafe { raw::async_send(self.0, socket, data.as_ptr(), data.len()) }).map(drop)
    }

    pub fn result(self, op: u64) -> Option<Tag> {
        Tag::decode(&self.bytes(|out, cap| unsafe { raw::async_result(self.0, op, out, cap) }).ok()?)
    }

    pub fn cancel(self, op: u64) {
        unsafe { raw::async_cancel(self.0, op) };
    }
}
