// Package security authenticates local clients of the daemon using kernel
// peer credentials (SO_PEERCRED) and classifies them into client kinds.
//
// Trust model (see docs/security/model.md): the Unix socket is private to the
// current user. Client kinds are derived from the peer process, never from the
// request payload. A process running as the same UID can still impersonate
// another kind by executing the `pc` binary; Personal OS permissions are
// therefore an authorization layer, not an OS sandbox.
package security

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Client kinds.
const (
	KindCLI             = "cli"
	KindDashboard       = "dashboard"
	KindDashboardRemote = "dashboard_remote"
	KindMCP             = "mcp"
	KindAutomation      = "automation"
	KindUnknown         = "unknown"  // same UID, but not the pc binary
	KindInternal        = "internal" // the daemon itself (scheduler, tests)
)

// Identity is the authenticated identity of a request.
type Identity struct {
	Kind        string
	ID          string
	UID         int
	PID         int
	Exe         string
	Interactive bool   // peer stdin is a terminal (human at a TTY)
	Subject     string // optional sub-identity (web session, automation id)
}

type ctxKey struct{}

// WithIdentity stores an identity in a context.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext returns the identity stored by the transport.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(Identity)
	return id, ok
}

// PeerCred holds raw kernel credentials of a socket peer.
type PeerCred struct {
	PID int
	UID int
	GID int
}

// ReadPeerCred returns SO_PEERCRED for a Unix connection.
func ReadPeerCred(c net.Conn) (PeerCred, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return PeerCred{}, errors.New("not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return PeerCred{}, err
	}
	var cred *unix.Ucred
	var cerr error
	err = raw.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil {
		return PeerCred{}, err
	}
	if cerr != nil {
		return PeerCred{}, cerr
	}
	return PeerCred{PID: int(cred.Pid), UID: int(cred.Uid), GID: int(cred.Gid)}, nil
}

// Classifier maps peer credentials to an Identity.
type Classifier struct {
	// SelfExe is the resolved path of the daemon executable.
	SelfExe string
	// ProcRoot allows tests to point at a fixture /proc.
	ProcRoot string
	selfStat os.FileInfo
}

// NewClassifier resolves the daemon's own executable.
func NewClassifier() (*Classifier, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	st, err := os.Stat(exe)
	if err != nil {
		return nil, err
	}
	return &Classifier{SelfExe: exe, ProcRoot: "/proc", selfStat: st}, nil
}

// Classify derives the client kind from the peer process.
//
// A peer whose executable is the same file as the daemon (same inode) is the
// pc binary; its first argument selects the kind ("mcp" → MCP agent, "dash" →
// dashboard server, anything else → CLI). Any other executable is "unknown".
func (c *Classifier) Classify(cred PeerCred) Identity {
	id := Identity{Kind: KindUnknown, UID: cred.UID, PID: cred.PID}
	procDir := filepath.Join(c.ProcRoot, strconv.Itoa(cred.PID))
	exe, err := os.Readlink(filepath.Join(procDir, "exe"))
	if err == nil {
		id.Exe = strings.TrimSuffix(exe, " (deleted)")
	}
	id.Interactive = isTTY(filepath.Join(procDir, "fd", "0"))
	if c.sameBinary(filepath.Join(procDir, "exe")) {
		args := readCmdline(filepath.Join(procDir, "cmdline"))
		sub := ""
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "-") {
				sub = a
				break
			}
		}
		switch sub {
		case "mcp":
			id.Kind = KindMCP
		case "dash":
			id.Kind = KindDashboard
		default:
			id.Kind = KindCLI
		}
	}
	id.ID = fmt.Sprintf("%s:%d", id.Kind, cred.PID)
	return id
}

func (c *Classifier) sameBinary(procExe string) bool {
	if c.selfStat == nil {
		return false
	}
	st, err := os.Stat(procExe) // follows the magic link to the inode
	if err != nil {
		return false
	}
	return os.SameFile(st, c.selfStat)
}

func readCmdline(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return []string{""}
	}
	parts := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	if len(parts) == 0 {
		return []string{""}
	}
	return parts
}

func isTTY(fdLink string) bool {
	target, err := os.Readlink(fdLink)
	if err != nil {
		return false
	}
	return strings.HasPrefix(target, "/dev/pts/") || strings.HasPrefix(target, "/dev/tty")
}
