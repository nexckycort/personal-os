package security

import (
	"os"
	"path/filepath"
	"testing"
)

func fixtureProc(t *testing.T, pid string, exe string, argv []string, stdin string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, pid)
	os.MkdirAll(filepath.Join(dir, "fd"), 0o755)
	if err := os.Symlink(exe, filepath.Join(dir, "exe")); err != nil {
		t.Fatal(err)
	}
	cmd := ""
	for _, a := range argv {
		cmd += a + "\x00"
	}
	os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmd), 0o644)
	if stdin != "" {
		os.Symlink(stdin, filepath.Join(dir, "fd", "0"))
	}
	return root
}

func TestClassify(t *testing.T) {
	cls, err := NewClassifier()
	if err != nil {
		t.Fatal(err)
	}
	self := cls.SelfExe
	other := filepath.Join(t.TempDir(), "other")
	os.WriteFile(other, []byte("x"), 0o755)

	cases := []struct {
		name        string
		exe         string
		argv        []string
		stdin       string
		kind        string
		interactive bool
	}{
		{"cli tty", self, []string{"pc", "status"}, "/dev/pts/3", KindCLI, true},
		{"cli flags first", self, []string{"pc", "--json", "status"}, "/dev/null", KindCLI, false},
		{"mcp", self, []string{"pc", "mcp", "serve"}, "pipe:[1]", KindMCP, false},
		{"mcp after flags", self, []string{"pc", "--verbose", "mcp", "serve"}, "", KindMCP, false},
		{"dashboard", self, []string{"/home/u/.local/bin/pc", "dash", "serve"}, "", KindDashboard, false},
		{"other binary claiming mcp", other, []string{"pc", "mcp", "serve"}, "/dev/pts/1", KindUnknown, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cls.ProcRoot = fixtureProc(t, "4242", c.exe, c.argv, c.stdin)
			id := cls.Classify(PeerCred{PID: 4242, UID: 1000})
			if id.Kind != c.kind || id.Interactive != c.interactive || id.PID != 4242 || id.ID != c.kind+":4242" {
				t.Fatalf("got %+v", id)
			}
		})
	}
	// Missing /proc entry → unknown.
	cls.ProcRoot = t.TempDir()
	if id := cls.Classify(PeerCred{PID: 1}); id.Kind != KindUnknown {
		t.Fatalf("missing proc: %+v", id)
	}
}
