package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nexckycort/personal-os/internal/config"
)

func TestDropInRoundTrip(t *testing.T) {
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	env := map[string]string{envDashPort: "9090", envDashRemote: "1", envDashCert: "/home/u/c.crt"}
	content, err := renderDropIn(env)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := dropInPath()
	if filepath.Dir(p) != filepath.Join(rt, "systemd", "user", "pc-dashboard.service.d") {
		t.Fatalf("drop-in must live in the runtime unit dir, got %s", p)
	}
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(content), 0o600)
	got := readDropIn()
	for k, v := range env {
		if got[k] != v {
			t.Errorf("%s: got %q want %q", k, got[k], v)
		}
	}
	if _, err := renderDropIn(map[string]string{envDashHost: "1.2.3.4\nExecStart=/bin/evil"}); err == nil {
		t.Fatal("newline injection accepted")
	}
}

func TestResolveDashOptions(t *testing.T) {
	dir := t.TempDir()
	app := &App{paths: config.ResolvePaths(), Config: filepath.Join(dir, "config.toml")}
	o, _, err := app.resolveDashOptions(nil, nil, func(k string) string { return map[string]string{envDashPort: "9191"}[k] })
	if err != nil || o.Port != 9191 || o.Host != "127.0.0.1" {
		t.Fatalf("o=%+v err=%v", o, err)
	}
	if _, _, err := app.resolveDashOptions(nil, nil, func(k string) string { return map[string]string{envDashRemote: "1"}[k] }); err == nil {
		t.Fatal("remote must require remote.enabled")
	}
	os.WriteFile(app.Config, []byte("[remote]\nenabled = true\n"), 0o600)
	if _, _, err := app.resolveDashOptions(nil, nil, func(k string) string { return map[string]string{envDashRemote: "1", envDashHost: "100.64.0.1"}[k] }); err == nil {
		t.Fatal("remote must require TLS")
	}
}
