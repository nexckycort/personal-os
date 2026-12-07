// Package buildinfo exposes version information injected at link time:
//
//	go build -ldflags "-X github.com/nexckycort/personal-os/internal/buildinfo.Version=v0.1.0 -X github.com/nexckycort/personal-os/internal/buildinfo.Commit=abc123"
package buildinfo

import "runtime/debug"

var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

func init() {
	if Commit != "" {
		return
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 12 {
				Commit = s.Value[:12]
			}
		}
	}
}
