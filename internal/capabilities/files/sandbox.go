// Package files implements the "files" capability: listing, searching and
// safe mutations (mkdir, copy, move, rename, trash, restore) restricted to the
// configured allowed roots (config files.allowed_roots).
//
// Path safety is enforced by the kernel, not by string comparison: every
// path is resolved relative to a directory file descriptor of its allowed root
// with openat2(2) and RESOLVE_BENEATH|RESOLVE_NO_MAGICLINKS, so `..`, absolute
// symlinks and symlinks pointing outside the root fail with EXDEV. Mutations
// operate on (parent fd, single name component) pairs with *at syscalls and
// O_NOFOLLOW, which avoids check-then-use races on intermediate components.
package files

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Sandbox resolves user paths beneath allowed roots.
type Sandbox struct {
	roots []root
}

type root struct {
	path  string // cleaned, as configured (after ~ expansion)
	alias string // symlink-resolved form, if different
}

// NewSandbox builds a sandbox from configured roots. Roots that do not exist
// are kept (they simply resolve to NOT_FOUND).
func NewSandbox(roots []string) *Sandbox {
	s := &Sandbox{}
	for _, r := range roots {
		p := filepath.Clean(config.ExpandHome(r))
		if !filepath.IsAbs(p) || p == "/" {
			continue // never allow relative roots or the whole filesystem
		}
		rt := root{path: p}
		if ev, err := filepath.EvalSymlinks(p); err == nil && ev != p {
			rt.alias = ev
		}
		s.roots = append(s.roots, rt)
	}
	return s
}

// Roots returns the configured roots.
func (s *Sandbox) Roots() []string {
	out := make([]string, len(s.roots))
	for i, r := range s.roots {
		out[i] = r.path
	}
	return out
}

func errDenied(format string, a ...any) *protocol.Error {
	return protocol.Errorf(protocol.CodePermissionDenied, format, a...)
}

// normalize validates and cleans a user supplied path.
func normalize(p string) (string, error) {
	if p == "" {
		return "", protocol.Errorf(protocol.CodeInvalidInput, "path is required")
	}
	if strings.ContainsRune(p, 0) {
		return "", protocol.Errorf(protocol.CodeInvalidInput, "path contains NUL byte")
	}
	p = config.ExpandHome(p)
	if !filepath.IsAbs(p) {
		return "", protocol.Errorf(protocol.CodeInvalidInput, "path must be absolute or start with ~/")
	}
	return filepath.Clean(p), nil
}

// locate finds the root containing p and the path relative to it. This
// string check only selects the root; containment is enforced by openat2.
func (s *Sandbox) locate(p string) (root, string, error) {
	for _, r := range s.roots {
		for _, base := range []string{r.path, r.alias} {
			if base == "" {
				continue
			}
			rel, err := filepath.Rel(base, p)
			if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
				continue
			}
			return r, rel, nil
		}
	}
	return root{}, "", errDenied("path %s is outside the allowed directories", p).WithDetail("allowed_roots", s.Roots())
}

func openRoot(r root) (int, error) {
	fd, err := unix.Open(r.path, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, mapErrno(err, r.path)
	}
	return fd, nil
}

const resolveFlags = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS

// openBeneath opens rel beneath dirfd with kernel-enforced containment.
func openBeneath(dirfd int, rel string, flags int) (int, error) {
	how := unix.OpenHow{Flags: uint64(flags | unix.O_CLOEXEC), Resolve: resolveFlags} //nolint:gosec // G115: open(2) flags are small non-negative bit masks
	for {
		fd, err := unix.Openat2(dirfd, rel, &how)
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
			continue
		}
		return fd, err
	}
}

// Handle is an opened location: a parent directory fd plus a final name.
type Handle struct {
	Path    string // cleaned absolute user path
	ParentF int    // fd of the parent directory (O_PATH|O_DIRECTORY)
	Name    string // single path component ("" when Path is the root)
	rootFD  int
}

