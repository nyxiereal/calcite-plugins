//! Links chat on a Calcite server with channels on Discord.
//!
//! These are the functions the host calls. They read its input and hand it to [`bridge::Bridge`],
//! which is made when it's first needed: after a crash the host starts the plugin over with empty
//! memory and calls it as before, without loading it again.

#![allow(clippy::missing_safety_doc)]

pub mod abi;
pub mod bridge;
pub mod config;
pub mod etf;
pub mod game;
pub mod gateway;
pub mod incoming;
pub mod markdown;
pub mod names;
pub mod outbox;
pub mod rest;
pub mod template;
pub mod text;

use std::{
    cell::UnsafeCell,
    sync::atomic::{AtomicBool, Ordering::Relaxed},
};

use abi::{
    CALL_ASYNC, CALL_COMMAND, CALL_EVENT, CALL_TASK, CAP_CONSOLE, CAP_NET_HTTP, CAP_SOCKETS, Ctx, EVENT_ENTITY_DAMAGE, EVENT_PLAYER_CHAT, EVENT_PLAYER_DEATH, EVENT_PLAYER_JOIN,
    EVENT_PLAYER_QUIT, EVENT_SERVER_STARTED, EVENT_SERVER_STOPPING, EVENT_TICK_START, WARN,
};
use bridge::{Bridge, ON_ADVANCEMENTS, ON_HTTP, ON_SOCKET};
use calcite_nbt::Tag;

/// Major version 1, minor version 20: the oldest the bridge needs.
const ABI: u32 = 1 << 16 | 20;
const EVENTS: [u64; 8] = [
    EVENT_PLAYER_JOIN,
    EVENT_PLAYER_QUIT,
    EVENT_PLAYER_CHAT,
    EVENT_PLAYER_DEATH,
    EVENT_ENTITY_DAMAGE,
    EVENT_TICK_START,
    EVENT_SERVER_STARTED,
    EVENT_SERVER_STOPPING,
];

struct Slot(UnsafeCell<Option<Bridge>>);

// The host makes one call at a time, and a module without threads has only the one.
unsafe impl Sync for Slot {}

static BRIDGE: Slot = Slot(UnsafeCell::new(None));
/// Whether a call is at work. When a new one finds it set, the host stopped the last one.
static AT_WORK: AtomicBool = AtomicBool::new(false);

/// Runs one of the host's calls, on a bridge that's fit for it.
///
/// The host stops a call that's at work when its tick runs late, without a word, and keeps the
/// plugin's memory as it was at that moment.
fn at_work(ctx: Ctx, run: impl FnOnce(&mut Option<Bridge>)) {
    let stopped = AT_WORK.load(Relaxed);
    if stopped && !abi::stopped_at_host() {
        // It may have been in the middle of moving memory around. This ends the call as a crash
        // does, after which the host starts the plugin over.
        #[cfg(target_arch = "wasm32")]
        core::arch::wasm32::unreachable();
    }
    // In a tick that's already late the host stops the call here, before it has touched anything.
    ctx.now();
    AT_WORK.store(true, Relaxed);
    let slot = unsafe { &mut *BRIDGE.0.get() };
    if stopped && let Some(bridge) = slot {
        bridge.recover(ctx);
    }
    run(slot);
    AT_WORK.store(false, Relaxed);
}

/// As `at_work`, with the bridge made if there's none yet.
fn with(ctx: Ctx, run: impl FnOnce(&mut Bridge)) {
    at_work(ctx, |slot| run(slot.get_or_insert_with(|| Bridge::start(ctx))));
}

