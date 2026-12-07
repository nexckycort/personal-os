package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Entry describes a filesystem object.
type Entry struct {
	Name          string    `json:"name"`
	Path          string    `json:"path"`
	Type          string    `json:"type" jsonschema:"file, dir, symlink or other"`
	Size          int64     `json:"size"`
	Mode          string    `json:"mode"`
	ModTime       time.Time `json:"mod_time"`
	SymlinkTarget string    `json:"symlink_target,omitempty"`
}

func entryFrom(path, name string, st unix.Stat_t) Entry {
	return Entry{
		Name: name, Path: path, Type: fileType(st.Mode), Size: st.Size,
		Mode:    os.FileMode(st.Mode & 0o7777).String(),
		ModTime: time.Unix(st.Mtim.Sec, st.Mtim.Nsec).UTC(),
	}
}

func readlinkAt(dirfd int, name string) string {
	buf := make([]byte, 4096)
	n, err := unix.Readlinkat(dirfd, name, buf)
	if err != nil {
		return ""
	}
	return string(buf[:n])
}

// Stat returns information about a path (symlinks are not followed).
func (s *Sandbox) Stat(p string) (Entry, error) {
	h, err := s.Resolve(p)
	if err != nil {
		return Entry{}, err
	}
	defer h.Close()
	st, err := h.Lstat()
	if err != nil {
		return Entry{}, err
	}
	name := h.Name
	if name == "" {
		name = filepath.Base(h.Path)
	}
	e := entryFrom(h.Path, name, st)
	if e.Type == "symlink" {
		e.SymlinkTarget = readlinkAt(h.ParentF, h.Name)
	}
	return e, nil
}

