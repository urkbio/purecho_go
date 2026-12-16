package web

import (
	"sync"
	"time"
)

const (
	loginWindow       = 5 * time.Minute
	maxLoginAttempts  = 5
	maxActiveLogins   = 2
	maxLoginAddresses = 4096
)

type loginAttemptWindow struct {
	attempts int
	expires  time.Time
}

type loginLimiter struct {
	mu        sync.Mutex
	windows   map[string]*loginAttemptWindow
	active    int
	nextSweep time.Time
}

// reserve counts attempts before password hashing starts, including requests
// already in progress. The caller must finish each successful reservation.
func (l *loginLimiter) reserve(address string, now time.Time) (finish func(bool), retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active >= maxActiveLogins {
		return nil, time.Second
	}
	if l.windows == nil {
		l.windows = make(map[string]*loginAttemptWindow)
	}
	if !now.Before(l.nextSweep) {
		for addr, window := range l.windows {
			if !now.Before(window.expires) {
				delete(l.windows, addr)
			}
		}
		l.nextSweep = now.Add(time.Minute)
	}
	window := l.windows[address]
	if window != nil && !now.Before(window.expires) {
		delete(l.windows, address)
		window = nil
	}
	if window == nil {
		if len(l.windows) >= maxLoginAddresses {
			return nil, time.Minute
		}
		window = &loginAttemptWindow{expires: now.Add(loginWindow)}
		l.windows[address] = window
	}
	if window.attempts >= maxLoginAttempts {
		return nil, window.expires.Sub(now)
	}
	window.attempts++
	l.active++
	return func(success bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.active--
		if success && l.windows[address] == window {
			delete(l.windows, address)
		}
	}, 0
}
