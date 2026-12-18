// Package push is the in-process fan-out of release events to watchers.
// Publishing a release notifies subscribers in the same goroutine that
// committed it, so push latency is the network round trip, not a DB scan.
package push

import "sync"

// Event says a namespace (identified by Key) has a new release state.
type Event struct {
	Key       string `json:"-"`
	App       string `json:"app"`
	Env       string `json:"env"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
}

// Key builds the hub key for a namespace.
func Key(app, env, cluster, ns string) string {
	return app + "\x00" + env + "\x00" + cluster + "\x00" + ns
}

// Hub routes events to subscriptions.
type Hub struct {
	mu   sync.RWMutex
	subs map[string]map[*Sub]struct{}
	n    int
}

// Sub is one watcher's subscription.
type Sub struct {
	C    chan Event
	keys []string
	hub  *Hub
	once sync.Once
}

// New returns an empty hub.
func New() *Hub { return &Hub{subs: map[string]map[*Sub]struct{}{}} }

// Subscribe registers interest in a set of keys.
func (h *Hub) Subscribe(keys []string) *Sub {
	s := &Sub{C: make(chan Event, 64), keys: keys, hub: h}
	h.mu.Lock()
	for _, k := range keys {
		m := h.subs[k]
		if m == nil {
			m = map[*Sub]struct{}{}
			h.subs[k] = m
		}
		m[s] = struct{}{}
	}
	h.n++
	h.mu.Unlock()
	return s
}

// Close removes the subscription.
func (s *Sub) Close() {
	s.once.Do(func() {
		h := s.hub
		h.mu.Lock()
		for _, k := range s.keys {
			if m := h.subs[k]; m != nil {
				delete(m, s)
				if len(m) == 0 {
					delete(h.subs, k)
				}
			}
		}
		h.n--
		h.mu.Unlock()
	})
}

// Publish delivers an event to every subscriber of its key. A subscriber
// whose buffer is full gets the event dropped; it will still converge
// because watchers recompute full state on each event they do receive and
// clients re-sync on reconnect.
func (h *Hub) Publish(e Event) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for s := range h.subs[e.Key] {
		select {
		case s.C <- e:
			n++
		default:
		}
	}
	return n
}

// Count returns the number of live subscriptions.
func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.n
}

// PublishAll wakes every subscriber once, e.g. after a replica lost touch
// with the others and may have missed events. Watchers recompute their
// full state on any event, so the event's contents do not matter.
func (h *Hub) PublishAll(kind string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	woken := map[*Sub]bool{}
	for _, m := range h.subs {
		for s := range m {
			if woken[s] {
				continue
			}
			woken[s] = true
			select {
			case s.C <- Event{Kind: kind}:
			default:
			}
		}
	}
	return len(woken)
}
