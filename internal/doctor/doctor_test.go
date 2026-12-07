package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/database"
)

func find(r Report, group, name string) Check {
	for _, c := range r.Checks {
		if c.Group == group && c.Name == name {
			return c
		}
	}
	return Check{}
}

func TestDoctorReadOnly(t *testing.T) {
	dir := t.TempDir()
	p := config.Paths{
		ConfigDir: filepath.Join(dir, "cfg"), ConfigFile: filepath.Join(dir, "cfg", "config.toml"),
		DataDir: filepath.Join(dir, "data"), Database: filepath.Join(dir, "data", "pc.db"),
		StateDir: filepath.Join(dir, "state"), CacheDir: filepath.Join(dir, "cache"),
		RuntimeDir: filepath.Join(dir, "run"), Socket: filepath.Join(dir, "run", "d.sock"),
	}
	env := Env{Paths: p, BinPath: filepath.Join(dir, "bin", "pc"), UnitDir: filepath.Join(dir, "units"),
		LookPath: func(string) (string, error) { return "", errors.New("missing") }, Getuid: func() int { return 1000 }}

	r := Run(context.Background(), env)
	if r.Fail != 0 {
		t.Fatalf("fresh environment should only warn: %+v", r.Checks)
	}
	if _, err := os.Stat(p.DataDir); !os.IsNotExist(err) {
		t.Fatal("doctor created directories")
	}

	p.EnsureDirs()
	db, err := database.Open(context.Background(), p.Database)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	os.WriteFile(p.ConfigFile, []byte("[dashboard]\nport = 0\n"), 0o600)
	os.WriteFile(p.Socket, nil, 0o600) // not a socket
	r = Run(context.Background(), env)
	if c := find(r, "database", "sqlite"); c.Status != OK {
		t.Fatalf("db: %+v", c)
	}
	if c := find(r, "config", "file"); c.Status != Fail {
		t.Fatalf("config: %+v", c)
	}
	if c := find(r, "daemon", "socket"); c.Status != Fail {
		t.Fatalf("socket: %+v", c)
	}
	env.Getuid = func() int { return 0 }
	if c := find(Run(context.Background(), env), "runtime", "user"); c.Status != Fail {
		t.Fatal("root not flagged")
	}
}
