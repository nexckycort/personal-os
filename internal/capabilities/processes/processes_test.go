package processes

import (
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func TestParseStatWeirdComm(t *testing.T) {
	line := "1234 (my (weird) proc) S 1 1234 1234 0 -1 4194560 100 0 0 0 250 50 0 0 20 0 3 0 98765 1000000 512 18446744073709551615\n"
	st, err := ParseStat([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	if st.PID != 1234 || st.Comm != "my (weird) proc" || st.State != "S" || st.PPID != 1 || st.UTime != 250 || st.STime != 50 || st.Threads != 3 || st.StartTicks != 98765 || st.RSSPages != 512 {
		t.Fatalf("%+v", st)
	}
	for _, bad := range []string{"", "12 noparen", "12 (x) S 1"} {
		if _, err := ParseStat([]byte(bad)); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestFilterSortLimit(t *testing.T) {
	ps := []Process{
		{PID: 3, Name: "firefox", Command: "/usr/lib/firefox", User: "me", CPUPercent: 5, RSSBytes: 300},
		{PID: 1, Name: "systemd", Command: "/sbin/init", User: "root", CPUPercent: 0, RSSBytes: 10},
		{PID: 2, Name: "code", Command: "/opt/code --type=renderer", User: "me", CPUPercent: 50, RSSBytes: 100},
	}
	l := Filter(ps, ListInput{})
	if l.Total != 3 || l.Processes[0].PID != 2 {
		t.Fatalf("cpu sort: %+v", l)
	}
	if l := Filter(ps, ListInput{Sort: "mem", Limit: 1}); len(l.Processes) != 1 || l.Processes[0].PID != 3 || l.Total != 3 {
		t.Fatalf("mem sort/limit: %+v", l)
	}
	if l := Filter(ps, ListInput{Filter: "RENDERER"}); l.Total != 1 || l.Processes[0].PID != 2 {
		t.Fatalf("filter: %+v", l)
	}
	if l := Filter(ps, ListInput{User: "root", Sort: "pid"}); l.Total != 1 {
		t.Fatalf("user: %+v", l)
	}
	bad := ListInput{Sort: "x"}
	if bad.Validate() == nil {
		t.Fatal("invalid sort accepted")
	}
}

func TestTerminateValidation(t *testing.T) {
	for _, in := range []TerminateInput{{PID: 1}, {PID: 0}, {PID: 10, Signal: "STOP"}} {
		if in.Validate() == nil {
			t.Errorf("accepted %+v", in)
		}
	}
	ok := TerminateInput{PID: 10, Signal: "sigkill"}
	if ok.Validate() != nil || ok.SignalName() != "KILL" {
		t.Fatal("SIGKILL spelling")
	}
	if (&TerminateInput{PID: 10}).SignalName() != "TERM" {
		t.Fatal("default must be TERM")
	}
}

func code(err error) string { return protocol.AsError(err).Code }

// TestTerminateOwnChild signals a child process spawned by the test only.
func TestTerminateOwnChild(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip("sleep unavailable:", err)
	}
	defer cmd.Process.Kill()
	r := &Reader{FS: linux.HostFS}
	term := Terminator{R: r, SelfPID: os.Getpid(), UID: os.Getuid()}

	if _, err := term.Terminate(TerminateInput{PID: os.Getpid()}); code(err) != protocol.CodePermissionDenied {
		t.Fatalf("self: %v", err)
	}
	if _, err := term.Terminate(TerminateInput{PID: cmd.Process.Pid, StartTicks: 1}); code(err) != protocol.CodeConflict {
		t.Fatalf("pid reuse guard: %v", err)
	}
	other := Terminator{R: r, SelfPID: os.Getpid(), UID: os.Getuid() + 1}
	if _, err := other.Terminate(TerminateInput{PID: cmd.Process.Pid}); code(err) != protocol.CodePermissionDenied {
		t.Fatalf("foreign uid: %v", err)
	}
	// Start returns after fork; the child shows the test binary's name until
	// it has exec'd sleep, so wait for that before checking.
	var d Details
	var err error
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if d, err = r.Inspect(cmd.Process.Pid); err == nil && d.Name == "sleep" {
			break
		}
	}
	if err != nil || d.Name != "sleep" {
		t.Fatalf("inspect: %+v %v", d, err)
	}
	res, err := term.Terminate(TerminateInput{PID: cmd.Process.Pid, StartTicks: d.StartTicks})
	if err != nil || !res.Sent || res.Signal != "SIGTERM" {
		t.Fatalf("terminate: %+v %v", res, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit after SIGTERM")
	}
	if _, err := term.Terminate(TerminateInput{PID: cmd.Process.Pid}); code(err) != protocol.CodeNotFound {
		t.Fatalf("exited: %v", err)
	}
}

func TestSnapshotLive(t *testing.T) {
	r := &Reader{FS: linux.HostFS}
	ps, err := r.Snapshot(t.Context(), 0)
	if err != nil || len(ps) == 0 {
		t.Fatalf("%d %v", len(ps), err)
	}
	found := false
	for _, p := range ps {
		if p.PID == os.Getpid() {
			found = p.UID == os.Getuid() && p.Command != ""
		}
	}
	if !found {
		t.Fatal("own process missing")
	}
}

func TestStartTime(t *testing.T) {
	boot := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := startTime(boot, 150); !got.Equal(boot.Add(1500 * time.Millisecond)) {
		t.Fatalf("150 ticks: %v", got)
	}
	// Five years of uptime: the old math (ticks * time.Second / 100) clamped
	// after ~2.9 years and returned a wrong time.
	fiveYears := uint64(5*365*24*3600) * clkTck
	if got := startTime(boot, fiveYears); !got.Equal(boot.Add(5 * 365 * 24 * time.Hour)) {
		t.Fatalf("5 years: %v", got)
	}
	if !startTime(boot, math.MaxUint64).IsZero() || !startTime(time.Time{}, 150).IsZero() {
		t.Fatal("out-of-range ticks or unknown boot must give the zero time")
	}
}