/// Has a panic say where it was before it ends the call. Its message may quote what it was working
/// on, so that stays out of the log.
fn report_panics(ctx: u64) {
    std::panic::set_hook(Box::new(move |info| {
        let at = info.location().map(|at| format!("{}:{}", at.file(), at.line())).unwrap_or_default();
        Ctx(ctx).log(WARN, &format!("The bridge crashed at {at} and starts over. Please report this"));
    }));
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_plugin_abi() -> u32 {
    ABI
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_load(ctx: u64) -> i32 {
    report_panics(ctx);
    match load(Ctx(ctx)) {
        Ok(()) => 0,
        Err(abi::Status(status)) => status,
    }
}

fn load(ctx: Ctx) -> abi::Result<()> {
    if ctx.write_default_config(config::DEFAULT).is_err() {
        ctx.log(WARN, &format!("config.toml couldn't be written: {}", ctx.last_error()));
    }
    for (capability, use_) in [(CAP_NET_HTTP, "net_http, so it can't send anything"), (CAP_SOCKETS, "sockets, so it can't hear Discord"), (CAP_CONSOLE, "console, so /console and /whitelist do nothing")] {
        if !ctx.has_capability(capability) {
            ctx.log(WARN, &format!("The plugin wasn't granted {use_}"));
        }
    }
    EVENTS.into_iter().try_for_each(|event| ctx.observe(event))?;
    for (word, level) in [("status", 2), ("reload", 3)] {
        let node = format!("discord_bridge.{word}");
        ctx.register_permission(&node, level)?;
        ctx.register_command(&Tag::map([
            ("path", Tag::List(vec![Tag::str("discord"), Tag::str(word)])),
            ("args", Tag::List(Vec::new())),
            ("permission", Tag::Str(node)),
            ("scope", Tag::str("global")),
        ]))?;
    }
    with(ctx, |bridge| bridge.restore(ctx));
    Ok(())
}

#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_unload(ctx: u64) -> i32 {
    // A bridge that never started has nothing to save, and mustn't connect now.
    let ctx = Ctx(ctx);
    at_work(ctx, |slot| {
        if let Some(bridge) = slot {
            bridge.save(ctx);
        }
    });
    0
}

/// Every other call. A failure is logged where it happens, and never counts against the plugin.
#[unsafe(no_mangle)]
pub extern "C" fn calcite_v1_on_call(ctx: u64, kind: u32, target: u64, input_len: u32) -> i32 {
    report_panics(ctx);
    let ctx = Ctx(ctx);
    let input = || ctx.input(input_len as usize);
    match kind {
        CALL_EVENT => on_event(ctx, target & 0xFFFF_FFFF, input),
        CALL_COMMAND => on_command(ctx, &Tag::decode(&input()).unwrap_or(Tag::Map(Vec::new()))),
        CALL_TASK if target == u64::from(ON_ADVANCEMENTS) => {
            if let Some(player) = handle(&input()) {
                with(ctx, |bridge| bridge.on_advancements(ctx, player));
            }
        }
        CALL_ASYNC => {
            if let Some(op) = handle(&input()) {
                with(ctx, |bridge| match u32::try_from(target) {
                    Ok(ON_HTTP) => bridge.on_http(ctx, op),
                    Ok(ON_SOCKET) => bridge.on_socket(ctx, op),
                    _ => {}
                });
            }
        }
        _ => {}
    }
    0
}

fn handle(input: &[u8]) -> Option<u64> {
    Some(u64::from_le_bytes(input.get(..8)?.try_into().ok()?))
}

fn on_event(ctx: Ctx, event: u64, input: impl FnOnce() -> Vec<u8>) {
    if event == EVENT_TICK_START {
        with(ctx, |bridge| bridge.on_tick(ctx));
        return;
    }
    with(ctx, |bridge| {
        // This one comes for every hit anything takes, so its fields are read only if they're used.
        if event == EVENT_ENTITY_DAMAGE && !bridge.wants_damage() {
            return;
        }
        let input = Tag::decode(&input()).unwrap_or(Tag::Map(Vec::new()));
        match event {
            EVENT_PLAYER_JOIN => bridge.on_join(ctx, &input),
            EVENT_PLAYER_QUIT => bridge.on_quit(ctx, &input),
            EVENT_PLAYER_CHAT => bridge.on_chat(ctx, &input),
            EVENT_PLAYER_DEATH => bridge.on_death(ctx, &input),
            EVENT_ENTITY_DAMAGE => bridge.on_damage(ctx, &input),
            EVENT_SERVER_STARTED => bridge.on_started(ctx),
            EVENT_SERVER_STOPPING => bridge.on_stopping(ctx),
            _ => {}
        }
    });
}

fn on_command(ctx: Ctx, input: &Tag) {
    let word = match input.get("path") {
        Some(Tag::List(words)) => match words.last() {
            Some(Tag::Str(word)) => word.as_str(),
            _ => "",
        },
        _ => "",
    };
    let line = |text: &str, color: &str| Tag::map([("text", Tag::str(text)), ("color", Tag::str(color))]);
    match word {
        "status" => with(ctx, |bridge| {
            for (text, good) in bridge.status() {
                ctx.reply(&line(&text, if good { "white" } else { "yellow" }), false);
            }
        }),
        "reload" => with(ctx, |bridge| match bridge.reload(ctx) {
            Ok(()) => ctx.reply(&line("Read config.toml again. See /discord status", "white"), false),
            Err(problem) => ctx.reply(&line(&format!("Kept the old settings. {problem}"), "red"), true),
        }),
        _ => {}
    }
}
