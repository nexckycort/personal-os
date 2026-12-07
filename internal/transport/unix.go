// Package transport provides the Unix Domain Socket listener and dialer used
// for HTTP between the daemon and its local clients.
package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// MaxSocketPath is sizeof(sockaddr_un.sun_path) on Linux.
const MaxSocketPath = 108

// ErrDaemonRunning is returned when another daemon owns the socket.
var ErrDaemonRunning = errors.New("another daemon is already listening on the socket")

// Listen creates a private Unix socket at path. A stale socket file (left by
// a crashed daemon) is detected by dialing it and removed; a live one makes
// Listen fail with ErrDaemonRunning.
func Listen(path string) (net.Listener, error) {
	return ListenContext(context.Background(), path)
}

// ListenContext is Listen with a context bounding the stale-socket probe and
// the bind.
func ListenContext(ctx context.Context, path string) (net.Listener, error) {
	if len(path) >= MaxSocketPath {
		return nil, fmt.Errorf("socket path is %d bytes; Unix sockets are limited to %d", len(path), MaxSocketPath-1)
	}
	// Create the parent directory private if missing. Existing directories
	// are not modified (a custom --socket may live in a shared directory);
	// the socket file itself is always 0600.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		d := net.Dialer{Timeout: 500 * time.Millisecond}
		c, derr := d.DialContext(ctx, "unix", path)
		if derr == nil {
			_ = c.Close()
			return nil, ErrDaemonRunning
		}
		if !errors.Is(derr, syscall.ECONNREFUSED) && !errors.Is(derr, syscall.ENOENT) {
			return nil, fmt.Errorf("probe existing socket: %w", derr)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale socket: %w", err)
		}
	}
	// Restrictive umask window: the socket is created 0600.
	old := syscall.Umask(0o177)
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = l.Close()
		return nil, err
	}
	l.(*net.UnixListener).SetUnlinkOnClose(true)
	return l, nil
}

// Dialer returns a DialContext function that always connects to path.
func Dialer(path string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return d.DialContext(ctx, "unix", path)
	}
}
