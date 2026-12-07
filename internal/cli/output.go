package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/client"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Exit codes (documented in docs/development/cli.md).
const (
	ExitOK                = 0
	ExitError             = 1
	ExitUsage             = 2
	ExitDaemonUnavailable = 3
	ExitPermissionDenied  = 4
	ExitUnavailable       = 5
	ExitApproval          = 6
	ExitNotFound          = 7
	ExitInvalidInput      = 8
	ExitTimeout           = 124
	ExitCancelled         = 130
)

type exitError struct {
	code   int
	err    error
	silent bool
}

func (e *exitError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("exit %d", e.code)
	}
	return e.err.Error()
}

// usageError returns an error that exits with ExitUsage.
func usageError(format string, args ...any) error {
	return &exitError{code: ExitUsage, err: fmt.Errorf(format, args...)}
}

func exitCodeFor(err error) int {
	if errors.Is(err, client.ErrDaemonUnavailable) {
		return ExitDaemonUnavailable
	}
	if pe, ok := errors.AsType[*protocol.Error](err); ok {
		switch pe.Code {
		case protocol.CodePermissionDenied, protocol.CodeUnauthenticated, protocol.CodePrivilegeRequired:
			return ExitPermissionDenied
		case protocol.CodeCapabilityUnavailable:
			return ExitUnavailable
		case protocol.CodeApprovalRequired, protocol.CodeApprovalInvalid, protocol.CodeApprovalRejected:
			return ExitApproval
		case protocol.CodeNotFound, protocol.CodeActionNotFound:
			return ExitNotFound
		case protocol.CodeInvalidInput, protocol.CodeInvalidRequest, protocol.CodeDryRunUnsupported, protocol.CodeAmbiguous:
			return ExitInvalidInput
		case protocol.CodeTimeout:
			return ExitTimeout
		case protocol.CodeCancelled:
			return ExitCancelled
		}
	}
	if strings.Contains(err.Error(), "unknown command") || strings.Contains(err.Error(), "unknown flag") ||
		strings.Contains(err.Error(), "accepts ") || strings.Contains(err.Error(), "requires at least") {
		return ExitUsage
	}
	return ExitError
}

// jsonError is the stable shape of errors printed with --json.
type jsonError struct {
	Error *protocol.Error `json:"error"`
}

func writeJSONError(w io.Writer, err error) {
	pe := protocol.AsError(err)
	if errors.Is(err, client.ErrDaemonUnavailable) {
		pe = &protocol.Error{Code: "DAEMON_UNAVAILABLE", Message: "Personal OS daemon is not running; start it with `pc daemon start`"}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(jsonError{Error: pe}) // nothing useful to do if stdout is gone
}

// PrintJSON writes v as indented JSON on stdout.
func (a *App) PrintJSON(v any) error {
	enc := json.NewEncoder(a.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Output prints JSON when --json, otherwise calls human.
func (a *App) Output(v any, human func(w io.Writer)) error {
	if a.JSON {
		return a.PrintJSON(v)
	}
	human(a.Stdout)
	return nil
}

// Table returns a tabwriter for aligned human output. Call Flush.
func Table(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}

// KV prints aligned key/value pairs.
func KV(w io.Writer, pairs ...any) {
	t := Table(w)
	for i := 0; i+1 < len(pairs); i += 2 {
		fmt.Fprintf(t, "%v:\t%v\n", pairs[i], pairs[i+1])
	}
	t.Flush()
}

// Bytes renders a byte count in IEC units.
func Bytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// SizeBytes renders a signed size (as reported by APIs using int64); negative
// values mean "unknown".
func SizeBytes(n int64) string {
	if n < 0 {
		return "-"
	}
	return Bytes(uint64(n))
}

// isTerminal reports whether f is a terminal.
func isTerminal(f any) bool {
	file, ok := f.(*os.File)
	if !ok {
		return false
	}
	_, err := unix.IoctlGetTermios(int(file.Fd()), unix.TCGETS)
	return err == nil
}

// Color helpers honour --no-color and non-TTY stdout.
func (a *App) color(code, s string) string {
	if a.NoColor || !isTerminal(a.Stdout) {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (a *App) green(s string) string  { return a.color("32", s) }
func (a *App) yellow(s string) string { return a.color("33", s) }
func (a *App) red(s string) string    { return a.color("31", s) }
func (a *App) dim(s string) string    { return a.color("2", s) }

// statusColor colors availability/status words.
func (a *App) statusColor(s string) string {
	switch s {
	case protocol.Available, "ok", "active", "running", "completed", "approved", "pass":
		return a.green(s)
	case protocol.Degraded, protocol.PermissionRequired, "pending", "warn", "waiting_for_approval":
		return a.yellow(s)
	case protocol.Unavailable, "failed", "error", "rejected", "inactive", "fail":
		return a.red(s)
	}
	return s
}