// Close releases descriptors.
func (h *Handle) Close() {
	if h.ParentF >= 0 && h.ParentF != h.rootFD {
		_ = unix.Close(h.ParentF)
	}
	if h.rootFD >= 0 {
		_ = unix.Close(h.rootFD)
	}
}

// IsRoot reports whether the handle designates an allowed root itself.
func (h *Handle) IsRoot() bool { return h.Name == "" }

// Resolve opens the parent directory of p beneath its allowed root.
func (s *Sandbox) Resolve(p string) (*Handle, error) {
	clean, err := normalize(p)
	if err != nil {
		return nil, err
	}
	r, rel, err := s.locate(clean)
	if err != nil {
		return nil, err
	}
	rfd, err := openRoot(r)
	if err != nil {
		return nil, err
	}
	h := &Handle{Path: clean, rootFD: rfd, ParentF: rfd}
	if rel == "." {
		return h, nil
	}
	dir, name := filepath.Split(rel)
	h.Name = name
	dir = strings.TrimSuffix(dir, "/")
	if dir != "" {
		pfd, err := openBeneath(rfd, dir, unix.O_PATH|unix.O_DIRECTORY)
		if err != nil {
			_ = unix.Close(rfd)
			return nil, mapErrno(err, clean)
		}
		h.ParentF = pfd
	}
	return h, nil
}

// OpenDir opens the directory designated by h for reading.
func (h *Handle) OpenDir() (*os.File, error) {
	name := h.Name
	if name == "" {
		name = "."
	}
	fd, err := openBeneath(h.ParentF, name, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil, mapErrno(err, h.Path)
	}
	return os.NewFile(uintptr(fd), h.Path), nil
}

// Lstat stats the final component without following it.
func (h *Handle) Lstat() (unix.Stat_t, error) {
	var st unix.Stat_t
	name := h.Name
	flags := unix.AT_SYMLINK_NOFOLLOW
	if name == "" {
		name = ""
		flags |= unix.AT_EMPTY_PATH
	}
	if err := unix.Fstatat(h.ParentF, name, &st, flags); err != nil {
		return st, mapErrno(err, h.Path)
	}
	return st, nil
}

// mapErrno converts syscall errors into structured protocol errors.
func mapErrno(err error, path string) error {
	switch {
	case errors.Is(err, unix.ENOENT):
		return protocol.Errorf(protocol.CodeNotFound, "%s does not exist", path)
	case errors.Is(err, unix.EXDEV):
		return errDenied("%s resolves outside the allowed directory", path)
	case errors.Is(err, unix.ELOOP):
		return errDenied("%s is or traverses a symlink that cannot be followed", path)
	case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
		return errDenied("access to %s denied by the operating system", path)
	case errors.Is(err, unix.EEXIST), errors.Is(err, unix.ENOTEMPTY):
		return protocol.Errorf(protocol.CodeConflict, "%s already exists", path)
	case errors.Is(err, unix.ENOTDIR):
		return protocol.Errorf(protocol.CodeInvalidInput, "%s: a path component is not a directory", path)
	case errors.Is(err, unix.EISDIR):
		return protocol.Errorf(protocol.CodeInvalidInput, "%s is a directory", path)
	case errors.Is(err, unix.ENOSYS):
		return protocol.ErrUnavailable("openat2 is not supported by this kernel", "kernel too old (need Linux 5.6+)")
	}
	return protocol.Errorf(protocol.CodeInternal, "%s: %v", path, err)
}

// validName checks a single path component.
func validName(n string) error {
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, "/\x00") || len(n) > 255 {
		return protocol.Errorf(protocol.CodeInvalidInput, "invalid file name %q", n)
	}
	return nil
}

func fileType(mode uint32) string {
	switch mode & unix.S_IFMT {
	case unix.S_IFREG:
		return "file"
	case unix.S_IFDIR:
		return "dir"
	case unix.S_IFLNK:
		return "symlink"
	default:
		return "other"
	}
}
