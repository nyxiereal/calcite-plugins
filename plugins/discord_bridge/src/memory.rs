//! Puts the plugin's memory back when the host stopped a call in the middle.
//!
//! The host stops a call that's at work when its tick runs late. It undoes what the call did on the
//! server, but keeps the plugin's memory as it was at that moment, with the allocator or a map
//! perhaps half changed. So each call that may be stopped starts with a copy of the memory, and the
//! call after a stopped one takes it back. The memory then agrees with the server again.
//!
//! The copy leaves out the stack, which holds nothing between calls. Its pages come straight from
//! `memory.grow`, so the allocator never knows of them.
//!
//! A stopped call also never gives back its part of the stack, so each call starts by resetting that.
//! The functions the host calls do this first and then only call another, as they mustn't have
//! anything on the stack themselves.

#[cfg(target_arch = "wasm32")]
pub use wasm::{keep, reset_stack, save, undo};

/// Unit tests run outside a server, which stops nothing.
#[cfg(not(target_arch = "wasm32"))]
mod outside {
    pub fn reset_stack() {}
    pub fn undo() {}
    pub fn save() {}
    pub fn keep() {}
}
#[cfg(not(target_arch = "wasm32"))]
pub use outside::{keep, reset_stack, save, undo};

#[cfg(target_arch = "wasm32")]
mod wasm {
    use std::{
        arch::wasm32::{memory_grow, memory_size, unreachable},
        ptr::{copy_nonoverlapping, with_exposed_provenance, with_exposed_provenance_mut},
        sync::atomic::{AtomicU16, AtomicU32, AtomicUsize, Ordering::SeqCst},
    };

    const PAGE: usize = 65_536;
    /// As many pages as the most memory the host can be set to give a plugin, 1 GiB.
    const MAX_PAGES: usize = 16_384;

    /// No call is at work.
    const IDLE: u32 = 0;
    /// A call is at work, and the copy has the memory from before it.
    const SAVED: u32 = 1;
    /// A call is at work, and there was no room for a copy.
    const UNSAVED: u32 = 2;

    /// A page that isn't copied: one of a copy's own, or one the allocator doesn't know of.
    const SKIPPED: u16 = u16::MAX;

    /// Kept in a page of its own, which `undo` doesn't touch. New pages are zero, as this starts.
    struct Control {
        state: AtomicU32,
        /// The page that each page is copied to, 0 while it has none, or `SKIPPED`.
        copies: [AtomicU16; MAX_PAGES],
    }

    const _: () = assert!(size_of::<Control>() <= PAGE);

    /// Where the `Control` is, or 0. Set before the first copy is made, so every copy has it too.
    static CONTROL: AtomicUsize = AtomicUsize::new(0);

    unsafe extern "C" {
        /// Where the linker puts the first static, right after the stack.
        static __global_base: u8;
        /// In `stack.s`.
        #[link_name = "reset_stack"]
        safe fn set_stack_pointer();
    }

    #[inline(always)]
    pub fn reset_stack() {
        set_stack_pointer();
    }

    fn control() -> Option<&'static Control> {
        let at = CONTROL.load(SeqCst);
        // The page stays for as long as the module does.
        (at != 0).then(|| unsafe { &*with_exposed_provenance(at) })
    }

    fn grow() -> Option<usize> {
        let page = memory_grow::<0>(1);
        (page != usize::MAX).then_some(page)
    }

    /// The pages with statics and the heap in them.
    fn pages() -> std::ops::Range<usize> {
        (&raw const __global_base).addr() / PAGE..memory_size::<0>()
    }

    fn copy(from: usize, to: usize) {
        unsafe { copy_nonoverlapping(with_exposed_provenance::<u8>(from * PAGE), with_exposed_provenance_mut::<u8>(to * PAGE), PAGE) }
    }

    /// Undoes the last call if the host stopped it. This comes before anything else in a call.
    #[inline(never)]
    pub fn undo() {
        let Some(control) = control() else { return };
        match control.state.load(SeqCst) {
            IDLE => return,
            SAVED => {}
            // Memory that may be broken can't be used. This ends the call as a crash does, after
            // which the host starts the plugin over.
            _ => unreachable(),
        }
        for page in pages() {
            match control.copies[page].load(SeqCst) {
                SKIPPED => {}
                // The stopped call got it, and the allocator no longer knows.
                0 => control.copies[page].store(SKIPPED, SeqCst),
                to => copy(to.into(), page),
            }
        }
        // Only now, so that it's done again if the host stops this call too.
        control.state.store(IDLE, SeqCst);
    }

    /// Copies the memory, for a call that the host may stop from here on.
    #[inline(never)]
    pub fn save() {
        let done = try_save().is_some();
        if let Some(control) = control() {
            control.state.store(if done { SAVED } else { UNSAVED }, SeqCst);
        }
    }

    fn try_save() -> Option<()> {
        if CONTROL.load(SeqCst) == 0 {
            let page = grow().filter(|&page| page < MAX_PAGES)?;
            CONTROL.store(page * PAGE, SeqCst);
            control()?.copies[page].store(SKIPPED, SeqCst);
        }
        let control = control()?;
        let pages = pages();
        if pages.end > MAX_PAGES {
            return None;
        }
        for page in pages {
            let to = match control.copies[page].load(SeqCst) {
                SKIPPED => continue,
                0 => {
                    let to = grow().filter(|&to| to < MAX_PAGES)?;
                    control.copies[to].store(SKIPPED, SeqCst);
                    control.copies[page].store(to as u16, SeqCst);
                    to
                }
                to => to.into(),
            };
            copy(page, to);
        }
        Some(())
    }

    /// The call is done, so what it changed stays. The host checks the time where a function or a
    /// loop starts, so with this inlined at a call's very end, it can't stop the call after it.
    #[inline(always)]
    pub fn keep() {
        if let Some(control) = control() {
            control.state.store(IDLE, SeqCst);
        }
    }
}
