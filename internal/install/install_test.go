package install

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/config"
)

func TestInstallUpgradeUninstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(k, "")
	}
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	self := filepath.Join(home, "build", "pc")
	os.MkdirAll(filepath.Dir(self), 0o755)
	os.WriteFile(self, []byte("v1"), 0o755)

	var calls []string
	active := map[string]string{}
	bin, units := DefaultLocations("")
	in := &Installer{
		Paths: config.ResolvePaths(), BinPath: bin, UnitDir: units, Self: self, Out: io.Discard,
		Systemctl: func(_ context.Context, args ...string) (string, error) {
			calls = append(calls, strings.Join(args, " "))
			if args[0] == "is-active" {
				return active[args[1]], nil
			}
			return "", nil
		},
	}
	ctx := context.Background()
	if err := in.Install(ctx, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bin); string(b) != "v1" {
		t.Fatal("binary not installed")
	}
	for _, u := range Units {
		b, err := os.ReadFile(filepath.Join(units, u))
		if err != nil || !strings.Contains(string(b), "%h/.local/bin/pc") {
			t.Fatalf("unit %s: %v", u, err)
		}
	}
	if strings.Join(calls, ";") != "daemon-reload" {
		t.Fatalf("calls without --enable: %v", calls)
	}
	if st, _ := os.Stat(in.Paths.DataDir); st == nil || st.Mode().Perm() != 0o700 {
		t.Fatal("data dir not private")
	}

	calls = nil
	if err := in.Install(ctx, true); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ";") != "daemon-reload;enable pc-daemon.service" {
		t.Fatalf("enable calls: %v", calls)
	}

	// Upgrade restarts only active services.
	os.WriteFile(self, []byte("v2"), 0o755)
	active["pc-daemon.service"] = "active"
	calls = nil
	if err := in.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bin); string(b) != "v2" {
		t.Fatal("binary not upgraded")
	}
	joined := strings.Join(calls, ";")
	if !strings.Contains(joined, "restart pc-daemon.service") || strings.Contains(joined, "restart pc-dashboard.service") {
		t.Fatalf("upgrade calls: %v", calls)
	}
	// Replace writes a downloaded binary and restarts active services.
	calls = nil
	if err := in.Replace(ctx, []byte("v3"), "v0.0.3"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bin); string(b) != "v3" {
		t.Fatal("binary not replaced")
	}
	if joined := strings.Join(calls, ";"); !strings.Contains(joined, "restart pc-daemon.service") {
		t.Fatalf("replace calls: %v", calls)
	}
	// Upgrading from the installed binary itself is refused.
	in2 := *in
	in2.Self = bin
	if err := in2.Upgrade(ctx); err == nil {
		t.Fatal("self-upgrade accepted")
	}

	os.WriteFile(filepath.Join(in.Paths.DataDir, "personal-os.db"), []byte("x"), 0o600)
	if err := in.Uninstall(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatal("binary kept")
	}
	if _, err := os.Stat(filepath.Join(in.Paths.DataDir, "personal-os.db")); err != nil {
		t.Fatal("data removed without --purge")
	}
	if err := in.Uninstall(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(in.Paths.DataDir); !os.IsNotExist(err) {
		t.Fatal("purge kept data")
	}
}

func TestRenderUnitPrefix(t *testing.T) {
	u := RenderUnit([]byte("ExecStart=%h/.local/bin/pc daemon serve"), "/opt/bin/pc")
	if string(u) != "ExecStart=/opt/bin/pc daemon serve" {
		t.Fatal(string(u))
	}
}
