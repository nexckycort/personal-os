package system

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DiskCounters are cumulative bytes for one block device.
type DiskCounters struct {
	Device       string
	ReadBytes    uint64
	WrittenBytes uint64
}

// ParseDiskstats parses /proc/diskstats. If isDisk is non-nil only devices
// for which it returns true are kept.
func ParseDiskstats(b []byte, isDisk func(string) bool) []DiskCounters {
	var out []DiskCounters
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 {
			continue
		}
		name := f[2]
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "zram") {
			continue
		}
		if isDisk != nil && !isDisk(name) {
			continue
		}
		rd, _ := strconv.ParseUint(f[5], 10, 64)
		wr, _ := strconv.ParseUint(f[9], 10, 64)
		out = append(out, DiskCounters{Device: name, ReadBytes: rd * 512, WrittenBytes: wr * 512})
	}
	return out
}

// ReadDiskCounters returns counters for whole disks (entries of /sys/block).
func (r Reader) ReadDiskCounters() []DiskCounters {
	b, err := r.FS.ReadProc("diskstats")
	if err != nil {
		return nil
	}
	return ParseDiskstats(b, func(n string) bool {
		_, err := os.Stat(filepath.Join(r.FS.Sys, "block", n))
		return err == nil
	})
}

// NetCounters are cumulative bytes for one interface.
type NetCounters struct {
	Interface string
	RxBytes   uint64
	TxBytes   uint64
}

// ParseNetDev parses /proc/net/dev.
func ParseNetDev(b []byte) []NetCounters {
	var out []NetCounters
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		rx, _ := strconv.ParseUint(f[0], 10, 64)
		tx, _ := strconv.ParseUint(f[8], 10, 64)
		out = append(out, NetCounters{Interface: strings.TrimSpace(name), RxBytes: rx, TxBytes: tx})
	}
	return out
}

// ReadNetCounters reads /proc/net/dev.
func (r Reader) ReadNetCounters() []NetCounters {
	b, err := r.FS.ReadProc("net/dev")
	if err != nil {
		return nil
	}
	return ParseNetDev(b)
}

// virtualIface reports bridges and veth pairs, which only duplicate traffic
// already counted on physical interfaces.
func (r Reader) virtualIface(name string) bool {
	if strings.HasPrefix(name, "veth") {
		return true
	}
	_, err := os.Stat(filepath.Join(r.FS.Sys, "class/net", name, "bridge"))
	return err == nil
}
