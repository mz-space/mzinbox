package app

import (
	"sync"
)

// WaitBroker provides lightweight in-memory pub/sub notifications so long-poll
// endpoints (/api/inbox/{address}/wait and /api/me/inbox/wait) wake up in <10ms
// as soon as a matching message is saved, without database polling.
type WaitBroker struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func newWaitBroker() *WaitBroker {
	return &WaitBroker{subs: map[string]map[chan struct{}]struct{}{}}
}

// Subscribe registers a wake channel for key and returns an unsubscribe func.
func (b *WaitBroker) Subscribe(key string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	m := b.subs[key]
	if m == nil {
		m = map[chan struct{}]struct{}{}
		b.subs[key] = m
	}
	m[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if m := b.subs[key]; m != nil {
			delete(m, ch)
			if len(m) == 0 {
				delete(b.subs, key)
			}
		}
		b.mu.Unlock()
	}
}

// Publish wakes all waiters listening on key.
func (b *WaitBroker) Publish(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	for ch := range b.subs[key] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()
}
