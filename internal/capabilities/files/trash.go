package files

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Trash implements the FreeDesktop.org Trash specification for the home
// trash ($XDG_DATA_HOME/Trash). Only items on the same filesystem as the
// home trash can be trashed (rename(2), never copy+delete).
type Trash struct {
	Dir string // $XDG_DATA_HOME/Trash
	Now func() time.Time
}

// TrashItem is an entry of the trash.
type TrashItem struct {
	ID           string    `json:"id" jsonschema:"name of the item inside the trash, used for restore"`
	OriginalPath string    `json:"original_path"`
	DeletedAt    time.Time `json:"deleted_at"`
	Type         string    `json:"type"`
	Size         int64     `json:"size"`
}

func (t Trash) open() (filesFD, infoFD int, err error) {
	for _, d := range []string{t.Dir, filepath.Join(t.Dir, "files"), filepath.Join(t.Dir, "info")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return -1, -1, protocol.Errorf(protocol.CodeInternal, "prepare trash: %v", err)
		}
	}
	filesFD, err = unix.Open(filepath.Join(t.Dir, "files"), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, -1, mapErrno(err, t.Dir)
	}
	infoFD, err = unix.Open(filepath.Join(t.Dir, "info"), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = unix.Close(filesFD)
		return -1, -1, mapErrno(err, t.Dir)
	}
	return filesFD, infoFD, nil
}

func encodePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// reserveInfo atomically creates a unique <id>.trashinfo (O_EXCL) and
// returns the chosen id.
func (t Trash) reserveInfo(infoFD int, base, original string, now time.Time) (string, error) {
	content := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", encodePath(original), now.Format("2006-01-02T15:04:05"))
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := range 1000 {
		id := base
		if i > 0 {
			id = fmt.Sprintf("%s.%d%s", stem, i+1, ext)
		}
		fd, err := unix.Openat(infoFD, id+".trashinfo", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return "", mapErrno(err, "trash info")
		}
		f := os.NewFile(uintptr(fd), id)
		_, werr := f.WriteString(content)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			_ = unix.Unlinkat(infoFD, id+".trashinfo", 0)
			return "", protocol.Errorf(protocol.CodeInternal, "write trash info failed")
		}
		return id, nil
	}
	return "", protocol.Errorf(protocol.CodeConflict, "too many trashed items named %s", base)
}

// Put moves a sandboxed path into the trash.
func (t Trash) Put(s *Sandbox, p string, dryRun bool) (TrashItem, error) {
	h, err := s.Resolve(p)
	if err != nil {
		return TrashItem{}, err
	}
	defer h.Close()
	if h.IsRoot() {
		return TrashItem{}, protocol.Errorf(protocol.CodeInvalidInput, "cannot trash an allowed root")
	}
	st, err := h.Lstat()
	if err != nil {
		return TrashItem{}, err
	}
	now := time.Now()
	if t.Now != nil {
		now = t.Now()
	}
	item := TrashItem{ID: h.Name, OriginalPath: h.Path, DeletedAt: now.UTC(), Type: fileType(st.Mode), Size: st.Size}
	if dryRun {
		return item, nil
	}
	filesFD, infoFD, err := t.open()
	if err != nil {
		return TrashItem{}, err
	}
	defer unix.Close(filesFD)
	defer unix.Close(infoFD)
	id, err := t.reserveInfo(infoFD, h.Name, h.Path, now)
	if err != nil {
		return TrashItem{}, err
	}
	if err := unix.Renameat2(h.ParentF, h.Name, filesFD, id, unix.RENAME_NOREPLACE); err != nil {
		_ = unix.Unlinkat(infoFD, id+".trashinfo", 0)
		if errors.Is(err, unix.EXDEV) {
			return TrashItem{}, protocol.Errorf(protocol.CodeConflict, "%s is on a different filesystem than the home trash; trashing it is not supported", h.Path)
		}
		return TrashItem{}, mapErrno(err, h.Path)
	}
	item.ID = id
	return item, nil
}

func parseInfo(b []byte) (string, time.Time, error) {
	var path string
	var when time.Time
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "Path":
			p, err := url.PathUnescape(v)
			if err != nil {
				return "", when, err
			}
			path = p
		case "DeletionDate":
			when, _ = time.ParseInLocation("2006-01-02T15:04:05", v, time.Local)
		}
	}
	if path == "" {
		return "", when, errors.New("missing Path")
	}
	return path, when, nil
}

// List returns trashed items, newest first.
func (t Trash) List(limit int) ([]TrashItem, error) {
	entries, err := os.ReadDir(filepath.Join(t.Dir, "info"))
	if errors.Is(err, os.ErrNotExist) {
		return []TrashItem{}, nil
	}
	if err != nil {
		return nil, mapErrno(err, t.Dir)
	}
	out := []TrashItem{}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".trashinfo")
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(t.Dir, "info", e.Name()))
		if err != nil {
			continue
		}
		orig, when, err := parseInfo(b)
		if err != nil {
			continue
		}
		it := TrashItem{ID: id, OriginalPath: orig, DeletedAt: when.UTC()}
		if fi, err := os.Lstat(filepath.Join(t.Dir, "files", id)); err == nil {
			it.Size = fi.Size()
			switch {
			case fi.IsDir():
				it.Type = "dir"
			case fi.Mode()&os.ModeSymlink != 0:
				it.Type = "symlink"
			case fi.Mode().IsRegular():
				it.Type = "file"
			default:
				it.Type = "other"
			}
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt.After(out[j].DeletedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Restore moves a trashed item back to its original path, which must still
// be inside the sandbox and must not exist.
func (t Trash) Restore(s *Sandbox, id string, dryRun bool) (TrashItem, error) {
	if err := validName(id); err != nil {
		return TrashItem{}, err
	}
	filesFD, infoFD, err := t.open()
	if err != nil {
		return TrashItem{}, err
	}
	defer unix.Close(filesFD)
	defer unix.Close(infoFD)
	ifd, err := unix.Openat(infoFD, id+".trashinfo", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return TrashItem{}, mapErrno(err, "trash item "+id)
	}
	f := os.NewFile(uintptr(ifd), id)
	b, err := readAllLimit(f, 64<<10)
	_ = f.Close()
	if err != nil {
		return TrashItem{}, protocol.Errorf(protocol.CodeInternal, "read trash info: %v", err)
	}
	orig, when, err := parseInfo(b)
	if err != nil {
		return TrashItem{}, protocol.Errorf(protocol.CodeInvalidInput, "corrupt trash info for %s", id)
	}
	dh, err := s.destination(orig, id, false)
	if err != nil {
		return TrashItem{}, err
	}
	defer dh.Close()
	item := TrashItem{ID: id, OriginalPath: dh.Path, DeletedAt: when.UTC()}
	if dryRun {
		return item, nil
	}
	if err := unix.Renameat2(filesFD, id, dh.ParentF, dh.Name, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EXDEV) {
			return TrashItem{}, protocol.Errorf(protocol.CodeConflict, "original location is on another filesystem")
		}
		return TrashItem{}, mapErrno(err, dh.Path)
	}
	// The item is restored; a leftover .trashinfo only lists a missing entry
	// (ListTrash skips it), so its removal is best effort.
	_ = unix.Unlinkat(infoFD, id+".trashinfo", 0)
	return item, nil
}

func readAllLimit(f *os.File, n int64) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(&limitReader{f: f, n: n})
	return buf.Bytes(), err
}

type limitReader struct {
	f *os.File
	n int64
}

func (l *limitReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errors.New("file too large")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.f.Read(p)
	l.n -= int64(n)
	return n, err
}
