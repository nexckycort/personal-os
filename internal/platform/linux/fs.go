package linux

import (
	"os"
	"path/filepath"
	"strings"
)

// FS reads kernel pseudo-filesystems relative to configurable roots so tests
// can use fixtures instead of the live /proc and /sys.
type FS struct {
	Proc string // default "/proc"
	Sys  string // default "/sys"
	Etc  string // default "/etc"
}

// HostFS is the live system.
var HostFS = FS{Proc: "/proc", Sys: "/sys", Etc: "/etc"}

// ReadProc reads a file below the proc root.
func (f FS) ReadProc(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(f.Proc, rel)) }

// ReadSys reads a file below the sys root.
func (f FS) ReadSys(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(f.Sys, rel)) }

// ReadEtc reads a file below the etc root.
func (f FS) ReadEtc(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(f.Etc, rel)) }

// ReadTrim reads and trims a file at an absolute path.
func ReadTrim(path string) (string, error) {
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}
