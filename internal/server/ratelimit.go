package server

import (
	"math"
	"sync"
	"time"
)

// retryAfterSeconds converts a wait duration to whole seconds, rounded up and
// never below 1.
func retryAfterSeconds(d time.Duration) int {
	sec := int(math.Ceil(d.Seconds()))
	if sec < 1 {
		sec = 1
	}
	return sec
}

// loginLimiter is an in-memory, per-key failure counter for the login
// endpoint. After LoginMaxFailures failures within LoginFailureWindow the key
// is locked for LoginLockDuration; while locked, even a correct password is
// rejected with 429. The clock is injectable so tests never sleep.
type loginLimiter struct {
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]*loginEntry
}

type loginEntry struct {
	failures    []time.Time
	lockedUntil time.Time
}

func newLoginLimiter(now func() time.Time) *loginLimiter {
	return &loginLimiter{now: now, entries: make(map[string]*loginEntry)}
}

func pruneFailures(failures []time.Time, cutoff time.Time) []time.Time {
	kept := failures[:0]
	for _, t := range failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}

// check reports whether key is locked right now and, if so, the whole seconds
// until the lock expires. Expired locks and stale entries are cleaned up.
func (l *loginLimiter) check(key string) (locked bool, retryAfterSec int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e == nil {
		return false, 0
	}
	now := l.now()
	if !e.lockedUntil.IsZero() {
		if now.Before(e.lockedUntil) {
			return true, retryAfterSeconds(e.lockedUntil.Sub(now))
		}
		// Lock expired: start from a clean slate.
		delete(l.entries, key)
		return false, 0
	}
	e.failures = pruneFailures(e.failures, now.Add(-LoginFailureWindow))
	if len(e.failures) == 0 {
		delete(l.entries, key)
	}
	return false, 0
}

// fail records a failed login attempt and locks the key once the threshold is
// reached. It is a no-op when the key is already locked.
func (l *loginLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	e := l.entries[key]
	if e == nil {
		e = &loginEntry{}
		l.entries[key] = e
	}
	if !e.lockedUntil.IsZero() {
		if now.Before(e.lockedUntil) {
			return
		}
		e.lockedUntil = time.Time{}
		e.failures = nil
	}
	e.failures = append(pruneFailures(e.failures, now.Add(-LoginFailureWindow)), now)
	if len(e.failures) >= LoginMaxFailures {
		e.lockedUntil = now.Add(LoginLockDuration)
		e.failures = nil
	}
	// Bound memory under username-spraying attempts.
	if len(l.entries) > 4096 {
		cutoff := now.Add(-LoginFailureWindow)
		for k, ent := range l.entries {
			if k == key {
				continue
			}
			if !ent.lockedUntil.IsZero() && now.Before(ent.lockedUntil) {
				continue
			}
			ent.failures = pruneFailures(ent.failures, cutoff)
			if len(ent.failures) == 0 {
				delete(l.entries, k)
			}
		}
	}
}

// reset clears the failure state for a key (successful login).
func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// rateLimiter is a per-key sliding-window counter. Chat messages use
// MessageRateLimit events per MessageRateWindow; the clock is injectable.
type rateLimiter struct {
	now    func() time.Time
	mu     sync.Mutex
	events map[string][]time.Time
}

func newRateLimiter(now func() time.Time) *rateLimiter {
	return &rateLimiter{now: now, events: make(map[string][]time.Time)}
}

// allow records an event for key when fewer than limit events happened within
// window. When rejected it returns (false, retryAfterSec) without consuming
// quota.
func (l *rateLimiter) allow(key string, limit int, window time.Duration) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-window)
	kept := pruneFailures(l.events[key], cutoff)
	if len(kept) == 0 {
		kept = nil
	}
	if len(kept) >= limit {
		if len(kept) > 0 {
			l.events[key] = kept
		}
		retry := 1
		if len(kept) > 0 {
			retry = retryAfterSeconds(kept[0].Add(window).Sub(now))
		}
		return false, retry
	}
	kept = append(kept, now)
	l.events[key] = kept
	if len(l.events) > 4096 {
		for k, ev := range l.events {
			if k == key {
				continue
			}
			ev = pruneFailures(ev, cutoff)
			if len(ev) == 0 {
				delete(l.events, k)
			} else {
				l.events[k] = ev
			}
		}
	}
	return true, 0
}

// blocked reports whether key already has at least limit events inside window,
// without recording anything. retryAfterSec is the time until the oldest
// counted event leaves the window. Used for failure counters where only
// failures are recorded (key login).
func (l *rateLimiter) blocked(key string, limit int, window time.Duration) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	kept := pruneFailures(l.events[key], now.Add(-window))
	if len(kept) == 0 {
		delete(l.events, key)
		return false, 0
	}
	l.events[key] = kept
	if len(kept) < limit {
		return false, 0
	}
	return true, retryAfterSeconds(kept[0].Add(window).Sub(now))
}

// record adds one event for key (sliding-window failure log).
func (l *rateLimiter) record(key string, window time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-window)
	kept := pruneFailures(l.events[key], cutoff)
	l.events[key] = append(kept, now)
	if len(l.events) > 4096 {
		for k, ev := range l.events {
			if k == key {
				continue
			}
			ev = pruneFailures(ev, cutoff)
			if len(ev) == 0 {
				delete(l.events, k)
			} else {
				l.events[k] = ev
			}
		}
	}
}

// reset clears all recorded events for key (successful login).
func (l *rateLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.events, key)
}
