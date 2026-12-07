package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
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
	if _, ok := errors.AsType[*protocol.Error](err); ok {
		t.Fatal("unavailable must not be a protocol error")
	}
}
