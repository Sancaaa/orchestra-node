package web

import (
	"sync"
	"time"
)

const (
	freeAttempts = 3                // wrong passwords allowed before any delay
	maxPenalty   = 15 * time.Minute // the delay never grows beyond this
	forgetAfter  = time.Hour        // a key with no failures for this long starts fresh
	maxTracked   = 1000             // when the table is this big, drop entries that expired
)

// loginLimiter slows down password guessing, per key: the client address for a
// login, and "user:<name>" for the password re-check on token, kubeconfig and
// worker script, so a stolen session cannot be used to guess the password
// there. Copied from infra manager (OD-08). Lives in memory; a restart starts
// fresh.
type loginLimiter struct {
	mu    sync.Mutex
	byKey map[string]*failures
	now   func() time.Time // field so tests can move the clock instead of sleeping
}

type failures struct {
	count int
	last  time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{byKey: make(map[string]*failures), now: time.Now}
}

// penalty is how long to wait after the count-th wrong password in a row:
// nothing for the first 3, then 1 s, 2 s, 4 s, ... up to 15 minutes.
func penalty(count int) time.Duration {
	if count <= freeAttempts {
		return 0
	}
	shift := count - freeAttempts - 1
	if shift >= 10 { // 1<<10 s is already above the cap, and a bigger shift could overflow
		return maxPenalty
	}
	return min(time.Second<<shift, maxPenalty)
}

// begin says how long this key must still wait (0: it may try now). When it
// may try, the attempt is counted as a failure at once, before the password is
// checked, and a successful check undoes it with reset.
func (l *loginLimiter) begin(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if wait := l.waitLocked(key); wait > 0 {
		return wait
	}
	l.failLocked(key)
	return 0
}

func (l *loginLimiter) waitLocked(key string) time.Duration {
	f, ok := l.byKey[key]
	if !ok {
		return 0
	}
	now := l.now()
	if now.Sub(f.last) > forgetAfter {
		delete(l.byKey, key)
		return 0
	}
	return max(0, f.last.Add(penalty(f.count)).Sub(now))
}

func (l *loginLimiter) failLocked(key string) {
	now := l.now()
	f := l.byKey[key]
	if f == nil || now.Sub(f.last) > forgetAfter {
		if f == nil && len(l.byKey) >= maxTracked {
			l.evictLocked(now)
		}
		f = &failures{}
		l.byKey[key] = f
	}
	f.count++
	f.last = now
}

// evictLocked keeps byKey strictly bounded to maxTracked entries by pruning
// expired keys first and, if still full, evicting the oldest entry.
func (l *loginLimiter) evictLocked(now time.Time) {
	for k, entry := range l.byKey {
		if now.Sub(entry.last) > forgetAfter {
			delete(l.byKey, k)
		}
	}
	for len(l.byKey) >= maxTracked {
		var oldestKey string
		var oldestTime time.Time
		for k, entry := range l.byKey {
			if oldestTime.IsZero() || entry.last.Before(oldestTime) {
				oldestKey, oldestTime = k, entry.last
			}
		}
		delete(l.byKey, oldestKey)
	}
}

// reset forgets a key after a successful password check.
func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.byKey, key)
}
