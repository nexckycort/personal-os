package services

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

type fakeRunner struct {
	calls []string
	out   map[string]string
}

func (f *fakeRunner) LookPath(n string) (string, error) { return "/usr/bin/" + n, nil }
func (f *fakeRunner) Run(_ context.Context, c linux.Command) (linux.Result, error) {
	key := c.Name + " " + strings.Join(c.Args, " ")
	f.calls = append(f.calls, key)
	for prefix, out := range f.out {
		if strings.HasPrefix(key, prefix) {
			return linux.Result{Stdout: []byte(out)}, nil
		}
	}
	return linux.Result{}, nil
}

func TestUnitName(t *testing.T) {
	for in, want := range map[string]string{"nginx": "nginx.service", "foo.timer": "foo.timer", "getty@tty1.service": "getty@tty1.service"} {
		if got, err := UnitName(in); err != nil || got != want {
			t.Errorf("%s → %s %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "-x", "--help", "a b", "a;b", "../x", "x\n"} {
		if _, err := UnitName(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestParsers(t *testing.T) {
	us, err := ParseList([]byte(`[{"unit":"a.service","load":"loaded","active":"active","sub":"running","job":"","description":"A"}]`))
	if err != nil || len(us) != 1 || us[0].Sub != "running" {
		t.Fatalf("%+v %v", us, err)
	}
	s := ParseShow("user", []byte("Id=pipewire.service\nActiveState=active\nSubState=running\nLoadState=loaded\nMainPID=3176\nMemoryCurrent=8700000\nActiveEnterTimestamp=Sun 2026-11-15\nNRestarts=2\n"))
	if s.Unit != "pipewire.service" || s.MainPID != 3176 || *s.MemoryBytes != 8700000 || s.Restarts != 2 || s.Since == "" {
		t.Fatalf("%+v", s)
	}
	if s := ParseShow("user", []byte("MemoryCurrent=[not set]\n")); s.MemoryBytes != nil {
		t.Fatal("not set memory")
	}
	es := ParseJournal([]byte(`{"MESSAGE":"hello","PRIORITY":"6","_PID":"42","__REALTIME_TIMESTAMP":"1700000000000000","_SYSTEMD_UNIT":"x.service"}
{"MESSAGE":[104,105],"PRIORITY":"3"}
garbage`))
	if len(es) != 2 || es[0].Message != "hello" || es[0].PID != 42 || es[0].Time.Unix() != 1700000000 || es[1].Message != "hi" {
		t.Fatalf("%+v", es)
	}
}

func TestArgs(t *testing.T) {
	if a := strings.Join(ListArgs(ListInput{}), " "); !strings.HasPrefix(a, "--user list-units --type=service") {
		t.Fatal(a)
	}
	if a := strings.Join(ListArgs(ListInput{Scope: "system", State: "failed"}), " "); strings.Contains(a, "--user") || !strings.Contains(a, "--state=failed") {
		t.Fatal(a)
	}
	a := LogArgs(LogsInput{Name: "nginx", Scope: "system", Lines: 5, Since: "1 hour ago"}, true)
	if strings.Join(a, " ") != "-u nginx.service -n 5 --no-pager -o json --since 1 hour ago -f" {
		t.Fatal(a)
	}
	bad := LogsInput{Name: "x", Since: "--grep=foo"}
	if bad.Validate() == nil {
		t.Fatal("option injection via since accepted")
	}
}

func run(t *testing.T, reg *actions.Registry, id string, input any) (any, error) {
	t.Helper()
	a, ok := reg.Get(id)
	if !ok {
		t.Fatalf("missing %s", id)
	}
	raw, _ := json.Marshal(input)
	if err := a.Validate(raw); err != nil {
		return nil, err
	}
	return a.Run(context.Background(), raw, &actions.Exec{})
}

func TestStartCommandConstruction(t *testing.T) {
	fr := &fakeRunner{out: map[string]string{"systemctl show": "Id=nginx.service\nLoadState=loaded\nActiveState=active\n"}}
	reg := actions.NewRegistry()
	Register(reg, capabilities.Deps{Runner: fr})
	if _, err := run(t, reg, "services.restart", NameInput{Name: "nginx", Scope: "system"}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range fr.calls {
		if c == "systemctl restart -- nginx.service" {
			found = true
		}
	}
	if !found {
		t.Fatalf("calls: %v", fr.calls)
	}
	_, err := run(t, reg, "services.stop", NameInput{Name: "pc-daemon"})
	if protocol.AsError(err).Code != protocol.CodePermissionDenied {
		t.Fatalf("self stop: %v", err)
	}
	if _, err := run(t, reg, "services.start", map[string]any{"name": "nginx", "scope": "root"}); err == nil {
		t.Fatal("invalid scope accepted")
	}
}
