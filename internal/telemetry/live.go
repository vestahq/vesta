package telemetry

import (
	"slices"
	"sync"
	"time"
)

// InFlight is a request an engine is serving now: it has no Request record yet, since one is written when it ends.
type InFlight struct {
	At         time.Time
	Client     string
	Deployment string
	Session    string // the Harness session and its folder, as in Request
	Cwd        string
}

// Live keeps the requests in flight, so load they cause is not taken for another program's until they end. The zero
// value is ready to use, and a nil *Live keeps nothing.
type Live struct {
	mu   sync.Mutex
	next int64
	open map[int64]InFlight
}

// Begin adds o and returns the func that takes it out again.
func (l *Live) Begin(o InFlight) (end func()) {
	if l == nil {
		return func() {}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open == nil {
		l.open = map[int64]InFlight{}
	}
	id := l.next
	l.next++
	l.open[id] = o
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.open, id)
	}
}

// List returns the requests in flight, oldest first.
func (l *Live) List() []InFlight {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]InFlight, 0, len(l.open))
	for _, o := range l.open {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b InFlight) int { return a.At.Compare(b.At) })
	return out
}
