package mcp

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	c := startServer(t, New(client.New(sock, time.Minute), quiet))
	c.initialize()

	var names []string
	for _, tl := range c.listTools() {
		names = append(names, tl.Name)
	}
	if !strings.Contains(strings.Join(names, ","), "system_memory") {
		t.Fatalf("system_memory missing from %v", names)
	}
	res := c.callTool("system_memory", map[string]any{})
	if res.IsError {
		t.Fatalf("call: %+v", res)
	}
	var m map[string]any
	if err := json.Unmarshal(res.StructuredContent, &m); err != nil || m["total_bytes"] == nil {
		t.Fatalf("structured content = %s", res.StructuredContent)
	}
	// Invalid input is reported as a tool error, not a protocol error.
	res = c.callTool("system_memory", map[string]any{"bogus": 1})
	if !res.IsError || !strings.Contains(res.Content[0].Text, "INVALID_INPUT") {
		t.Fatalf("invalid input: %+v", res)
	}
}
