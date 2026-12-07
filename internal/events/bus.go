// Package events implements the daemon's in-process event bus.
//
// Publishing never blocks: every subscriber has a bounded buffer and events
// are dropped for subscribers that fall behind (the drop count is tracked).
package events

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Bus is a thread-safe publish/subscribe hub.
type Bus struct {
	mu     sync.RWMutex
	subs   map[uint64]*Subscription
	nextID atomic.Uint64
	seq    atomic.Uint64
	now    func() time.Time
}

// New returns an empty bus.
func New() *Bus {
	return &Bus{subs: map[uint64]*Subscription{}, now: time.Now}
}

// Subscription receives matching events on C.
type Subscription struct {
	C       <-chan protocol.Event
	ch      chan protocol.Event
	filters []string
	dropped atomic.Uint64
	bus     *Bus
	id      uint64
	once    sync.Once
}

// Dropped returns how many events were dropped for this subscriber.
func (s *Subscription) Dropped() uint64 { return s.dropped.Load() }

// Close unsubscribes and closes C. Safe to call multiple times.
func (s *Subscription) Close() {
	s.once.Do(func() {
		s.bus.mu.Lock()
		delete(s.bus.subs, s.id)
		s.bus.mu.Unlock()
		close(s.ch)
	})
}

// Subscribe registers a subscriber. Filters match exact types or prefixes
// ending in ".*" (e.g. "task.*"); no filters means all events.
func (b *Bus) Subscribe(buffer int, filters ...string) *Subscription {
	if buffer <= 0 {
		buffer = 64
	}
	ch := make(chan protocol.Event, buffer)
	s := &Subscription{C: ch, ch: ch, filters: filters, bus: b, id: b.nextID.Add(1)}
	b.mu.Lock()
	b.subs[s.id] = s
	b.mu.Unlock()
	return s
}

// Subscribers returns the number of active subscribers (used to avoid work
// such as telemetry sampling when nobody listens).
func (b *Bus) Subscribers(eventType string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	n := 0
	for _, s := range b.subs {
		if s.matches(eventType) {
			n++
		}
	}
	return n
}

func (s *Subscription) matches(t string) bool {
	if len(s.filters) == 0 {
		return true
	}
	for _, f := range s.filters {
		if f == t || f == "*" {
			return true
		}
		if p, ok := strings.CutSuffix(f, ".*"); ok && strings.HasPrefix(t, p+".") {
			return true
		}
	}
	return false
}

// Publish delivers an event to all matching subscribers without blocking.
func (b *Bus) Publish(eventType string, data any) {
	var raw json.RawMessage
	if data != nil {
		if r, ok := data.(json.RawMessage); ok {
			raw = r
		} else if bs, err := json.Marshal(data); err == nil {
			raw = bs
		}
	}
	ev := protocol.Event{
		ID:   strconv.FormatUint(b.seq.Add(1), 10),
		Type: eventType,
		Time: b.now().UTC(),
		Data: raw,
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, s := range b.subs {
		if !s.matches(eventType) {
			continue
		}
		select {
		case s.ch <- ev:
		default:
			s.dropped.Add(1)
		}
	}
}
