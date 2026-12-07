package mcp

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nexckycort/personal-os/internal/client"
	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/daemon"
	"github.com/nexckycort/personal-os/internal/security"
)

// TestEndToEnd runs a real daemon core on a temp socket, with requests
// attributed to an MCP client, and drives the MCP server over in-memory
// transports.
func TestEndToEnd(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	paths := config.Paths{
		ConfigDir: filepath.Join(dir, "cfg"), ConfigFile: filepath.Join(dir, "cfg", "config.toml"),
		DataDir: filepath.Join(dir, "data"), Database: filepath.Join(dir, "data", "pos.db"),
		StateDir: filepath.Join(dir, "state"), CacheDir: filepath.Join(dir, "cache"), RuntimeDir: filepath.Join(dir, "rt"),
	}
	core, err := daemon.Build(ctx, daemon.Options{Paths: paths, Config: config.Default(), Log: quiet}, daemon.DefaultDeps())
	if err != nil {
		t.Fatal(err)
	}
	defer core.DB.Close()

	sockDir, err := os.MkdirTemp("/tmp", "pcmcp")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sock := filepath.Join(sockDir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	h := core.API.Handler()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := security.Identity{Kind: security.KindMCP, ID: "mcp:test", PID: os.Getpid(), UID: os.Getuid()}
		h.ServeHTTP(w, r.WithContext(security.WithIdentity(r.Context(), id)))
	})}
	go srv.Serve(ln)
	defer srv.Close()

	s := New(client.New(sock, time.Minute), quiet)
	cs := connect(t, s)

	lt, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range lt.Tools {
		names = append(names, tl.Name)
	}
	if !strings.Contains(strings.Join(names, ","), "system_memory") {
		t.Fatalf("system_memory missing from %v", names)
	}
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "system_memory", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	m, ok := res.StructuredContent.(map[string]any)
	if !ok || m["total_bytes"] == nil {
		t.Fatalf("structured content = %#v", res.StructuredContent)
	}
	// Invalid input is reported as a tool error, not a protocol error.
	res, err = cs.CallTool(ctx, &sdk.CallToolParams{Name: "system_memory", Arguments: map[string]any{"bogus": 1}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, "INVALID_INPUT") {
		t.Fatalf("invalid input: %v %+v", err, res)
	}
}
