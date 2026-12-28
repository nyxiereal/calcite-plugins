//! Proximity speech makes the same vibration as eating, at most twice a second per speaker.

use std::{
    cell::RefCell,
    time::{Duration, Instant},
};

use opus_decoder::OpusDecoder;

use crate::abi::{self, Ctx};

#[derive(Default)]
pub struct Activation {
    last: Option<Instant>,
}

impl Activation {
    /// Called on the voice thread after checking that the player may speak in proximity chat.
    pub fn heard(&mut self, now: Instant, opus: &[u8], threshold_db: f64) -> bool {
        if opus.is_empty() || self.last.is_some_and(|last| now.saturating_duration_since(last) < Duration::from_millis(500)) {
            return false;
        }

        // Reset between packets so one speaker's audio never carries into another's.
        thread_local! {
            static DECODER: RefCell<OpusDecoder> = RefCell::new(OpusDecoder::new(48_000, 1).unwrap());
        }
        let loud = DECODER.with_borrow_mut(|decoder| {
            decoder.reset();
            let mut pcm = [0; OpusDecoder::MAX_FRAME_SIZE_48K];
            decoder.decode(opus, &mut pcm, false).is_ok_and(|len| audible(&pcm[..len], threshold_db))
        });
        if loud {
            self.last = Some(now);
        }
        loud
    }
}

fn audible(samples: &[i16], threshold_db: f64) -> bool {
    // Plasmo compares each 50-sample window against the energy of the whole frame.
    let threshold = f64::from(i16::MAX).powi(2) * samples.len() as f64 * 10f64.powf(threshold_db / 10.0);
    samples.chunks(50).any(|window| window.iter().map(|&s| i64::from(s).pow(2)).sum::<i64>() as f64 >= threshold)
}

/// Calcite handles wool, sensor calibration and warden targeting on the game thread.
pub fn emit(ctx: Ctx, player: u64, event: &str, sneaking: bool) -> abi::Result<()> {
    ctx.player_game_event(player, event, sneaking)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn threshold_uses_each_window_and_the_full_packet_length() {
        assert!(!audible(&[1036; 50], -30.));
        assert!(audible(&[1037; 50], -30.));
        let mut frame = [1037; 960];
        assert!(!audible(&frame, -30.));
        frame[150..200].fill(-4600);
        assert!(audible(&frame, -30.));
    }

    #[test]
    fn only_audible_packets_start_the_speakers_cooldown() {
        // 20 ms of a 440 Hz tone encoded with libopus at 8 kbit/s.
        let tone = [8, 132, 228, 117, 190, 203, 167, 130, 233, 201, 158, 1, 180, 163, 190, 226, 245, 159, 224, 20, 156, 23, 179, 234, 72];
        let now = Instant::now();
        let mut speaker = Activation::default();
        assert!(!speaker.heard(now, &[], -30.));
        assert!(!speaker.heard(now, &[0xff], -30.));
        assert!(!speaker.heard(now, &[0xf8, 0xff, 0xfe], -30.));
        assert!(speaker.heard(now, &tone, -30.));
        assert!(!speaker.heard(now + Duration::from_millis(499), &tone, -30.));
        let mut other = Activation::default();
        assert!(!other.heard(now, &[0xf8, 0xff, 0xfe], -30.));
        assert!(other.heard(now, &tone, -30.));
        assert!(speaker.heard(now + Duration::from_millis(500), &tone, -30.));
    }
}
