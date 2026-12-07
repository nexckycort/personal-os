// Package install implements `pc install`, `pc uninstall` and `pc upgrade`
// (local builds and verified release binaries).
//
// The installer is user-level only: it copies the running binary to
// ~/.local/bin/pc, writes systemd user units and prepares XDG directories. It
// never requires root, never installs distribution packages, never edits
// dotfiles and never enables lingering. The dashboard unit stays disabled.
package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/discovery"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/systemd"
)

// Units installed, in start order.
var Units = []string{"pc-daemon.service", "pc-dashboard.service"}

// Installer holds the target locations and host hooks.
type Installer struct {
	Paths   config.Paths
	BinPath string // ~/.local/bin/pc
	UnitDir string // ~/.config/systemd/user
	// Self is the binary being installed (os.Executable()).
	Self string
	// Systemctl runs `systemctl --user args...`; nil skips systemd steps.
	Systemctl func(ctx context.Context, args ...string) (string, error)
	Out       io.Writer
}

// DefaultLocations computes BinPath and UnitDir. prefix overrides the bin dir.
func DefaultLocations(prefix string) (binPath, unitDir string) {
	home, _ := os.UserHomeDir()
	bin := filepath.Join(home, ".local", "bin")
	if prefix != "" {
		bin = prefix
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" || !filepath.IsAbs(cfg) {
		cfg = filepath.Join(home, ".config")
	}
	return filepath.Join(bin, "pc"), filepath.Join(cfg, "systemd", "user")
}

func (in *Installer) logf(format string, a ...any) { fmt.Fprintf(in.Out, format+"\n", a...) }

// Install performs the installation steps. enable enables the daemon unit.
func (in *Installer) Install(ctx context.Context, enable bool) error {
	// 1. Environment
	env := discovery.Detect(linux.HostFS, linux.ExecRunner{})
	in.logf("• environment: %s, kernel %s, %s session, desktop %q", env.Distribution, env.Kernel, env.SessionType, env.Desktop)
	if !env.ArchBased {
		in.logf("  warning: %s is not Arch-based; package capabilities will be unavailable", env.DistributionID)
	}
	// 2. Dependencies (report only)
	var missing []string
	for _, t := range []string{"systemctl", "journalctl", "wpctl", "nmcli", "bluetoothctl", "pacman", "notify-send", "wl-copy"} {
		if !env.Tools[t] && !linux.Has(linux.ExecRunner{}, t) {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		in.logf("• optional tools missing (related capabilities will be unavailable): %s", strings.Join(missing, ", "))
	} else {
		in.logf("• dependencies: all common tools found")
	}
	// 3. Binary
	if err := in.installBinary(); err != nil {
		return err
	}
	// 4. XDG directories
	if err := in.Paths.EnsureDirs(); err != nil {
		return fmt.Errorf("prepare directories: %w", err)
	}
	in.logf("• directories: %s, %s, %s", in.Paths.ConfigDir, in.Paths.DataDir, in.Paths.StateDir)
	// 5. Units
	if err := in.writeUnits(); err != nil {
		return err
	}
	if in.Systemctl == nil {
		in.logf("• systemd: skipped (--no-systemd)")
		return nil
	}
	// 6. daemon-reload
	if out, err := in.Systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload: %w: %s", err, out)
	}
	in.logf("• systemd: user units reloaded")
	// 7. Enable daemon (dashboard stays disabled)
	if enable {
		if out, err := in.Systemctl(ctx, "enable", "pc-daemon.service"); err != nil {
			return fmt.Errorf("enable pc-daemon.service: %w: %s", err, out)
		}
		in.logf("• pc-daemon.service enabled (starts with your graphical session)")
	} else {
		in.logf("• pc-daemon.service installed but not enabled (enable later with `pc daemon enable`)")
	}
	in.logf("• pc-dashboard.service installed, disabled by default")
	return nil
}

func (in *Installer) installBinary() error {
	if same(in.Self, in.BinPath) {
		in.logf("• binary: already running from %s", in.BinPath)
		return nil
	}
	if err := copyAtomic(in.Self, in.BinPath, 0o755); err != nil {
		return fmt.Errorf("install binary: %w", err)
	}
	in.logf("• binary: installed %s", in.BinPath)
	return nil
}

func (in *Installer) writeUnits() error {
	// ~/.config/systemd/user is a standard, non-secret directory.
	if err := os.MkdirAll(in.UnitDir, 0o755); err != nil { //nolint:gosec // G301: conventional mode for the systemd user unit dir
		return err
	}
	for name, content := range systemd.Units() {
		c := RenderUnit(content, in.BinPath)
		dst := filepath.Join(in.UnitDir, name)
		if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, c) {
			continue
		}
		if err := writeAtomic(dst, c, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dst, err)
		}
	}
	in.logf("• units: written to %s", in.UnitDir)
	return nil
}

