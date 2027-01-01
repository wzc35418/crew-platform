import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TIP_DELAY_MS, TipTimer } from './infotip';

describe('InfoTip timing (3 s hover delay, contract §8.3)', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('uses a 3000 ms delay constant', () => {
    expect(TIP_DELAY_MS).toBe(3000);
  });

  it('shows only after the pointer has rested for 3000 ms', () => {
    const onShow = vi.fn();
    const timer = new TipTimer(onShow);
    timer.enter();
    expect(timer.pending).toBe(true);
    vi.advanceTimersByTime(2999);
    expect(onShow).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onShow).toHaveBeenCalledTimes(1);
    expect(timer.pending).toBe(false);
  });

  it('hides (cancels) when the pointer leaves before the delay elapses', () => {
    const onShow = vi.fn();
    const timer = new TipTimer(onShow);
    timer.enter();
    vi.advanceTimersByTime(2000);
    timer.leave();
    expect(timer.pending).toBe(false);
    vi.advanceTimersByTime(10000);
    expect(onShow).not.toHaveBeenCalled();
  });

  it('restarts the countdown when the pointer re-enters', () => {
    const onShow = vi.fn();
    const timer = new TipTimer(onShow);
    timer.enter();
    vi.advanceTimersByTime(2500);
    timer.enter(); // re-enter restarts the 3 s window
    vi.advanceTimersByTime(2999);
    expect(onShow).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onShow).toHaveBeenCalledTimes(1);
  });

  it('honours a custom delay', () => {
    const onShow = vi.fn();
    const timer = new TipTimer(onShow, 10);
    timer.enter();
    vi.advanceTimersByTime(9);
    expect(onShow).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onShow).toHaveBeenCalledTimes(1);
  });

  it('does not fire after leave even if the timer callback already ran', () => {
    const onShow = vi.fn();
    const timer = new TipTimer(onShow);
    timer.enter();
    vi.advanceTimersByTime(3000);
    timer.leave();
    timer.cancel();
    expect(onShow).toHaveBeenCalledTimes(1);
  });
});
