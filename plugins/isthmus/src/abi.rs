//! The host's functions the plugin calls, through the table a native plugin is handed when it's
//! loaded. Each takes the call's context token, which is good only until the call returns.

use std::{
    ffi::c_void,
    sync::atomic::{AtomicPtr, Ordering::Relaxed},
};

/// Major version 1, minor version 22: the first with live instances.
pub const ABI: u32 = 1 << 16 | 22;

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
    let Some(head) = (unsafe { table.as_ref() }) else {
        return 0;
    };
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
    fn log = 4(level: u32, text: *const u8, len: usize);
    fn event_subscribe = 74(event:u32, priority:u32, handle:*mut u64);
    fn config_read = 88(out: *mut u8, cap: usize);
    fn config_write_default = 89(text: *const u8, len: usize);
}

pub const STOPPING: u32 = 43;
#[derive(Clone, Copy)]
pub struct Ctx(pub u64);
impl Ctx {
    pub fn load(self) -> i32 {
        let config = crate::config::DEFAULT;
        let mut handle = 0;
        unsafe {
            if raw::has_capability(self.0, 0) != 1 || raw::has_capability(self.0, 31) != 1 {
                self.log(
                    3,
                    "Bedrock requires events and live in plugins/capabilities.toml",
                );
                return -1;
            }
            if raw::config_write_default(self.0, config.as_ptr(), config.len()) < 0 {
                self.log(3, "Cannot write the default Bedrock config.toml");
            }
            raw::event_subscribe(self.0, STOPPING, 1, &mut handle)
        }
    }
    pub fn config(self) -> Option<String> {
        let mut buf = vec![0; 16384];
        let len = usize::try_from(unsafe { raw::config_read(self.0, buf.as_mut_ptr(), buf.len()) })
            .ok()?;
        if len > buf.len() {
            return None;
        }
        buf.truncate(len);
        String::from_utf8(buf).ok()
    }
    pub fn log(self, level: u32, text: &str) {
        unsafe {
            raw::log(self.0, level, text.as_ptr(), text.len());
        }
    }
}
