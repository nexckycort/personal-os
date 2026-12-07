package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestDefaultsValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Dashboard.Host != "127.0.0.1" || c.Dashboard.Port != 8080 || c.Dashboard.Autostart || c.Remote.Enabled {
		t.Fatalf("dashboard defaults: %+v", c.Dashboard)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "missing.toml")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "c.toml")
	os.WriteFile(p, []byte("[telemetry]\ninterval = \"5s\"\nretention = \"3d\"\n"), 0o600)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Telemetry.Interval.Duration != 5*time.Second || c.Telemetry.Retention.Duration != 72*time.Hour {
		t.Fatalf("%+v", c.Telemetry)
	}
	for name, body := range map[string]string{
		"unknown key": "[daemon]\nbogus = 1\n",
		"wildcard":    "[dashboard]\nhost = \"0.0.0.0\"\n",
		"bad port":    "[dashboard]\nport = 70000\n",
		"bad dur":     "[telemetry]\ninterval = \"xd\"\n",
		"tiny":        "[telemetry]\ninterval = \"1ms\"\n",
	} {
		os.WriteFile(p, []byte(body), 0o600)
		if _, err := Load(p); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestResolvePathsXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/7")
	t.Setenv("XDG_DATA_HOME", "relative/ignored")
	p := ResolvePaths()
	if p.ConfigFile != "/x/cfg/personal-os/config.toml" || p.Socket != "/run/user/7/personal-os/daemon.sock" {
		t.Fatalf("%+v", p)
	}
	if filepath.Base(p.Database) != "personal-os.db" || !filepath.IsAbs(p.DataDir) {
		t.Fatalf("data: %s", p.DataDir)
	}
}

// The documented example must load and equal the built-in defaults.
func TestExampleMatchesDefaults(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "configs", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Default()) {
		t.Fatalf("example differs from defaults:\n%+v\n%+v", c, Default())
	}
}
