// Package packages implements the "packages" capability over pacman.
//
// Reads use pacman/checkupdates directly (checkupdates syncs into a temporary
// database and never touches the system's). Installs, removals and upgrades
// are dangerous, privileged (pkexec → polkit), require an approval, run as
// tasks, and never perform partial upgrades: install uses `-S --needed`
// without `-y`, and update is always a full `-Syu`.
package packages

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

var namePattern = regexp.MustCompile(`^[a-z0-9@_+][a-z0-9@._+-]{0,127}$`)

// ValidName reports whether s is a safe pacman package name/target.
func ValidName(s string) bool { return namePattern.MatchString(s) }

// Package is an installed or available package.
type Package struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Repo        string `json:"repo,omitempty"`
	Installed   bool   `json:"installed,omitempty"`
	Description string `json:"description,omitempty"`
}

// ParseQ parses `pacman -Q`.
func ParseQ(b []byte) []Package {
	out := []Package{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 {
			out = append(out, Package{Name: f[0], Version: f[1], Installed: true})
		}
	}
	return out
}

// ParseSs parses `pacman -Ss` output.
func ParseSs(b []byte) []Package {
	out := []Package{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if n := len(out); n > 0 {
				out[n-1].Description = strings.TrimSpace(line)
			}
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		repo, name, ok := strings.Cut(f[0], "/")
		if !ok {
			continue
		}
		out = append(out, Package{Repo: repo, Name: name, Version: f[1], Installed: strings.Contains(line, "[installed")})
	}
	return out
}

// ParseInfo parses `pacman -Qi`/`-Si` into one map per package.
func ParseInfo(b []byte) []map[string]string {
	var out []map[string]string
	cur := map[string]string{}
	last := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				out = append(out, cur)
				cur, last = map[string]string{}, ""
			}
			continue
		}
		if k, v, ok := strings.Cut(line, " : "); ok && !strings.HasPrefix(line, " ") {
			last = strings.TrimSpace(k)
			cur[last] = strings.TrimSpace(v)
		} else if last != "" {
			cur[last] += " " + strings.TrimSpace(line)
		}
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// Update is one pending update.
type Update struct {
	Name       string `json:"name"`
	OldVersion string `json:"old_version"`
	NewVersion string `json:"new_version"`
}

// ParseUpdates parses `checkupdates` ("name old -> new").
func ParseUpdates(b []byte) []Update {
	out := []Update{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 4 && f[2] == "->" {
			out = append(out, Update{Name: f[0], OldVersion: f[1], NewVersion: f[3]})
		}
	}
	return out
}

// InstallArgs returns the pacman arguments for an install (no -y: never a
// partial upgrade). dryRun uses --print, which needs no privileges.
func InstallArgs(pkgs []string, dryRun bool) []string {
	if dryRun {
		return append([]string{"-S", "--needed", "--print", "--"}, pkgs...)
	}
	return append([]string{"-S", "--needed", "--noconfirm", "--"}, pkgs...)
}

// RemoveArgs returns the pacman arguments for a removal (-Rs: also remove
// dependencies no longer needed; never -Rdd).
func RemoveArgs(pkgs []string, dryRun bool) []string {
	if dryRun {
		return append([]string{"-Rs", "--print", "--"}, pkgs...)
	}
	return append([]string{"-Rs", "--noconfirm", "--"}, pkgs...)
}

// UpdateArgs returns the pacman arguments for a full system upgrade. The
// dry-run variant (`-Su --print`) uses the current sync databases without
// refreshing them.
func UpdateArgs(dryRun bool) []string {
	if dryRun {
		return []string{"-Su", "--print"}
	}
	return []string{"-Syu", "--noconfirm"}
}

// PrivilegedCommand wraps pacman with pkexec.
func PrivilegedCommand(args []string) linux.Command {
	return linux.Command{Name: "pkexec", Args: append([]string{"pacman"}, args...), Timeout: 55 * time.Minute, MaxOutput: 8 << 20}
}

// SearchInput configures packages.search.
type SearchInput struct {
	Query string `json:"query" jsonschema:"search terms (regular expression per pacman -Ss)"`
}

// Validate implements actions.Validator.
func (s *SearchInput) Validate() error {
	q := strings.TrimSpace(s.Query)
	if q == "" || len(q) > 128 || strings.HasPrefix(q, "-") || strings.ContainsAny(q, "\x00\n") {
		return errors.New("query must be 1-128 characters and not start with '-'")
	}
	return nil
}

// NameInput targets one package.
type NameInput struct {
	Name string `json:"name" jsonschema:"package name"`
}

