//! What a library built with Calx tells its host around each call, done here for one built with
//! Rust.
//!
//! Calcite runs a plugin's calls in a heap of the plugin's own, which it throws away with the live
//! instance. A function of the host's that the plugin calls goes back to the host's memory first,
//! but only where the library has said that a call is under way. Without that, what the host keeps
//! from such a function, such as a line of the log, lies in the plugin's heap, and the host crashes
//! once that's gone. A library says so through a table of the host's runtime, which it's handed by
//! way of `calx_plugin_info`. The layouts are those of version 1 in Calx's `calx_rt.c`.

use std::{
    ffi::{CStr, c_char, c_void},
    sync::atomic::{AtomicPtr, Ordering::Relaxed},
};

const VERSION: u32 = 1;

/// One call, as the host's `enter` fills it in.
#[repr(C)]
struct Call {
    /// What's left of the budget, in ticks, or below 0 without one.
    fuel: i64,
    fuel_given: i64,
    stack_floor: usize,
    heap: [usize; 3],
    in_heap: u8,
    catching: u8,
    /// The host only keeps track of a call that has this. It's called when the host jumps out of
    /// the call.
    abandon: Option<extern "C" fn()>,
}

/// The front of the host's table, as far as it's needed. The functions passed over are for a
/// library that allocates or panics in the host's way.
#[repr(C)]
pub struct Runtime {
    version: u32,
    size: u32,
    enter: Option<unsafe extern "C" fn(*mut Call)>,
    spend: Option<unsafe extern "C" fn(i64)>,
    passed_over: [Option<unsafe extern "C" fn()>; 6],
    meter: Option<unsafe extern "C" fn(*mut i64)>,
    scope: Option<unsafe extern "C" fn(*const i64, *const i64)>,
}

#[repr(C)]
pub struct Descriptor {
    version: u32,
    size: u32,
    trusted_required: bool,
    counts_fuel: bool,
    reserved: [u8; 6],
    calx_version: *const c_char,
    name: *const c_char,
    plugin_version: *const c_char,
    symbol_count: usize,
    symbols: *const c_void,
    bind: unsafe extern "C" fn(*const Runtime) -> i32,
}

// SAFETY: It's never changed, and what it points to is constant.
unsafe impl Sync for Descriptor {}

const fn c_text(text: &'static str) -> *const c_char {
    match CStr::from_bytes_with_nul(text.as_bytes()) {
        Ok(text) => text.as_ptr(),
        Err(_) => panic!("a text for C ends with its only zero"),
    }
}

static DESCRIPTOR: Descriptor = Descriptor {
    version: VERSION,
    size: size_of::<Descriptor>() as u32,
    trusted_required: true,
    counts_fuel: false,
    reserved: [0; 6],
    calx_version: c_text("none, it's built with Rust\0"),
    name: c_text(concat!(env!("CARGO_PKG_NAME"), "\0")),
    plugin_version: c_text(concat!(env!("CARGO_PKG_VERSION"), "\0")),
    symbol_count: 0,
    symbols: std::ptr::null(),
    bind,
};

static RUNTIME: AtomicPtr<Runtime> = AtomicPtr::new(std::ptr::null_mut());

/// Keeps the host's table: 1 if it can be used, -1 if not, so the plugin isn't loaded.
unsafe extern "C" fn bind(table: *const Runtime) -> i32 {
    let usable = unsafe { table.as_ref() }.is_some_and(|table| {
        // Its size comes first, as a shorter table ends before the rest.
        table.version == VERSION
            && table.size as usize >= size_of::<Runtime>()
            && table.enter.is_some()
            && table.spend.is_some()
            && table.meter.is_some()
            && table.scope.is_some()
    });
    if !usable {
        return -1;
    }
    RUNTIME.store(table.cast_mut(), Relaxed);
    1
}

#[unsafe(no_mangle)]
pub extern "C" fn calx_plugin_info() -> *const Descriptor {
    &DESCRIPTOR
}

/// Starts a Calx library's runtime. There's none here.
#[unsafe(no_mangle)]
pub extern "C" fn calx_init() {}

/// Nothing is kept for a call that would have to be put back.
extern "C" fn abandoned() {}

/// Runs a call from the host, which knows of it until `run` returns. `run` doesn't panic.
pub fn during(run: impl FnOnce() -> i32) -> i32 {
    // SAFETY: `bind` checked the table, which the host keeps as long as it runs.
    let runtime = unsafe { RUNTIME.load(Relaxed).as_ref() };
    let Some(Runtime {
        enter: Some(enter),
        spend: Some(spend),
        meter: Some(meter),
        scope: Some(scope),
        ..
    }) = runtime
    else {
        return run();
    };
    let mut call = Call {
        fuel: 0,
        fuel_given: -1,
        stack_floor: 0,
        heap: [0; 3],
        in_heap: 0,
        catching: 0,
        abandon: Some(abandoned),
    };
    // The host takes what its own functions spend off this, and reads the other two.
    let mut fuel = 0;
    let reserved = 0;
    unsafe {
        enter(&mut call);
        let given = call.fuel.max(0);
        let left = &raw mut fuel;
        left.write(given);
        meter(left);
        scope(&reserved, &call.fuel_given);
        let status = run();
        spend(given.saturating_sub(left.read_volatile().max(0)).max(0));
        status
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::Mutex;

    static SEEN: Mutex<Vec<i64>> = Mutex::new(Vec::new());
    static METER: AtomicPtr<i64> = AtomicPtr::new(std::ptr::null_mut());

    unsafe extern "C" fn enter(call: *mut Call) {
        let call = unsafe { &mut *call };
        assert!(call.abandon.is_some());
        (call.fuel, call.fuel_given) = (100, 100);
        SEEN.lock().unwrap().push(1);
    }

    unsafe extern "C" fn meter(fuel: *mut i64) {
        METER.store(fuel, Relaxed);
    }

    unsafe extern "C" fn scope(reserved: *const i64, budget: *const i64) {
        assert_eq!(unsafe { (*reserved, *budget) }, (0, 100));
    }

    unsafe extern "C" fn spend(ticks: i64) {
        SEEN.lock().unwrap().push(ticks);
    }

    #[test]
    fn the_host_hears_of_each_call_and_what_it_spent() {
        assert_eq!(size_of::<Descriptor>(), 64);
        let mut table = Runtime {
            version: 2,
            size: size_of::<Runtime>() as u32,
            enter: Some(enter),
            spend: Some(spend),
            passed_over: [None; 6],
            meter: Some(meter),
            scope: Some(scope),
        };
        unsafe {
            assert_eq!(bind(std::ptr::null()), -1);
            assert_eq!(bind(&table), -1);
            table.version = 1;
            table.size -= 8;
            assert_eq!(bind(&table), -1);
        }
        assert_eq!(during(|| 5), 5, "without a host");
        table.size += 8;
        let table: &'static Runtime = Box::leak(Box::new(table));
        assert_eq!(unsafe { bind(table) }, 1);
        let status = during(|| {
            unsafe { *METER.load(Relaxed) -= 30 };
            7
        });
        assert_eq!(status, 7);
        assert_eq!(*SEEN.lock().unwrap(), [1, 30]);
    }
}