// RenderUnit points ExecStart at binPath when it is not the default location.
func RenderUnit(unit []byte, binPath string) []byte {
	home, _ := os.UserHomeDir()
	if binPath == filepath.Join(home, ".local", "bin", "pc") {
		return unit
	}
	return bytes.ReplaceAll(unit, []byte("%h/.local/bin/pc"), []byte(binPath))
}

// Uninstall stops and removes units and the binary. Data and configuration
// are kept unless purge is true (the caller must have confirmed).
func (in *Installer) Uninstall(ctx context.Context, purge bool) error {
	if in.Systemctl != nil {
		for _, u := range slices.Backward(Units) {

			// Best effort: a unit that is not loaded cannot be stopped or
			// disabled, and uninstall must still remove the files.
			for _, verb := range []string{"stop", "disable"} {
				if out, err := in.Systemctl(ctx, verb, u); err != nil {
					in.logf("• %s %s: %v %s", verb, u, err, out)
				}
			}
		}
	}
	for _, u := range Units {
		p := filepath.Join(in.UnitDir, u)
		if err := os.Remove(p); err == nil {
			in.logf("• removed %s", p)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if in.Systemctl != nil {
		if out, err := in.Systemctl(ctx, "daemon-reload"); err != nil {
			in.logf("• daemon-reload: %v %s", err, out)
		}
	}
	if err := os.Remove(in.BinPath); err == nil {
		in.logf("• removed %s", in.BinPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !purge {
		in.logf("• kept data and configuration (%s, %s); use --purge to delete them", in.Paths.ConfigDir, in.Paths.DataDir)
		return nil
	}
	for _, d := range []string{in.Paths.ConfigDir, in.Paths.DataDir, in.Paths.StateDir, in.Paths.CacheDir, in.Paths.RuntimeDir} {
		if !strings.HasSuffix(d, "personal-os") {
			return fmt.Errorf("refusing to delete unexpected path %s", d)
		}
		if err := os.RemoveAll(d); err != nil {
			return err
		}
		in.logf("• purged %s", d)
	}
	return nil
}

// Upgrade replaces the installed binary with the running one (a local build)
// and restarts active services. Nothing is downloaded.
func (in *Installer) Upgrade(ctx context.Context) error {
	if _, err := os.Stat(in.BinPath); err != nil {
		return fmt.Errorf("%s is not installed; run `pc install` first", in.BinPath)
	}
	if same(in.Self, in.BinPath) {
		return errors.New("this is the installed binary; run `pc upgrade --local` from a new build (e.g. ./dist/pc upgrade --local)")
	}
	if err := copyAtomic(in.Self, in.BinPath, 0o755); err != nil {
		return err
	}
	in.logf("• upgraded %s", in.BinPath)
	if err := in.writeUnits(); err != nil {
		return err
	}
	return in.restartActive(ctx)
}

// Replace writes bin (an already verified release binary) over the installed
// binary and restarts active services. The write is atomic: running
// processes keep the old inode until they restart.
func (in *Installer) Replace(ctx context.Context, bin []byte, label string) error {
	if _, err := os.Stat(in.BinPath); err != nil {
		return fmt.Errorf("%s is not installed; run `pc install` first", in.BinPath)
	}
	if err := writeAtomic(in.BinPath, bin, 0o755); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("cannot write %s (installed by a package manager or another user?): %w", in.BinPath, err)
		}
		return err
	}
	in.logf("• upgraded %s to %s", in.BinPath, label)
	return in.restartActive(ctx)
}

// restartActive reloads the user manager and restarts the pc units that are
// running, so they pick up the new binary.
func (in *Installer) restartActive(ctx context.Context) error {
	if in.Systemctl == nil {
		return nil
	}
	if out, err := in.Systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload: %w: %s", err, out)
	}
	for _, u := range Units {
		if st, _ := in.Systemctl(ctx, "is-active", u); st == "active" {
			if out, err := in.Systemctl(ctx, "restart", u); err != nil {
				return fmt.Errorf("restart %s: %w: %s", u, err, out)
			}
			in.logf("• restarted %s", u)
		}
	}
	return nil
}

func same(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

func copyAtomic(src, dst string, mode os.FileMode) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeAtomic(dst, b, mode)
}

// writeAtomic writes to a temp file in the same directory and renames it, so
// a running binary is never truncated in place.
func writeAtomic(dst string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil { //nolint:gosec // G301: ~/.local/bin must stay traversable (it is on PATH)
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