// Validate implements actions.Validator.
func (n *NameInput) Validate() error {
	if !ValidName(n.Name) {
		return errors.New("invalid package name")
	}
	return nil
}

// TargetsInput lists packages to install or remove.
type TargetsInput struct {
	Packages []string `json:"packages" jsonschema:"package names"`
}

// Validate implements actions.Validator.
func (t *TargetsInput) Validate() error {
	if len(t.Packages) == 0 || len(t.Packages) > 100 {
		return errors.New("between 1 and 100 packages required")
	}
	for _, p := range t.Packages {
		if !ValidName(p) {
			return fmt.Errorf("invalid package name %q", p)
		}
	}
	return nil
}

// ListOutput is the output of packages.list/search/orphans.
type ListOutput struct {
	Packages []Package `json:"packages"`
}

// InfoOutput is the output of packages.info.
type InfoOutput struct {
	Name      string            `json:"name"`
	Installed bool              `json:"installed"`
	Fields    map[string]string `json:"fields"`
}

// UpdatesOutput is the output of packages.updates.
type UpdatesOutput struct {
	Updates []Update `json:"updates"`
}

// ChangeOutput is the output of install/remove/update.
type ChangeOutput struct {
	DryRun  bool     `json:"dry_run"`
	Command []string `json:"command"`
	// Plan lists package files/targets pacman would act on (dry-run).
	Plan   []string `json:"plan,omitempty"`
	Output string   `json:"output,omitempty"`
}

func lines(b []byte) []string {
	out := []string{}
	for l := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func tail(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		s = "…" + s[len(s)-n:]
	}
	return s
}

func exitCode(err error) (int, bool) {
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Code == protocol.CodeExternalFailure {
		if c, ok := pe.Details["exit_code"].(int); ok {
			return c, true
		}
	}
	return 0, false
}

