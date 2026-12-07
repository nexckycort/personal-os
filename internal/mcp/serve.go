package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nexckycort/personal-os/internal/client"
)

func isUnavailable(err error) bool { return errors.Is(err, client.ErrDaemonUnavailable) }

// ServeStdio runs the MCP server on stdin/stdout. stdout is reserved for the
// protocol; log must write to stderr.
func ServeStdio(ctx context.Context, socket string, log *slog.Logger) error {
	// Per-call deadlines come from each action's timeout; the client-level
	// timeout only guards against a hung daemon.
	c := client.New(socket, 10*time.Minute)
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := c.Health(hctx); err != nil {
		return fmt.Errorf("cannot start MCP server: %w", err)
	}
	s := New(c, log)
	err := s.Run(ctx, &sdk.StdioTransport{}, 30*time.Second)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
