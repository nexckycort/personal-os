package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/selfupdate"
)

func init() { addCommand(newUpgradeCmd) }

// UpgradeResult is the --json output of `pc upgrade`.
type UpgradeResult struct {
	Current         string `json:"current"`
	Target          string `json:"target,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	DevBuild        bool   `json:"dev_build"`
	Upgraded        bool   `json:"upgraded"`
	Binary          string `json:"binary,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
}

func newUpgradeCmd(app *App) *cobra.Command {
	var noSystemd, local, check, force bool
	var prefix, version string
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Update pc to the latest GitHub release and restart running services",
		Long: `Upgrade downloads the pc binary for this platform from GitHub Releases
(the latest stable release, or --version), verifies it against the release's
checksums.txt, atomically replaces the installed binary (~/.local/bin/pc by
default) and restarts the pc services that are running. It never uses sudo.

Development builds are not upgraded unless --force is given, so a newer local
build is not silently replaced by an older release. With --local, the running
binary (a local build) is installed instead and nothing is downloaded.`,
		Example: `  pc upgrade
  pc upgrade --check
  pc upgrade --version v0.2.0
  make build && ./dist/pc upgrade --local`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, err := app.installer(prefix, noSystemd)
			if err != nil {
				return err
			}
			if local {
				if check || force || version != "" {
					return usageError("--local cannot be combined with --check, --force or --version")
				}
				if err := in.Upgrade(cmd.Context()); err != nil {
					return err
				}
				return app.Output(UpgradeResult{Current: buildinfo.Version, Upgraded: true, Binary: in.BinPath}, func(io.Writer) {})
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			gh := selfupdate.New("pc/" + buildinfo.Version)
			res, bin, err := planUpgrade(ctx, gh, buildinfo.Version, version, check, force)
			if err != nil {
				return err
			}
			if bin != nil {
				if err := in.Replace(ctx, bin, "v"+res.Target); err != nil {
					return err
				}
				res.Upgraded, res.Binary = true, in.BinPath
			}
			return app.Output(res, func(w io.Writer) {
				switch {
				case res.Upgraded:
					fmt.Fprintf(w, "pc %s → v%s (sha256 %s)\n", res.Current, res.Target, res.SHA256)
				case res.DevBuild:
					fmt.Fprintf(w, "pc %s is a development build; latest release is v%s (`pc upgrade --force` installs it)\n", res.Current, res.Target)
				case res.UpdateAvailable:
					fmt.Fprintf(w, "update available: pc %s → v%s (run `pc upgrade`)\n", res.Current, res.Target)
				default:
					fmt.Fprintf(w, "pc %s is up to date (latest v%s)\n", res.Current, res.Target)
				}
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&check, "check", false, "only report whether an update is available")
	f.StringVar(&version, "version", "", "install this release (e.g. v0.2.0) instead of the latest")
	f.BoolVar(&force, "force", false, "allow upgrading a development build, reinstalling or downgrading")
	f.BoolVar(&local, "local", false, "install the running binary (a local build) instead of downloading")
	f.BoolVar(&noSystemd, "no-systemd", false, "do not call systemctl")
	f.StringVar(&prefix, "prefix", "", "binary directory (default ~/.local/bin)")
	return cmd
}

// planUpgrade resolves the target release, decides whether to install it and,
// if so, downloads and verifies it. bin is nil when nothing is installed.
func planUpgrade(ctx context.Context, gh *selfupdate.Client, current, want string, check, force bool) (UpgradeResult, []byte, error) {
	res := UpgradeResult{Current: current}
	var target selfupdate.Version
	if want != "" {
		v, ok := selfupdate.ParseVersion(want)
		if !ok {
			return res, nil, usageError("--version must look like v1.2.3")
		}
		target = v
	} else {
		v, err := gh.Latest(ctx)
		if errors.Is(err, selfupdate.ErrNotFound) {
			return res, nil, &exitError{code: ExitUnavailable, err: errors.New("no release published yet")}
		}
		if err != nil {
			return res, nil, err
		}
		target = v
	}
	res.Target = target.String()
	cur, curOK := selfupdate.ParseVersion(current)
	dev := !curOK || !cur.IsRelease()
	res.DevBuild = dev
	res.UpdateAvailable = dev || target.Compare(cur) > 0
	if check {
		return res, nil, nil
	}
	switch {
	case dev && !force:
		return res, nil, fmt.Errorf("pc %s is a development build; pass --force to replace it with v%s", current, target)
	case !dev && !force && want != "" && target.Compare(cur) < 0:
		return res, nil, fmt.Errorf("v%s is older than pc %s; pass --force to downgrade", target, current)
	case !dev && !force && target.Compare(cur) <= 0:
		res.UpdateAvailable = false
		return res, nil, nil
	}
	bin, sum, err := gh.Fetch(ctx, target)
	if errors.Is(err, selfupdate.ErrNotFound) {
		return res, nil, &exitError{code: ExitUnavailable, err: fmt.Errorf("release v%s or its %s asset was not found", target, gh.AssetName(target))}
	}
	if err != nil {
		return res, nil, err
	}
	res.SHA256 = sum
	return res, bin, nil
}
