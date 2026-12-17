// Package ratelimit provides an in-memory fixed-window rate limiter keyed by
// arbitrary string buckets (client IP, user ID, API key, etc.).
package ratelimit

import (
	"sync"
	"time"
)

// Limiter is a fixed-window counter per key.
type Limiter struct {
	mu sync.Mutex
	m  map[string]*window
}

type window struct {
	start time.Time
	n     int
}

// New starts a limiter that periodically evicts idle keys.
func New() *Limiter {
	l := &Limiter{m: map[string]*window{}}
	go func() {
		for range time.Tick(10 * time.Minute) {
			l.mu.Lock()
			for k, w := range l.m {
				if time.Since(w.start) > 2*time.Hour {
					delete(l.m, k)
				}
			}
			l.mu.Unlock()
		}
	}()
	return l
}

// Peek reports whether key is still within max per per, without counting.
func (l *Limiter) Peek(key string, max int, per time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.m[key]
	return w == nil || time.Since(w.start) > per || w.n < max
}

// Allow counts one hit for key and reports whether it is within max per per.
func (l *Limiter) Allow(key string, max int, per time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.m[key]
	if w == nil || time.Since(w.start) > per {
		w = &window{start: time.Now()}
		l.m[key] = w
	}
	w.n++
	return w.n <= max
}
