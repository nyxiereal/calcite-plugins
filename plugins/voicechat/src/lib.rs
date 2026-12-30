//! Phonolite connects Simple Voice Chat and Plasmo Voice on a single UDP port.
//!
//! These are the functions the host calls. They hand its calls to a [`game::Game`], which is there
//! from the live instance's `start` to its `stop`.

pub mod abi;
pub mod calx;
pub mod config;
pub mod game;
mod groups;
pub mod hub;
mod plasmo;
mod sculk;
pub mod voice;
pub mod wire;

use std::{
    cell::Cell,
    panic::catch_unwind,
    sync::{Arc, Mutex, MutexGuard, PoisonError},
};

use abi::{CALL_COMMAND, CALL_LIVE, CALL_MESSAGE, Ctx, LIVE_PAYLOAD, LIVE_PLAYER_JOIN, LIVE_PLAYER_LEAVE, LIVE_SAVE, LIVE_START, LIVE_STOP, LIVE_TICK_END, WARN};
use game::Game;

/// Each call takes its own reference, so the lock isn't held while the host is called: the host may
/// end a call where it is, and the lock would stay.
static GAME: Mutex<Option<Arc<Game>>> = Mutex::new(None);

fn game() -> MutexGuard<'static, Option<Arc<Game>>> {
    GAME.lock().unwrap_or_else(PoisonError::into_inner)
}

/// Ends the voice chat that runs, if one does.
fn stop() -> Option<Arc<Game>> {
    let old = game().take();
    if let Some(old) = &old {
        old.stop();
    }
    old
}

/// Runs a call. A negative status would count as a fault, and five of them turn the plugin off, so
/// a panic is only logged.
fn guarded(ctx: u64, run: impl FnOnce(Ctx) -> i32 + std::panic::UnwindSafe) -> i32 {
    calx::during(|| {
        catch_unwind(move || run(Ctx(ctx))).unwrap_or_else(|_| {
            Ctx(ctx).log(WARN, "Voice chat failed at something the server asked of it. Please report this");
            0
        })
    })
}

thread_local! {
    static ROOT: Cell<u64> = const { Cell::new(0) };
}

/// Where the SDK keeps a Calx plugin's live instance. The host only makes live calls to a library
/// that has this. This plugin keeps its instance itself, so the host's value goes back as it came.
#[unsafe(no_mangle)]
pub extern "C" fn calcite_sdk_frame_root(value: u64) -> u64 {
    ROOT.replace(value)
}

/// # Safety
/// The host calls it once with its table, which stays where it is.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn calcite_v1_bind(table: *const abi::Host) -> u32 {
    unsafe { abi::bind(table) }
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_plugin_abi() -> u32 {
    abi::ABI
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_load(ctx: u64) -> i32 {
    guarded(ctx, |ctx| game::load(ctx).map_or_else(|status| status.0, |()| 0))
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_unload(ctx: u64) -> i32 {
    guarded(ctx, |_| {
        stop();
        0
    })
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_call(ctx: u64, kind: u32, target: u64, input_len: u32) -> i32 {
    guarded(ctx, |ctx| {
        if (kind, target) == (CALL_LIVE, LIVE_START) {
            let old = stop();
            if game::granted(ctx) {
                let started = Game::start(ctx, old.as_deref());
                *game() = Some(Arc::new(started));
            }
            return 0;
        }
        let Some(current) = game().clone() else { return 0 };
        // Calcite sends only voicechat:* to the live payload callback. Defer replies from
        // Plasmo's network callback to the next live call, where the host permits player I/O.
        if kind == CALL_MESSAGE {
            if input_len <= 4096 && let Some(player) = ctx.payload_sender(plasmo::CHANNEL) {
                current.plasmo(player, &ctx.input(input_len as usize));
            }
            return 0;
        }
        let input = ctx.input(input_len as usize);
        let handle = || input.get(..8).and_then(|bytes| bytes.try_into().ok()).map(u64::from_le_bytes);
        match (kind, target) {
            (CALL_COMMAND, _) => current.command(ctx, &input),
            (CALL_LIVE, LIVE_TICK_END) => current.tick(ctx),
            (CALL_LIVE, LIVE_PAYLOAD) => current.payload(ctx, &input),
            (CALL_LIVE, LIVE_PLAYER_JOIN) => handle().into_iter().for_each(|player| current.player_join(ctx, player)),
            (CALL_LIVE, LIVE_PLAYER_LEAVE) => handle().into_iter().for_each(|player| current.player_leave(player)),
            (CALL_LIVE, LIVE_SAVE) => current.save(ctx),
            (CALL_LIVE, LIVE_STOP) => {
                current.save(ctx);
                stop();
            }
            _ => return 0,
        }
        current.flush(ctx);
        0
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn nothing_starts_without_every_capability() {
        // There's no host in a unit test, so none is granted.
        assert_eq!(calcite_v1_on_call(0, CALL_LIVE, LIVE_START, 0), 0);
        assert!(game().is_none());
    }
}
