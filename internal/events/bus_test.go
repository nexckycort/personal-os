package events

import (
	"sync"
	"testing"
	"time"
)

func TestSlowConsumerDoesNotBlock(t *testing.T) {
	b := New()
	slow := b.Subscribe(2)
	defer slow.Close()
	fast := b.Subscribe(1000)
	defer fast.Close()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			b.Publish("x.y", i)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publisher blocked by slow consumer")
	}
	if slow.Dropped() != 498 {
		t.Fatalf("dropped %d", slow.Dropped())
	}
	if len(fast.C) != 500 {
		t.Fatalf("fast got %d", len(fast.C))
	}
}

func TestFilters(t *testing.T) {
	b := New()
	s := b.Subscribe(10, "task.*", "audio.volume.changed")
	defer s.Close()
	for _, e := range []string{"task.started", "taskx.y", "audio.volume.changed", "audio.mute", "task"} {
		b.Publish(e, nil)
	}
	var got []string
	for len(s.C) > 0 {
		got = append(got, (<-s.C).Type)
	}
	if len(got) != 2 || got[0] != "task.started" || got[1] != "audio.volume.changed" {
		t.Fatalf("got %v", got)
	}
	if b.Subscribers("task.progress") != 1 || b.Subscribers("network.up") != 0 {
		t.Fatal("subscriber count")
	}
}

func TestConcurrentCloseAndPublish(t *testing.T) {
	b := New()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		s := b.Subscribe(1)
		wg.Add(2)
		go func() { defer wg.Done(); b.Publish("a.b", nil) }()
		go func() { defer wg.Done(); s.Close(); s.Close() }()
	}
	wg.Wait()
	if b.Subscribers("*") != 0 {
		t.Fatal("leaked subscriptions")
	}
}
