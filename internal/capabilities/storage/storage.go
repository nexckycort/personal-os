// Package storage implements the "storage" capability: block devices
// (lsblk), mounts (/proc/self/mountinfo), filesystem usage (statfs) and
// SMART health (smartctl). It never partitions or formats anything.
package storage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// BlockDevice is one lsblk node.
type BlockDevice struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Type        string   `json:"type"`
	Size        uint64   `json:"size_bytes"`
	Model       string   `json:"model,omitempty"`
	Serial      string   `json:"serial,omitempty"`
	FSType      string   `json:"fstype,omitempty"`
	Label       string   `json:"label,omitempty"`
	UUID        string   `json:"uuid,omitempty"`
	Mountpoints []string `json:"mountpoints"`
	Removable   bool     `json:"removable"`
	ReadOnly    bool     `json:"read_only"`
	Transport   string   `json:"transport,omitempty"`
	// Parent is the name of the parent device ("" for top-level disks).
	// The tree is flattened (depth-first) because schemas cannot be recursive.
	Parent string `json:"parent,omitempty"`
	Depth  int    `json:"depth"`
}

// Disks is the output of storage.disks.
type Disks struct {
	Devices []BlockDevice `json:"devices"`
}

type lsblkNode struct {
	Name        string      `json:"name"`
	Path        string      `json:"path"`
	Type        string      `json:"type"`
	Size        json.Number `json:"size"`
	Model       *string     `json:"model"`
	Serial      *string     `json:"serial"`
	FSType      *string     `json:"fstype"`
	Label       *string     `json:"label"`
	UUID        *string     `json:"uuid"`
	Mountpoints []*string   `json:"mountpoints"`
	RM          any         `json:"rm"`
	RO          any         `json:"ro"`
	Tran        *string     `json:"tran"`
	Children    []lsblkNode `json:"children"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "1" || t == "true"
	case float64:
		return t != 0
	}
	return false
}

func convert(n lsblkNode, parent string, depth int, out *[]BlockDevice) {
	size, _ := strconv.ParseUint(n.Size.String(), 10, 64)
	d := BlockDevice{Name: n.Name, Path: n.Path, Type: n.Type, Size: size, Model: str(n.Model), Serial: str(n.Serial),
		FSType: str(n.FSType), Label: str(n.Label), UUID: str(n.UUID), Removable: truthy(n.RM), ReadOnly: truthy(n.RO),
		Transport: str(n.Tran), Mountpoints: []string{}, Parent: parent, Depth: depth}
	for _, m := range n.Mountpoints {
		if m != nil && *m != "" {
			d.Mountpoints = append(d.Mountpoints, *m)
		}
	}
	*out = append(*out, d)
	for _, c := range n.Children {
		convert(c, n.Name, depth+1, out)
	}
}

// ParseLsblk parses `lsblk -J -b -o ...` output.
func ParseLsblk(b []byte) ([]BlockDevice, error) {
	var doc struct {
		BlockDevices []lsblkNode `json:"blockdevices"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse lsblk: %w", err)
	}
	out := []BlockDevice{}
	for _, n := range doc.BlockDevices {
		convert(n, "", 0, &out)
	}
	return out, nil
}

// LsblkArgs is the exact lsblk invocation used.
var LsblkArgs = []string{"-J", "-b", "-o", "NAME,PATH,TYPE,SIZE,MODEL,SERIAL,FSTYPE,LABEL,UUID,MOUNTPOINTS,RM,RO,TRAN"}