// Register adds the packages capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	reg.AddCapability(actions.Capability{
		ID: "packages", Description: "pacman packages: query, search, updates, orphans; privileged install/remove/upgrade via polkit",
		Check: capabilities.RequireTools(d.Runner, "pacman"),
	})
	pacman := func(ctx context.Context, args ...string) (linux.Result, error) {
		return d.Runner.Run(ctx, linux.Command{Name: "pacman", Args: args, Timeout: 60 * time.Second, MaxOutput: 16 << 20})
	}
	base := actions.Definition{Category: "packages", Capability: "packages", Risk: protocol.RiskRead, Permissions: []string{"packages.read"},
		Idempotent: true, Timeout: 60 * time.Second, Dependencies: []string{"pacman"}}

	def := base
	def.ID, def.Name, def.Description = "packages.list", "Installed packages", "All installed packages (pacman -Q)"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (ListOutput, error) {
		res, err := pacman(ctx, "-Q")
		if err != nil {
			return ListOutput{}, err
		}
		return ListOutput{Packages: ParseQ(res.Stdout)}, nil
	})

	def = base
	def.ID, def.Name, def.Description = "packages.search", "Search packages", "Search sync repositories (pacman -Ss)"
	actions.Register(reg, def, func(ctx context.Context, in SearchInput, _ *actions.Exec) (ListOutput, error) {
		res, err := pacman(ctx, "-Ss", "--", strings.TrimSpace(in.Query))
		if c, ok := exitCode(err); ok && c == 1 {
			return ListOutput{Packages: []Package{}}, nil // no matches
		}
		if err != nil {
			return ListOutput{}, err
		}
		return ListOutput{Packages: ParseSs(res.Stdout)}, nil
	})

	def = base
	def.ID, def.Name, def.Description = "packages.info", "Package info", "Details of an installed package (pacman -Qi) or a repository package (pacman -Si), including dependencies"
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (InfoOutput, error) {
		if res, err := pacman(ctx, "-Qi", "--", in.Name); err == nil {
			if infos := ParseInfo(res.Stdout); len(infos) > 0 {
				return InfoOutput{Name: in.Name, Installed: true, Fields: infos[0]}, nil
			}
		}
		res, err := pacman(ctx, "-Si", "--", in.Name)
		if err != nil {
			return InfoOutput{}, protocol.Errorf(protocol.CodeNotFound, "package %s not found", in.Name)
		}
		infos := ParseInfo(res.Stdout)
		if len(infos) == 0 {
			return InfoOutput{}, protocol.Errorf(protocol.CodeNotFound, "package %s not found", in.Name)
		}
		return InfoOutput{Name: in.Name, Fields: infos[0]}, nil
	})

	def = base
	def.ID, def.Name, def.Description, def.Dependencies = "packages.updates", "Pending updates", "Pending upgrades via checkupdates (uses a temporary database; never syncs the system database)", []string{"checkupdates"}
	def.Timeout = 3 * time.Minute
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (UpdatesOutput, error) {
		res, err := d.Runner.Run(ctx, linux.Command{Name: "checkupdates", Timeout: 170 * time.Second})
		if c, ok := exitCode(err); ok && c == 2 {
			return UpdatesOutput{Updates: []Update{}}, nil // checkupdates: no updates
		}
		if err != nil {
			return UpdatesOutput{}, err
		}
		return UpdatesOutput{Updates: ParseUpdates(res.Stdout)}, nil
	})

	def = base
	def.ID, def.Name, def.Description = "packages.orphans", "Orphan packages", "Dependencies no longer required by any package (pacman -Qdt)"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (ListOutput, error) {
		res, err := pacman(ctx, "-Qdt")
		if c, ok := exitCode(err); ok && c == 1 {
			return ListOutput{Packages: []Package{}}, nil // none
		}
		if err != nil {
			return ListOutput{}, err
		}
		return ListOutput{Packages: ParseQ(res.Stdout)}, nil
	})

	change := func(ctx context.Context, x *actions.Exec, args []string) (ChangeOutput, error) {
		if x.DryRun {
			res, err := pacman(ctx, args...)
			if err != nil {
				return ChangeOutput{}, err
			}
			return ChangeOutput{DryRun: true, Command: append([]string{"pacman"}, args...), Plan: lines(res.Stdout)}, nil
		}
		if !linux.Has(d.Runner, "pkexec") {
			return ChangeOutput{}, protocol.ErrUnavailable("pkexec (polkit) is required for package changes", "missing dependency").WithDetail("dependency", "polkit")
		}
		x.ReportProgress(0.05, "waiting for polkit authorization")
		cmd := PrivilegedCommand(args)
		res, err := d.Runner.Run(ctx, cmd)
		if c, ok := exitCode(err); ok && (c == 126 || c == 127) {
			return ChangeOutput{}, protocol.Errorf(protocol.CodePrivilegeRequired, "authorization was denied or dismissed")
		}
		if err != nil {
			return ChangeOutput{}, protocol.AsError(err).WithDetail("output", tail(res.Stdout, 2000))
		}
		x.ReportProgress(1, "done")
		return ChangeOutput{Command: append([]string{cmd.Name}, cmd.Args...), Output: tail(res.Stdout, 4000)}, nil
	}
	priv := base
	priv.Risk, priv.Privileged, priv.Idempotent, priv.Mode, priv.DryRun, priv.Timeout = protocol.RiskDangerous, true, false, protocol.ModeTask, true, time.Hour
	priv.Dependencies = []string{"pacman", "pkexec"}

	def = priv
	def.ID, def.Name, def.Permissions = "packages.install", "Install packages", []string{"packages.install"}
	def.Description = "Install packages with pacman -S --needed through polkit (never -Sy: no partial upgrades). Dry-run lists what would be downloaded."
	def.Summarize = func(raw json.RawMessage) string {
		var in TargetsInput
		if json.Unmarshal(raw, &in) != nil {
			return "install packages"
		}
		return "install packages: " + strings.Join(in.Packages, " ")
	}
	actions.Register(reg, def, func(ctx context.Context, in TargetsInput, x *actions.Exec) (ChangeOutput, error) {
		return change(ctx, x, InstallArgs(in.Packages, x.DryRun))
	})

	def = priv
	def.ID, def.Name, def.Permissions = "packages.remove", "Remove packages", []string{"packages.remove"}
	def.Description = "Remove packages and their unneeded dependencies (pacman -Rs) through polkit. Dry-run lists what would be removed."
	def.Summarize = func(raw json.RawMessage) string {
		var in TargetsInput
		if json.Unmarshal(raw, &in) != nil {
			return "remove packages"
		}
		return "remove packages: " + strings.Join(in.Packages, " ")
	}
	actions.Register(reg, def, func(ctx context.Context, in TargetsInput, x *actions.Exec) (ChangeOutput, error) {
		return change(ctx, x, RemoveArgs(in.Packages, x.DryRun))
	})

	def = priv
	def.ID, def.Name, def.Permissions = "packages.update", "Upgrade system", []string{"packages.update"}
	def.Description = "Full system upgrade (pacman -Syu) through polkit. Dry-run lists upgrades against the current sync databases without refreshing them."
	def.Summarize = func(json.RawMessage) string { return "full system upgrade (pacman -Syu)" }
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, x *actions.Exec) (ChangeOutput, error) {
		return change(ctx, x, UpdateArgs(x.DryRun))
	})
}
