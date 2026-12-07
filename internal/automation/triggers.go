package automation

import (
	"context"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// HandleEvent starts event-triggered automations with debounce and rate
// limiting. Only enabled automations are considered.
func (e *Engine) HandleEvent(ctx context.Context, ev protocol.Event) {
	for _, p := range forbiddenEventPrefixes {
		if strings.HasPrefix(ev.Type, p) {
			return
		}
	}
	now := time.Now()
	e.mu.Lock()
	var toRun []string
	for name, c := range e.cache {
		if !c.enabled {
			continue
		}
		for _, t := range c.def.Triggers {
			if t.Type != "event" || !EventMatches(t.Event, ev.Type) {
				continue
			}
			deb := DefaultDebounce
			if t.Debounce != "" {
				deb, _ = time.ParseDuration(t.Debounce)
			}
			if now.Sub(e.lastEvent[name]) < deb {
				break
			}
			recent := e.eventRuns[name][:0]
			for _, ts := range e.eventRuns[name] {
				if now.Sub(ts) < time.Minute {
					recent = append(recent, ts)
				}
			}
			e.eventRuns[name] = recent
			if len(recent) >= MaxEventRuns {
				if e.Log != nil {
					e.Log.Warn("automation event rate limit reached", "automation", name, "event", ev.Type)
				}
				break
			}
			e.lastEvent[name] = now
			e.eventRuns[name] = append(e.eventRuns[name], now)
			toRun = append(toRun, name)
			break
		}
	}
	e.mu.Unlock()
	for _, name := range toRun {
		go func() {
			if _, err := e.Run(ctx, name, RunOptions{Trigger: "event:" + ev.Type}); err != nil && e.Log != nil {
				e.Log.Warn("event-triggered automation failed", "automation", name, "event", ev.Type, "err", err)
			}
		}()
	}
}

// ListenEvents subscribes to the bus until ctx ends.
func (e *Engine) ListenEvents(ctx context.Context) {
	if e.Bus == nil {
		return
	}
	sub := e.Bus.Subscribe(256)
	go func() {
		defer sub.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-sub.C:
				if !ok {
					return
				}
				e.HandleEvent(ctx, ev)
			}
		}
	}()
}

// ScheduledRun adapts Run for the scheduler. Scheduled runs only happen
// while the automation is enabled.
func (e *Engine) ScheduledRun(ctx context.Context, name, trigger string) error {
	e.mu.Lock()
	c, ok := e.cache[name]
	e.mu.Unlock()
	if !ok || !c.enabled {
		return nil
	}
	_, err := e.Run(ctx, name, RunOptions{Trigger: trigger})
	return err
}
