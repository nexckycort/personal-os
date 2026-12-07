package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// fakeRunner simulates systemd: systemd-run marks a unit active, stop marks
// it inactive.
type fakeRunner struct {
	mu     sync.Mutex
	active map[string]bool
	calls  [][]string
}

func (f *fakeRunner) LookPath(n string) (string, error) { return "/usr/bin/" + n, nil }

func (f *fakeRunner) Run(_ context.Context, c linux.Command) (linux.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{c.Name}, c.Args...))
	if f.active == nil {
		f.active = map[string]bool{}
	}
	switch c.Name {
	case "systemd-run":
		for _, a := range c.Args {
			if u, ok := strings.CutPrefix(a, "--unit="); ok {
				f.active[u] = true
			}
		}
	case "systemctl":
		switch c.Args[1] {
		case "stop":
			f.active[c.Args[2]] = false
		case "show":
			var b strings.Builder
			for i, u := range c.Args[4:] {
				if i > 0 {
					b.WriteString("\n")
				}
				st := "inactive"
				pid := 0
				if f.active[u] {
					st, pid = "active", 100+i
				}
				fmt.Fprintf(&b, "LoadState=loaded\nActiveState=%s\nSubState=running\nMainPID=%d\nResult=success\nActiveEnterTimestamp=\n", st, pid)
			}
			return linux.Result{Stdout: []byte(b.String())}, nil
		}
	case "journalctl":
		return linux.Result{Stdout: []byte(`{"__REALTIME_TIMESTAMP":"1700000000000000","__CURSOR":"c1","_SYSTEMD_USER_UNIT":"pc-ws-demo-api.service","MESSAGE":"listening"}
{"__REALTIME_TIMESTAMP":"1700000001000000","__CURSOR":"c2","_SYSTEMD_USER_UNIT":"pc-ws-demo-api.service","MESSAGE":[104,105]}
`)}, nil
	}
	return linux.Result{}, nil
}

func newTestManager(t *testing.T) (*Manager, *fakeRunner, *actions.Registry) {
	db, err := database.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	proc := t.TempDir()
	os.MkdirAll(filepath.Join(proc, "net"), 0o755)
	os.WriteFile(filepath.Join(proc, "net", "tcp"), []byte("  sl  local_address rem_address   st\n   0: 0100007F:1F90 00000000:0000 0A 0\n"), 0o644)
	fr := &fakeRunner{}
	m := &Manager{DB: db.DB, FS: linux.FS{Proc: proc}, Runner: fr, Systemd: Systemd{Runner: fr}, Bus: events.New()}
	reg := actions.NewRegistry()
	RegisterWith(reg, m, nil)
	return m, fr, reg
}

func def() Definition {
	return Definition{
		Name: "demo", Root: "/tmp",
		Env: map[string]string{"NODE_ENV": "development"},
		Processes: []Process{
			{Name: "web", Command: "sh", Args: []string{"-c", "$(rm -rf /)"}, DependsOn: []string{"api"}},
			{Name: "api", Command: "sh", Args: []string{"x"}, Env: map[string]string{"PORT": "3000"}},
		},
	}
}

