/**
 * Hover tooltip timing (contract §8.3): an InfoTip shows only after the pointer has
 * rested on the element for 3000 ms and hides as soon as it leaves / focus is lost.
 * Kept as a tiny timer state machine so it can be unit-tested with fake timers.
 */
export const TIP_DELAY_MS = 3000;

export class TipTimer {
  private handle: ReturnType<typeof setTimeout> | null = null;

  constructor(
    private readonly onShow: () => void,
    private readonly delayMs: number = TIP_DELAY_MS,
  ) {}

  /** Pointer/focus entered: start (or restart) the countdown. */
  enter(): void {
    this.cancel();
    this.handle = setTimeout(() => {
      this.handle = null;
      this.onShow();
    }, this.delayMs);
  }

  /** Pointer/focus left: cancel a pending countdown. */
  leave(): void {
    this.cancel();
  }

  cancel(): void {
    if (this.handle !== null) {
      clearTimeout(this.handle);
      this.handle = null;
    }
  }

  /** True while a countdown is pending (tooltip not shown yet). */
  get pending(): boolean {
    return this.handle !== null;
  }
}
