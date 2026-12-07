package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/protocol"
)

func code(err error) string {
	if pe, ok := errors.AsType[*protocol.Error](err); ok {
		return pe.Code
	}
	if err == nil {
		return ""
	}
	return "other:" + err.Error()
}

func setup(t *testing.T) (*Sandbox, string, string) {
	t.Helper()
	base := t.TempDir()
	allowed := filepath.Join(base, "allowed")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{allowed, outside, filepath.Join(allowed, "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(allowed, "a.txt"), []byte("hello"), 0o644)
	os.WriteFile(filepath.Join(outside, "secret"), []byte("s3cret"), 0o600)
	return NewSandbox([]string{allowed}), allowed, outside
}

func TestListAndStat(t *testing.T) {
	sb, allowed, _ := setup(t)
	es, _, err := sb.List(allowed, false, 0)
	if err != nil || len(es) != 2 || es[0].Name != "sub" || es[1].Name != "a.txt" {
		t.Fatalf("list=%+v err=%v", es, err)
	}
	e, err := sb.Stat(filepath.Join(allowed, "a.txt"))
	if err != nil || e.Size != 5 || e.Type != "file" {
		t.Fatalf("stat=%+v err=%v", e, err)
	}
	if _, err := sb.Stat(filepath.Join(allowed, "missing")); code(err) != protocol.CodeNotFound {
		t.Fatalf("missing: %v", err)
	}
}

func TestPathEscapes(t *testing.T) {
	sb, allowed, outside := setup(t)
	// Symlinks pointing outside, absolute and relative.
	os.Symlink(outside, filepath.Join(allowed, "escape-abs"))
	os.Symlink("../outside", filepath.Join(allowed, "escape-rel"))
	os.Symlink("/etc/passwd", filepath.Join(allowed, "passwd"))
	cases := []string{
		filepath.Join(outside, "secret"),
		allowed + "/../outside/secret",
		filepath.Join(allowed, "escape-abs", "secret"),
		filepath.Join(allowed, "escape-rel", "secret"),
		"relative/path",
		"/",
	}
	for _, p := range cases {
		if _, err := sb.Stat(p); code(err) != protocol.CodePermissionDenied && code(err) != protocol.CodeInvalidInput {
			t.Errorf("Stat(%q) = %v, want denied", p, err)
		}
		if _, _, err := sb.List(p, true, 0); err == nil {
			t.Errorf("List(%q) succeeded", p)
		}
	}
	// Copying a symlink to outside content must fail (O_NOFOLLOW on final component).
	if _, err := sb.Copy(context.Background(), filepath.Join(allowed, "passwd"), filepath.Join(allowed, "x"), false, nil); err == nil {
		t.Fatal("copy through symlink succeeded")
	}
	// Copy into an escaping directory must fail.
	if _, err := sb.Copy(context.Background(), filepath.Join(allowed, "a.txt"), filepath.Join(allowed, "escape-abs", "stolen"), false, nil); err == nil {
		t.Fatal("copy into escaping symlink dir succeeded")
	}
	if _, err := os.Stat(filepath.Join(outside, "stolen")); err == nil {
		t.Fatal("file written outside root")
	}
	// Stat of the symlink itself is fine (not followed).
	e, err := sb.Stat(filepath.Join(allowed, "passwd"))
	if err != nil || e.Type != "symlink" || e.SymlinkTarget != "/etc/passwd" {
		t.Fatalf("lstat symlink: %+v %v", e, err)
	}
}

func TestSymlinkSwapAfterResolve(t *testing.T) {
	// Race-ish: replace a directory by a symlink after the handle was
	// resolved; operations use the already-open parent fd and O_NOFOLLOW,
	// so they never reach outside.
	sb, allowed, outside := setup(t)
	h, err := sb.Resolve(filepath.Join(allowed, "sub", "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	os.Rename(filepath.Join(allowed, "sub"), filepath.Join(allowed, "sub-moved"))
	os.Symlink(outside, filepath.Join(allowed, "sub"))
	// A fresh copy targeting sub/ must be refused...
	if _, err := sb.Copy(context.Background(), filepath.Join(allowed, "a.txt"), filepath.Join(allowed, "sub", "new.txt"), false, nil); err == nil {
		t.Fatal("copy followed swapped symlink")
	}
	// ...and the stale handle still points at the original directory.
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
		t.Fatal("escaped")
	}
}

func TestMutations(t *testing.T) {
	sb, allowed, _ := setup(t)
	ctx := context.Background()
	if _, err := sb.Mkdir(filepath.Join(allowed, "d"), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(allowed, "d")); err == nil {
		t.Fatal("dry-run created dir")
	}
	if _, err := sb.Mkdir(filepath.Join(allowed, "d"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := sb.Mkdir(filepath.Join(allowed, "d"), false); code(err) != protocol.CodeConflict {
		t.Fatalf("mkdir twice: %v", err)
	}
	var last float64
	r, err := sb.Copy(ctx, filepath.Join(allowed, "a.txt"), filepath.Join(allowed, "d"), false, func(f float64, _ string) { last = f })
	if err != nil || r.Destination != filepath.Join(allowed, "d", "a.txt") || last != 1 {
		t.Fatalf("copy %+v %v %v", r, err, last)
	}
	if b, _ := os.ReadFile(r.Destination); string(b) != "hello" {
		t.Fatal("content mismatch")
	}
	if _, err := sb.Copy(ctx, filepath.Join(allowed, "a.txt"), filepath.Join(allowed, "d"), false, nil); code(err) != protocol.CodeConflict {
		t.Fatalf("copy overwrite: %v", err)
	}
	if _, err := sb.Rename(filepath.Join(allowed, "d", "a.txt"), "../evil", false); code(err) != protocol.CodeInvalidInput {
		t.Fatalf("rename traversal: %v", err)
	}
	if _, err := sb.Rename(filepath.Join(allowed, "d", "a.txt"), "b.txt", false); err != nil {
		t.Fatal(err)
	}
	// "sub" does not exist inside d, so this is a plain rename.
	if _, err := sb.Rename(filepath.Join(allowed, "d", "b.txt"), "sub", false); err != nil {
		t.Fatalf("plain rename: %v", err)
	}
	if _, err := sb.Move(filepath.Join(allowed, "d"), filepath.Join(allowed, "sub"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(allowed, "sub", "d", "sub")); err != nil {
		t.Fatalf("move into dir: %v", err)
	}
	if _, err := sb.Move(allowed, filepath.Join(allowed, "sub"), false); code(err) != protocol.CodeInvalidInput {
		t.Fatalf("moving root: %v", err)
	}
}

func TestTrashRoundTrip(t *testing.T) {
	sb, allowed, _ := setup(t)
	tr := Trash{Dir: filepath.Join(t.TempDir(), "Trash")}
	// Trash dir in another tmp dir is the same filesystem in tests.
	p := filepath.Join(allowed, "a.txt")
	it, err := tr.Put(sb, p, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("file still present")
	}
	info, _ := os.ReadFile(filepath.Join(tr.Dir, "info", it.ID+".trashinfo"))
	if !strings.Contains(string(info), "Path="+p) {
		t.Fatalf("info: %s", info)
	}
	// Second item with the same name gets a unique id.
	os.WriteFile(p, []byte("again"), 0o644)
	it2, err := tr.Put(sb, p, false)
	if err != nil || it2.ID == it.ID {
		t.Fatalf("second put %+v %v", it2, err)
	}
	items, _ := tr.List(0)
	if len(items) != 2 {
		t.Fatalf("items=%v", items)
	}
	if _, err := tr.Restore(sb, it.ID, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "hello" {
		t.Fatal("restore content")
	}
	if _, err := tr.Restore(sb, it2.ID, false); code(err) != protocol.CodeConflict {
		t.Fatalf("restore over existing: %v", err)
	}
	if _, err := tr.Restore(sb, "../../etc", false); code(err) != protocol.CodeInvalidInput {
		t.Fatalf("restore traversal: %v", err)
	}
}

func TestRestoreOutsideRootDenied(t *testing.T) {
	sb, _, outside := setup(t)
	tr := Trash{Dir: filepath.Join(t.TempDir(), "Trash")}
	os.MkdirAll(filepath.Join(tr.Dir, "files"), 0o700)
	os.MkdirAll(filepath.Join(tr.Dir, "info"), 0o700)
	os.WriteFile(filepath.Join(tr.Dir, "files", "x"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(tr.Dir, "info", "x.trashinfo"), []byte("[Trash Info]\nPath="+filepath.Join(outside, "x")+"\nDeletionDate=2024-01-01T00:00:00\n"), 0o600)
	if _, err := tr.Restore(sb, "x", false); code(err) != protocol.CodePermissionDenied {
		t.Fatalf("got %v", err)
	}
}

func TestSearch(t *testing.T) {
	sb, allowed, outside := setup(t)
	os.WriteFile(filepath.Join(allowed, "sub", "Report-A.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(outside, "report-outside"), nil, 0o644)
	os.Symlink(outside, filepath.Join(allowed, "link"))
	res, _, err := sb.Search(context.Background(), allowed, "report", 5, 100, false)
	if err != nil || len(res) != 1 || res[0].Name != "Report-A.txt" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func FuzzNormalizeLocate(f *testing.F) {
	base := f.TempDir()
	sb := NewSandbox([]string{base})
	for _, s := range []string{"/a/../..", base + "/../x", base + "/./a", "~/x", "\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		h, err := sb.Resolve(p)
		if err != nil {
			return
		}
		defer h.Close()
		rel, rerr := filepath.Rel(base, h.Path)
		if rerr != nil || strings.HasPrefix(rel, "..") {
			t.Fatalf("resolved %q outside root: %s", p, h.Path)
		}
	})
}