func TestValidateAndOrder(t *testing.T) {
	d := def()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	o, _ := d.Order()
	if o[0].Name != "api" || o[1].Name != "web" {
		t.Fatalf("order %v", o)
	}
	cyc := def()
	cyc.Processes[1].DependsOn = []string{"web"}
	if err := cyc.Validate(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle: %v", err)
	}
	bad := []func(*Definition){
		func(d *Definition) { d.Name = "Bad Name" },
		func(d *Definition) { d.Root = "relative" },
		func(d *Definition) { d.Processes[0].Command = "./run.sh" },
		func(d *Definition) { d.Processes[0].Cwd = "../.." },
		func(d *Definition) { d.Env = map[string]string{"A B": "x"} },
		func(d *Definition) { d.Processes[0].Health = &HealthCheck{Type: "http", URL: "http://evil.example/"} },
		func(d *Definition) { d.Processes[0].DependsOn = []string{"ghost"} },
	}
	for i, f := range bad {
		d := def()
		f(&d)
		if d.Validate() == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

func TestRunArgsNoShell(t *testing.T) {
	d := def()
	args := RunArgs(d, d.Processes[0], "/usr/bin/sh", "/usr/bin")
	sep := slices.Index(args, "--")
	if sep < 0 || args[sep+1] != "/usr/bin/sh" || args[sep+3] != "$(rm -rf /)" {
		t.Fatalf("args %v", args)
	}
	for _, want := range []string{"--user", "--unit=pc-ws-demo-web.service", "--collect", "--expand-environment=no", "--setenv=NODE_ENV=development", "--working-directory=/tmp"} {
		if !slices.Contains(args[:sep], want) {
			t.Errorf("missing %s in %v", want, args)
		}
	}
}

func TestParseShowAndJournal(t *testing.T) {
	st := ParseShow([]byte("LoadState=loaded\nActiveState=active\nMainPID=42\n\nLoadState=not-found\nActiveState=inactive\nMainPID=0\n"), []string{"a", "b"})
	if len(st) != 2 || !st[0].Running() || st[0].MainPID != 42 || st[1].Running() || st[1].Unit != "b" {
		t.Fatalf("%+v", st)
	}
	lines, cur, _ := ParseJournal([]byte(`{"__REALTIME_TIMESTAMP":"1","__CURSOR":"x","MESSAGE":[104,105]}` + "\n"))
	if len(lines) != 1 || lines[0].Message != "hi" || cur != "x" {
		t.Fatalf("%+v %s", lines, cur)
	}
}

func TestPorts(t *testing.T) {
	p := parseProcNetTCP([]byte("hdr\n 0: 00000000:0BB8 00000000:0000 0A x\n 1: 00000000:0050 01020304:1234 01 x\n"))
	if !p[3000] || p[80] {
		t.Fatalf("%v", p)
	}
}

func exec(t *testing.T, reg *actions.Registry, id string, in any) (any, error) {
	a, _ := reg.Get(id)
	b, _ := json.Marshal(in)
	if err := a.Validate(b); err != nil {
		return nil, err
	}
	return a.Run(context.Background(), b, &actions.Exec{})
}

func TestLifecycle(t *testing.T) {
	m, fr, reg := newTestManager(t)
	if _, err := exec(t, reg, "workspace.create", map[string]any{"definition": def()}); err != nil {
		t.Fatal(err)
	}
	if _, err := exec(t, reg, "workspace.create", map[string]any{"definition": def()}); protocol.AsError(err).Code != protocol.CodeConflict {
		t.Fatalf("dup: %v", err)
	}
	out, err := exec(t, reg, "workspace.start", map[string]any{"name": "demo"})
	if err != nil {
		t.Fatal(err)
	}
	sr := out.(StartResult)
	if !slices.Equal(sr.Started, []string{"api", "web"}) || sr.Status.State != "running" {
		t.Fatalf("%+v", sr)
	}
	// Second start skips running processes.
	out, _ = exec(t, reg, "workspace.start", map[string]any{"name": "demo"})
	if len(out.(StartResult).Skipped) != 2 {
		t.Fatalf("%+v", out)
	}
	if _, err := exec(t, reg, "workspace.delete", map[string]any{"name": "demo"}); err == nil {
		t.Fatal("deleted a running workspace")
	}
	out, err = exec(t, reg, "workspace.stop", map[string]any{"name": "demo"})
	if err != nil || !slices.Equal(out.(StopResult).Stopped, []string{"web", "api"}) {
		t.Fatalf("stop %+v %v", out, err)
	}
	for _, c := range fr.calls {
		if c[0] == "systemctl" && c[2] == "stop" && !strings.HasPrefix(c[3], "pc-ws-") {
			t.Fatalf("stopped foreign unit %v", c)
		}
	}
	out, err = exec(t, reg, "workspace.logs", map[string]any{"name": "demo"})
	if err != nil || len(out.(LogsOutput).Lines) != 2 || out.(LogsOutput).Cursor != "c2" {
		t.Fatalf("logs %+v %v", out, err)
	}
	m.Reconcile(context.Background())
	if _, err := exec(t, reg, "workspace.delete", map[string]any{"name": "demo"}); err != nil {
		t.Fatal(err)
	}
}

func TestPortConflict(t *testing.T) {
	_, _, reg := newTestManager(t)
	d := def()
	d.Processes[1].Port = 8080 // fixture /proc/net/tcp listens on 0x1F90 = 8080
	if _, err := exec(t, reg, "workspace.create", map[string]any{"definition": d}); err != nil {
		t.Fatal(err)
	}
	_, err := exec(t, reg, "workspace.start", map[string]any{"name": "demo"})
	if err == nil || protocol.AsError(err).Code != protocol.CodeConflict {
		t.Fatalf("expected conflict, got %v", err)
	}
}
