package files

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
)

func TestOpen(t *testing.T) {
	sb, allowed, outside := setup(t)
	os.WriteFile(filepath.Join(allowed, "run.sh"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(allowed, "app.desktop"), []byte("[Desktop Entry]\n"), 0o644)
	os.WriteFile(filepath.Join(allowed, "Tool.AppImage"), []byte("x"), 0o644)
	os.Symlink(filepath.Join(outside, "secret"), filepath.Join(allowed, "link"))

	sp := &capabilities.FakeSpawner{}
	reg := actions.NewRegistry()
	registerOpen(reg, sb, sp)
	a, _ := reg.Get("files.open")
	open := func(p string) (any, error) {
		raw, _ := json.Marshal(PathInput{Path: p})
		return a.Run(context.Background(), raw, &actions.Exec{})
	}

	for _, ok := range []string{allowed, filepath.Join(allowed, "sub"), filepath.Join(allowed, "a.txt")} {
		if _, err := open(ok); err != nil {
			t.Errorf("open %s: %v", ok, err)
		}
	}
	if len(sp.Calls) != 3 || strings.Join(sp.Calls[2], " ") != "xdg-open xdg-open "+filepath.Join(allowed, "a.txt") {
		t.Fatalf("spawned %v", sp.Calls)
	}

	for name, p := range map[string]string{
		"executable":   filepath.Join(allowed, "run.sh"),
		"launcher":     filepath.Join(allowed, "app.desktop"),
		"appimage":     filepath.Join(allowed, "Tool.AppImage"),
		"symlink":      filepath.Join(allowed, "link"),
		"outside root": filepath.Join(outside, "secret"),
		"traversal":    filepath.Join(allowed, "..", "outside", "secret"),
		"missing":      filepath.Join(allowed, "nope.pdf"),
	} {
		if _, err := open(p); err == nil {
			t.Errorf("%s: %s was opened", name, p)
		}
	}
	if len(sp.Calls) != 3 {
		t.Fatalf("refused paths were spawned: %v", sp.Calls[3:])
	}
}
