// Tiny sleepy executable used by the selftest fixture: stays alive for ~2.5 s so the
// loader-mode game-process monitor can observe a real game process (contract §8.6).
use std::thread::sleep;
use std::time::Duration;

fn main() {
    let ms: u64 = std::env::args()
        .nth(1)
        .and_then(|s| s.parse().ok())
        .unwrap_or(2500);
    sleep(Duration::from_millis(ms));
}
