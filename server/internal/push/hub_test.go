package push

import (
	"testing"
	"time"
)

func TestHubRouting(t *testing.T) {
	h := New()
	a := h.Subscribe([]string{Key("app", "DEV", "default", "application")})
	b := h.Subscribe([]string{Key("app", "PRO", "default", "application")})
	if h.Count() != 2 {
		t.Fatal("count")
	}
	h.Publish(Event{Key: Key("app", "DEV", "default", "application")})
	select {
	case <-a.C:
	case <-time.After(time.Second):
		t.Fatal("subscriber not notified")
	}
	select {
	case <-b.C:
		t.Fatal("wrong subscriber notified")
	default:
	}
	a.Close()
	b.Close()
	if h.Count() != 0 {
		t.Fatal("close did not unsubscribe")
	}
	// a full buffer never blocks the publisher
	c := h.Subscribe([]string{"k"})
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			h.Publish(Event{Key: "k"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publish blocked")
	}
	c.Close()
}