// List returns directory entries sorted directories first, then by name.
func (s *Sandbox) List(p string, hidden bool, limit int) ([]Entry, bool, error) {
	h, err := s.Resolve(p)
	if err != nil {
		return nil, false, err
	}
	defer h.Close()
	dir, err := h.OpenDir()
	if err != nil {
		return nil, false, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, false, mapErrno(err, h.Path)
	}
	dfd := int(dir.Fd())
	out := make([]Entry, 0, len(names))
	for _, n := range names {
		if !hidden && strings.HasPrefix(n, ".") {
			continue
		}
		var st unix.Stat_t
		if unix.Fstatat(dfd, n, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue
		}
		e := entryFrom(filepath.Join(h.Path, n), n, st)
		if e.Type == "symlink" {
			e.SymlinkTarget = readlinkAt(dfd, n)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Type == "dir") != (out[j].Type == "dir") {
			return out[i].Type == "dir"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	truncated := false
	if limit > 0 && len(out) > limit {
		out, truncated = out[:limit], true
	}
	return out, truncated, nil
}

// maxSearchVisits bounds the work of a single search.
const maxSearchVisits = 200_000

// Search walks beneath p (never following symlinks) for names containing
// query (case-insensitive).
func (s *Sandbox) Search(ctx context.Context, p, query string, maxDepth, limit int, hidden bool) ([]Entry, bool, error) {
	h, err := s.Resolve(p)
	if err != nil {
		return nil, false, err
	}
	defer h.Close()
	dir, err := h.OpenDir()
	if err != nil {
		return nil, false, err
	}
	q := strings.ToLower(query)
	var out []Entry
	visits := 0
	truncated := false
	var walk func(d *os.File, path string, depth int) error
	walk = func(d *os.File, path string, depth int) error {
		defer d.Close()
		names, err := d.Readdirnames(-1)
		if err != nil {
			return nil // unreadable directory: skip
		}
		sort.Strings(names)
		dfd := int(d.Fd())
		for _, n := range names {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			visits++
			if visits > maxSearchVisits || len(out) >= limit {
				truncated = true
				return nil
			}
			if !hidden && strings.HasPrefix(n, ".") {
				continue
			}
			var st unix.Stat_t
			if unix.Fstatat(dfd, n, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
				continue
			}
			child := filepath.Join(path, n)
			if strings.Contains(strings.ToLower(n), q) {
				out = append(out, entryFrom(child, n, st))
			}
			if fileType(st.Mode) == "dir" && depth < maxDepth {
				// Single component + O_NOFOLLOW: cannot escape or follow links.
				cfd, err := unix.Openat(dfd, n, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
				if err != nil {
					continue
				}
				if err := walk(os.NewFile(uintptr(cfd), child), child, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(dir, h.Path, 1); err != nil {
		return nil, false, protocol.Errorf(protocol.CodeCancelled, "search cancelled")
	}
	return out, truncated, nil
}

// Mkdir creates a single directory (the parent must exist).
func (s *Sandbox) Mkdir(p string, dryRun bool) (Entry, error) {
	h, err := s.Resolve(p)
	if err != nil {
		return Entry{}, err
	}
	defer h.Close()
	if h.IsRoot() {
		return Entry{}, protocol.Errorf(protocol.CodeConflict, "%s already exists", h.Path)
	}
	if err := validName(h.Name); err != nil {
		return Entry{}, err
	}
	var st unix.Stat_t
	if unix.Fstatat(h.ParentF, h.Name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
		return Entry{}, protocol.Errorf(protocol.CodeConflict, "%s already exists", h.Path)
	}
	if dryRun {
		return Entry{Name: h.Name, Path: h.Path, Type: "dir"}, nil
	}
	if err := unix.Mkdirat(h.ParentF, h.Name, 0o755); err != nil {
		return Entry{}, mapErrno(err, h.Path)
	}
	if err := unix.Fstatat(h.ParentF, h.Name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return Entry{}, mapErrno(err, h.Path)
	}
	return entryFrom(h.Path, h.Name, st), nil
}

// destination resolves dst; when dst is an existing directory the source
// name is appended. The returned handle's final component must not exist.
func (s *Sandbox) destination(dst, srcName string, intoDir bool) (*Handle, error) {
	h, err := s.Resolve(dst)
	if err != nil {
		return nil, err
	}
	st, serr := h.Lstat()
	if intoDir && serr == nil && fileType(st.Mode) == "dir" {
		h.Close()
		return s.destination(filepath.Join(h.Path, srcName), srcName, false)
	}
	if serr == nil {
		h.Close()
		return nil, protocol.Errorf(protocol.CodeConflict, "%s already exists (overwriting is not supported)", h.Path)
	}
	var pe *protocol.Error
	if !errors.As(serr, &pe) || pe.Code != protocol.CodeNotFound {
		h.Close()
		return nil, serr
	}
	if err := validName(h.Name); err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}

// TransferResult is returned by copy and move.
type TransferResult struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Bytes       int64  `json:"bytes"`
	DryRun      bool   `json:"dry_run"`
}

// Copy copies a regular file. Directories are not supported in the MVP.
func (s *Sandbox) Copy(ctx context.Context, src, dst string, dryRun bool, progress func(float64, string)) (TransferResult, error) {
	sh, err := s.Resolve(src)
	if err != nil {
		return TransferResult{}, err
	}
	defer sh.Close()
	if sh.IsRoot() {
		return TransferResult{}, protocol.Errorf(protocol.CodeInvalidInput, "cannot copy an allowed root")
	}
	sfd, err := unix.Openat(sh.ParentF, sh.Name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return TransferResult{}, mapErrno(err, sh.Path)
	}
	in := os.NewFile(uintptr(sfd), sh.Path)
	defer in.Close()
	var st unix.Stat_t
	if err := unix.Fstat(sfd, &st); err != nil {
		return TransferResult{}, mapErrno(err, sh.Path)
	}
	if fileType(st.Mode) != "file" {
		return TransferResult{}, protocol.Errorf(protocol.CodeInvalidInput, "%s is not a regular file (directory copy is not supported yet)", sh.Path)
	}
	dh, err := s.destination(dst, sh.Name, true)
	if err != nil {
		return TransferResult{}, err
	}
	defer dh.Close()
	res := TransferResult{Source: sh.Path, Destination: dh.Path, Bytes: st.Size, DryRun: dryRun}
	if dryRun {
		return res, nil
	}
	dfd, err := unix.Openat(dh.ParentF, dh.Name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, st.Mode&0o777)
	if err != nil {
		return TransferResult{}, mapErrno(err, dh.Path)
	}
	out := os.NewFile(uintptr(dfd), dh.Path)
	cleanup := func() { _ = out.Close(); _ = unix.Unlinkat(dh.ParentF, dh.Name, 0) }
	buf := make([]byte, 1<<20)
	var done int64
	for {
		if ctx.Err() != nil {
			cleanup()
			return TransferResult{}, ctx.Err()
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				cleanup()
				return TransferResult{}, mapErrno(werr, dh.Path)
			}
			done += int64(n)
			if progress != nil && st.Size > 0 {
				progress(float64(done)/float64(st.Size), "copying")
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanup()
			return TransferResult{}, mapErrno(rerr, sh.Path)
		}
	}
	if err := out.Sync(); err != nil {
		cleanup()
		return TransferResult{}, mapErrno(err, dh.Path)
	}
	if err := out.Close(); err != nil {
		_ = unix.Unlinkat(dh.ParentF, dh.Name, 0)
		return TransferResult{}, mapErrno(err, dh.Path)
	}
	res.Bytes = done
	return res, nil
}

// Move renames src to dst (same filesystem; never overwrites). When dst is
// an existing directory the source is moved into it.
func (s *Sandbox) Move(src, dst string, dryRun bool) (TransferResult, error) {
	return s.move(src, dst, true, dryRun)
}

func (s *Sandbox) move(src, dst string, intoDir, dryRun bool) (TransferResult, error) {
	sh, err := s.Resolve(src)
	if err != nil {
		return TransferResult{}, err
	}
	defer sh.Close()
	if sh.IsRoot() {
		return TransferResult{}, protocol.Errorf(protocol.CodeInvalidInput, "cannot move an allowed root")
	}
	st, err := sh.Lstat()
	if err != nil {
		return TransferResult{}, err
	}
	dh, err := s.destination(dst, sh.Name, intoDir)
	if err != nil {
		return TransferResult{}, err
	}
	defer dh.Close()
	res := TransferResult{Source: sh.Path, Destination: dh.Path, Bytes: st.Size, DryRun: dryRun}
	if dryRun {
		return res, nil
	}
	if err := unix.Renameat2(sh.ParentF, sh.Name, dh.ParentF, dh.Name, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EXDEV) {
			return TransferResult{}, protocol.Errorf(protocol.CodeConflict, "cannot move across filesystems; copy then trash instead")
		}
		return TransferResult{}, mapErrno(err, dh.Path)
	}
	return res, nil
}

// Rename changes the final component of a path within its directory.
func (s *Sandbox) Rename(p, newName string, dryRun bool) (TransferResult, error) {
	if err := validName(newName); err != nil {
		return TransferResult{}, err
	}
	clean, err := normalize(p)
	if err != nil {
		return TransferResult{}, err
	}
	return s.move(clean, filepath.Join(filepath.Dir(clean), newName), false, dryRun)
}