// ListDisks runs lsblk.
func ListDisks(ctx context.Context, r linux.Runner) ([]BlockDevice, error) {
	res, err := r.Run(ctx, linux.Command{Name: "lsblk", Args: LsblkArgs, Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	return ParseLsblk(res.Stdout)
}

// Mount is one entry of /proc/self/mountinfo.
type Mount struct {
	MountPoint string `json:"mount_point"`
	Source     string `json:"source"`
	FSType     string `json:"fstype"`
	Options    string `json:"options"`
	Root       string `json:"root"`
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ParseMountinfo parses /proc/self/mountinfo.
func ParseMountinfo(b []byte) []Mount {
	var out []Mount
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		pre, post, ok := strings.Cut(sc.Text(), " - ")
		if !ok {
			continue
		}
		f := strings.Fields(pre)
		g := strings.Fields(post)
		if len(f) < 6 || len(g) < 2 {
			continue
		}
		out = append(out, Mount{Root: unescape(f[3]), MountPoint: unescape(f[4]), Options: f[5], FSType: g[0], Source: unescape(g[1])})
	}
	return out
}

// pseudo filesystems excluded from usage reports.
var pseudoFS = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true, "cgroup": true, "cgroup2": true,
	"securityfs": true, "pstore": true, "efivarfs": true, "bpf": true, "debugfs": true, "tracefs": true,
	"configfs": true, "fusectl": true, "mqueue": true, "hugetlbfs": true, "autofs": true, "binfmt_misc": true,
	"ramfs": true, "nsfs": true, "overlay": true, "squashfs": true, "fuse.portal": true, "rpc_pipefs": true,
}

// IsPhysical reports whether a mount is backed by real storage.
func IsPhysical(m Mount) bool {
	if pseudoFS[m.FSType] || strings.HasPrefix(m.FSType, "fuse.") && m.FSType != "fuse.sshfs" {
		return false
	}
	return strings.HasPrefix(m.Source, "/dev/") || m.FSType == "zfs" || m.FSType == "nfs" || m.FSType == "nfs4" || m.FSType == "cifs" || m.FSType == "fuseblk" || m.FSType == "fuse.sshfs"
}

// ReadMounts reads mountinfo from a (fixture-capable) proc root.
func ReadMounts(fs linux.FS) ([]Mount, error) {
	b, err := fs.ReadProc("self/mountinfo")
	if err != nil {
		return nil, err
	}
	return ParseMountinfo(b), nil
}

// Usage is filesystem usage for one mounted filesystem.
type Usage struct {
	MountPoint  string   `json:"mount_point"`
	Source      string   `json:"source"`
	FSType      string   `json:"fstype"`
	Total       uint64   `json:"total_bytes"`
	Used        uint64   `json:"used_bytes"`
	Available   uint64   `json:"available_bytes"`
	UsedPercent float64  `json:"used_percent"`
	Inodes      uint64   `json:"inodes_total"`
	InodesFree  uint64   `json:"inodes_free"`
	Also        []string `json:"also_mounted_at,omitempty"`
}

// FSUsage stats every physical mount, deduplicating filesystems mounted at
// several points (e.g. btrfs subvolumes) by filesystem ID.
func FSUsage(mounts []Mount) []Usage {
	type key struct{ a, b int32 }
	seen := map[key]int{}
	seenSrc := map[string]int{}
	out := []Usage{}
	ms := make([]Mount, 0, len(mounts))
	for _, m := range mounts {
		if IsPhysical(m) {
			ms = append(ms, m)
		}
	}
	sort.SliceStable(ms, func(i, j int) bool { return len(ms[i].MountPoint) < len(ms[j].MountPoint) })
	for _, m := range ms {
		var st unix.Statfs_t
		if err := unix.Statfs(m.MountPoint, &st); err != nil {
			continue
		}
		// btrfs reports a distinct fsid per subvolume, so block-device
		// sources are deduplicated by device path instead.
		k := key{st.Fsid.Val[0], st.Fsid.Val[1]}
		if strings.HasPrefix(m.Source, "/dev/") {
			k = key{}
			if i, ok := seenSrc[m.Source]; ok {
				out[i].Also = append(out[i].Also, m.MountPoint)
				continue
			}
			seenSrc[m.Source] = len(out)
		}
		if i, ok := seen[k]; ok && (k != key{}) {
			out[i].Also = append(out[i].Also, m.MountPoint)
			continue
		}
		if st.Bsize <= 0 {
			continue // not a real block filesystem
		}
		bs := uint64(st.Bsize)
		u := Usage{MountPoint: m.MountPoint, Source: m.Source, FSType: m.FSType, Total: st.Blocks * bs,
			Available: st.Bavail * bs, Inodes: st.Files, InodesFree: st.Ffree}
		u.Used = (st.Blocks - st.Bfree) * bs
		if denom := u.Used + u.Available; denom > 0 {
			u.UsedPercent = float64(int64(float64(u.Used)/float64(denom)*10000+0.5)) / 100
		}
		if k != (key{}) {
			seen[k] = len(out)
		}
		out = append(out, u)
	}
	return out
}

// SmartReport is SMART health for one device.
type SmartReport struct {
	Device       string          `json:"device"`
	Model        string          `json:"model,omitempty"`
	Passed       *bool           `json:"passed,omitempty"`
	TemperatureC *float64        `json:"temperature_celsius,omitempty"`
	PowerOnHours *int64          `json:"power_on_hours,omitempty"`
	PercentUsed  *int64          `json:"percentage_used,omitempty"`
	Error        *protocol.Error `json:"error,omitempty"`
}

// Health is the output of storage.health.
type Health struct {
	Status  string        `json:"status"` // ok|degraded|unavailable
	Devices []SmartReport `json:"devices"`
}

// ParseSmartctl parses `smartctl -j -H -A` output.
func ParseSmartctl(device string, b []byte) SmartReport {
	var doc struct {
		ModelName   string `json:"model_name"`
		SmartStatus *struct {
			Passed bool `json:"passed"`
		} `json:"smart_status"`
		Temperature *struct {
			Current float64 `json:"current"`
		} `json:"temperature"`
		PowerOnTime *struct {
			Hours int64 `json:"hours"`
		} `json:"power_on_time"`
		NVMe *struct {
			PercentageUsed int64 `json:"percentage_used"`
		} `json:"nvme_smart_health_information_log"`
		Smartctl struct {
			ExitStatus int `json:"exit_status"`
			Messages   []struct {
				String   string `json:"string"`
				Severity string `json:"severity"`
			} `json:"messages"`
		} `json:"smartctl"`
	}
	r := SmartReport{Device: device}
	if err := json.Unmarshal(b, &doc); err != nil {
		r.Error = protocol.Errorf(protocol.CodeExternalFailure, "invalid smartctl output")
		return r
	}
	r.Model = doc.ModelName
	if doc.SmartStatus != nil {
		p := doc.SmartStatus.Passed
		r.Passed = &p
	}
	if doc.Temperature != nil {
		t := doc.Temperature.Current
		r.TemperatureC = &t
	}
	if doc.PowerOnTime != nil {
		h := doc.PowerOnTime.Hours
		r.PowerOnHours = &h
	}
	if doc.NVMe != nil {
		p := doc.NVMe.PercentageUsed
		r.PercentUsed = &p
	}
	if r.Passed == nil {
		msg := "smartctl returned no health data"
		code := protocol.CodeExternalFailure
		for _, m := range doc.Smartctl.Messages {
			msg = m.String
			if strings.Contains(strings.ToLower(m.String), "permission denied") || strings.Contains(m.String, "Operation not permitted") {
				code = protocol.CodePrivilegeRequired
			}
		}
		r.Error = protocol.Errorf(code, "%s", msg)
	}
	return r
}

var devicePattern = func(s string) bool {
	if !strings.HasPrefix(s, "/dev/") || strings.Contains(s, "..") || strings.ContainsAny(s, " \t\n") {
		return false
	}
	return true
}

// DisksInput filters storage.disks.
type DisksInput struct {
	All bool `json:"all,omitempty" jsonschema:"include zram, loop and ram devices"`
}

// UsageInput filters storage.usage.
type UsageInput struct{}

// HealthInput selects a device for storage.health.
type HealthInput struct {
	Device string `json:"device,omitempty" jsonschema:"block device path such as /dev/nvme0n1; default all disks"`
}

// Validate implements actions.Validator.
func (h *HealthInput) Validate() error {
	if h.Device != "" && !devicePattern(h.Device) {
		return errors.New("device must be a /dev path")
	}
	return nil
}

// MountsOutput is the output of storage.mounts.
type MountsOutput struct {
	Mounts []Mount `json:"mounts"`
}

// UsageOutput is the output of storage.usage.
type UsageOutput struct {
	Filesystems []Usage `json:"filesystems"`
}

// MountsInput filters storage.mounts.
type MountsInput struct {
	All bool `json:"all,omitempty" jsonschema:"include pseudo filesystems (proc, tmpfs, cgroup...)"`
}

// Register adds the storage capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	reg.AddCapability(actions.Capability{
		ID: "storage", Description: "Block devices, mounts, filesystem usage and SMART health",
		Check: capabilities.RequireTools(d.Runner, "lsblk"),
	})
	base := actions.Definition{Category: "storage", Capability: "storage", Risk: protocol.RiskRead, Permissions: []string{"storage.read"}, Idempotent: true, Timeout: 15 * time.Second}

	def := base
	def.ID, def.Name, def.Description, def.Dependencies = "storage.disks", "Disks", "Block devices and partitions (lsblk)", []string{"lsblk"}
	actions.Register(reg, def, func(ctx context.Context, in DisksInput, _ *actions.Exec) (Disks, error) {
		devs, err := ListDisks(ctx, d.Runner)
		if err != nil {
			return Disks{}, err
		}
		out := Disks{Devices: []BlockDevice{}}
		skip := false
		for _, dv := range devs {
			if dv.Depth == 0 {
				skip = !in.All && (dv.Type == "loop" || strings.HasPrefix(dv.Name, "zram") || strings.HasPrefix(dv.Name, "ram"))
			}
			if !skip {
				out.Devices = append(out.Devices, dv)
			}
		}
		return out, nil
	})

	def = base
	def.ID, def.Name, def.Description = "storage.mounts", "Mounts", "Mounted filesystems from /proc/self/mountinfo"
	actions.Register(reg, def, func(ctx context.Context, in MountsInput, _ *actions.Exec) (MountsOutput, error) {
		ms, err := ReadMounts(d.FS)
		if err != nil {
			return MountsOutput{}, err
		}
		out := MountsOutput{Mounts: []Mount{}}
		for _, m := range ms {
			if in.All || IsPhysical(m) {
				out.Mounts = append(out.Mounts, m)
			}
		}
		return out, nil
	})

	def = base
	def.ID, def.Name, def.Description = "storage.usage", "Disk usage", "Used and free space per filesystem (statfs)"
	actions.Register(reg, def, func(ctx context.Context, _ UsageInput, _ *actions.Exec) (UsageOutput, error) {
		ms, err := ReadMounts(d.FS)
		if err != nil {
			return UsageOutput{}, err
		}
		return UsageOutput{Filesystems: FSUsage(ms)}, nil
	})

	def = base
	def.ID, def.Name, def.Description, def.Dependencies = "storage.health", "Disk health", "SMART health via smartctl (usually requires root; reports PRIVILEGE_REQUIRED otherwise)", []string{"smartctl"}
	def.Timeout = 60 * time.Second
	actions.Register(reg, def, func(ctx context.Context, in HealthInput, _ *actions.Exec) (Health, error) {
		if !linux.Has(d.Runner, "smartctl") {
			return Health{}, protocol.ErrUnavailable("smartctl is not installed", "missing dependency").WithDetail("dependency", "smartctl").WithDetail("package", "smartmontools")
		}
		devices := []string{}
		if in.Device != "" {
			devices = append(devices, in.Device)
		} else {
			devs, err := ListDisks(ctx, d.Runner)
			if err != nil {
				return Health{}, err
			}
			for _, dv := range devs {
				if dv.Type == "disk" && !strings.HasPrefix(dv.Name, "zram") && !strings.HasPrefix(dv.Name, "ram") {
					devices = append(devices, dv.Path)
				}
			}
		}
		out := Health{Status: "ok", Devices: []SmartReport{}}
		failures := 0
		for _, dev := range devices {
			res, err := d.Runner.Run(ctx, linux.Command{Name: "smartctl", Args: SmartctlArgs(dev), Timeout: 20 * time.Second})
			var rep SmartReport
			if len(res.Stdout) > 0 {
				rep = ParseSmartctl(dev, res.Stdout)
			} else {
				rep = SmartReport{Device: dev, Error: protocol.AsError(err)}
			}
			if rep.Error == nil && os.Geteuid() != 0 && rep.Passed == nil {
				rep.Error = protocol.Errorf(protocol.CodePrivilegeRequired, "SMART data requires root")
			}
			if rep.Error != nil {
				failures++
			}
			out.Devices = append(out.Devices, rep)
		}
		for _, r := range out.Devices {
			if r.Passed != nil && !*r.Passed {
				out.Status = "failing"
			}
		}
		if out.Status == "ok" && failures > 0 {
			out.Status = "degraded"
			if failures == len(out.Devices) {
				out.Status = "unavailable"
			}
		}
		return out, nil
	})
}

// SmartctlArgs is the exact smartctl invocation (read-only queries).
func SmartctlArgs(dev string) []string { return []string{"-j", "-H", "-A", "-i", "--", dev} }
