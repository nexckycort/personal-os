package skills

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	embedded "github.com/nexckycort/personal-os/skills"
)

func testFS() fstest.MapFS {
	return fstest.MapFS{
		"demo/SKILL.md":               {Data: []byte("---\nname: demo\ndescription: >-\n  A demo\n  skill.\n---\n# Demo\n")},
		"demo/references/commands.md": {Data: []byte("cmds")},
	}
}

func TestEmbeddedSkillsAreValid(t *testing.T) {
	c, err := NewCatalog(embedded.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get("personal-os"); err != nil {
		t.Fatal(err)
	}
	if len(c.List()) < 10 {
		t.Fatalf("only %d skills", len(c.List()))
	}
	for _, s := range c.List() {
		if len(s.Description) < 20 {
			t.Errorf("%s: description too short", s.Name)
		}
	}
}

func TestFrontmatterFolded(t *testing.T) {
	c, err := NewCatalog(testFS())
	if err != nil {
		t.Fatal(err)
	}
	s, _ := c.Get("demo")
	if s.Description != "A demo skill." {
		t.Fatalf("description = %q", s.Description)
	}
}

func TestInstallLifecycle(t *testing.T) {
	c, err := NewCatalog(testFS())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	st, _ := c.Status("demo", root)
	if st.Status != StatusMissing {
		t.Fatal(st.Status)
	}
	if st, err = c.Install("demo", root, false); err != nil || st.Status != StatusUpToDate {
		t.Fatal(st, err)
	}
	if st, _ = c.Status("demo", root); st.Status != StatusUpToDate {
		t.Fatal(st.Status)
	}
	// Local modification is detected and protected.
	os.WriteFile(filepath.Join(root, "demo", "SKILL.md"), []byte("edited"), 0o644)
	if st, _ = c.Status("demo", root); st.Status != StatusModified {
		t.Fatal(st.Status)
	}
	if _, err = c.Install("demo", root, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if _, err = c.Uninstall("demo", root, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if st, err = c.Install("demo", root, true); err != nil || st.Status != StatusUpToDate {
		t.Fatal(st, err)
	}
	// Outdated: manifest intact but embedded content changed.
	newer := testFS()
	newer["demo/references/commands.md"] = &fstest.MapFile{Data: []byte("v2")}
	c2, _ := NewCatalog(newer)
	if st, _ = c2.Status("demo", root); st.Status != StatusOutdated {
		t.Fatal(st.Status)
	}
	if st, err = c2.Install("demo", root, false); err != nil || st.Status != StatusUpToDate {
		t.Fatal(st, err)
	}
	if _, err = c2.Uninstall("demo", root, false); err != nil {
		t.Fatal(err)
	}
	if st, _ = c2.Status("demo", root); st.Status != StatusMissing {
		t.Fatal(st.Status)
	}
}

func TestForeignSkillProtected(t *testing.T) {
	c, _ := NewCatalog(testFS())
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "demo"), 0o755)
	os.WriteFile(filepath.Join(root, "demo", "SKILL.md"), []byte("mine"), 0o644)
	if st, _ := c.Status("demo", root); st.Status != StatusForeign {
		t.Fatal(st.Status)
	}
	if _, err := c.Install("demo", root, false); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "demo", "SKILL.md"))
	if string(b) != "mine" {
		t.Fatal("foreign skill was modified")
	}
}
