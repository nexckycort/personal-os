package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"personal-os/internal/protocol"
)

func TestUnavailable(t *testing.T) {
	c := New("/tmp/pc-does-not-exist.sock", time.Second)
	_, err := c.Health(context.Background())
	if !errors.Is(err, ErrDaemonUnavailable) {
		t.Fatalf("got %v", err)
	}
	var ue *UnavailableError
	if !errors.As(err, &ue) || ue.Socket == "" {
		t.Fatal("missing socket in error")
	}
	if err := c.Call(context.Background(), "system.uptime", nil, nil); !errors.Is(err, ErrDaemonUnavailable) {
		t.Fatalf("call: %v", err)
	}
	var pe *protocol.Error
	if errors.As(err, &pe) {
		t.Fatal("unavailable must not be a protocol error")
	}
}
