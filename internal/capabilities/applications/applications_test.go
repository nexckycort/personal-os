package applications

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities/windows"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixtureDirs(t *testing.T) []string {
	user, sys := t.TempDir(), t.TempDir()
	write(t, sys, "org.kde.konsole.desktop", "[Desktop Entry]\nType=Application\nName=Konsole\nName[es]=Consola\nGenericName=Terminal\nExec=konsole\nKeywords=shell;prompt;\nCategories=System;TerminalEmulator;\n")
	write(t, sys, "firefox.desktop", "[Desktop Entry]\nType=Application\nName=Firefox\nExec=/usr/lib/firefox/firefox %u\n[Desktop Action new-window]\nName=New Window\nExec=firefox --new-window\n")
	write(t, sys, "masked.desktop", "[Desktop Entry]\nType=Application\nName=Masked\nExec=masked\n")
	write(t, user, "masked.desktop", "[Desktop Entry]\nType=Application\nName=Masked\nHidden=true\n")
	write(t, sys, "helper.desktop", "[Desktop Entry]\nType=Application\nName=Helper\nExec=helper\nNoDisplay=true\n")
	write(t, sys, "gnome-only.desktop", "[Desktop Entry]\nType=Application\nName=Gnome Thing\nExec=gt\nOnlyShowIn=GNOME;\n")
	write(t, sys, "missing.desktop", "[Desktop Entry]\nType=Application\nName=Missing\nExec=missing\nTryExec=definitely-not-installed\n")
	write(t, sys, "link.desktop", "[Desktop Entry]\nType=Link\nName=A link\nURL=https://example.com\n")
	write(t, sys, "kde4/dolphin.desktop", "[Desktop Entry]\nType=Application\nName=Dolphin\nExec=env QT_X=1 dolphin %u\n")
	write(t, user, "firefox.desktop", "[Desktop Entry]\nType=Application\nName=Firefox (user)\nExec=firefox\n")
	return []string{user, sys}
}

func lookPath(n string) (string, error) {
	if n == "definitely-not-installed" {
		return "", fmt.Errorf("nope")
	}
	return "/usr/bin/" + n, nil
}

func TestIndex(t *testing.T) {
	es := Index(fixtureDirs(t), Locales("es_CO.UTF-8"), []string{"KDE"}, lookPath)
	ids := map[string]Entry{}
	for _, e := range es {
		ids[e.ID] = e
	}
	if _, ok := ids["masked.desktop"]; ok {
		t.Error("Hidden=true must mask lower-precedence entry")
	}
	if _, ok := ids["gnome-only.desktop"]; ok {
		t.Error("OnlyShowIn=GNOME shown on KDE")
	}
	if _, ok := ids["missing.desktop"]; ok {
		t.Error("TryExec missing should hide entry")
	}
	if _, ok := ids["link.desktop"]; ok {
		t.Error("Type=Link is not an application")
	}
	if ids["org.kde.konsole.desktop"].Name != "Consola" {
		t.Errorf("localized name: %q", ids["org.kde.konsole.desktop"].Name)
	}
	if ids["firefox.desktop"].Name != "Firefox (user)" {
		t.Error("user dir must take precedence")
	}
	if d := ids["kde4-dolphin.desktop"]; d.Program() != "dolphin" {
		t.Errorf("subdir id / env Exec: %+v %q", d, d.Program())
	}
	if !ids["helper.desktop"].NoDisplay {
		t.Error("NoDisplay not parsed")
	}
}

func TestSearchResolve(t *testing.T) {
	es := Index(fixtureDirs(t), nil, []string{"KDE"}, lookPath)
	if r := Search(es, "shell"); len(r) != 1 || r[0].ID != "org.kde.konsole.desktop" {
		t.Errorf("keyword search %+v", r)
	}
	if e, _ := Resolve(es, "konsole"); e.ID != "org.kde.konsole.desktop" {
		t.Errorf("resolve konsole → %+v", e)
	}
	if e, _ := Resolve(es, "firefox"); e.ID != "firefox.desktop" {
		t.Errorf("resolve firefox → %+v", e)
	}
	if e, c := Resolve(es, "zzz"); e.ID != "" || len(c) != 0 {
		t.Error("zzz must not resolve")
	}
}

type fakeRunner struct{ have map[string]bool }

func (f fakeRunner) LookPath(n string) (string, error) {
	if f.have[n] {
		return "/usr/bin/" + n, nil
	}
	return "", fmt.Errorf("no")
}
func (fakeRunner) Run(context.Context, linux.Command) (linux.Result, error) {
	return linux.Result{}, nil
}

func TestLauncherCommand(t *testing.T) {
	e := Entry{ID: "org.kde.konsole.desktop", Path: "/usr/share/applications/org.kde.konsole.desktop"}
	n, a, err := ScopeLauncher{Runner: fakeRunner{have: map[string]bool{"systemd-run": true, "gio": true}}}.Command(e)
	if err != nil || n != "systemd-run" || a[len(a)-1] != e.Path || !strings.HasPrefix(a[4], "--unit=app-personalos-org.kde.konsole-") {
		t.Errorf("%s %v %v", n, a, err)
	}
	if _, _, err := (ScopeLauncher{Runner: fakeRunner{}}).Command(e); err == nil {
		t.Error("expected unavailable without launchers")
	}
}

type fakeComp struct {
	ws     []windows.Window
	closed []string
}

func (f *fakeComp) Name() string { return "fake" }
func (f *fakeComp) Available(context.Context) protocol.Availability {
	return protocol.Availability{Status: protocol.Available}
}
func (f *fakeComp) List(context.Context) ([]windows.Window, error) { return f.ws, nil }
func (f *fakeComp) Do(_ context.Context, id, op string, _ int) error {
	f.closed = append(f.closed, op+" "+id)
	return nil
}

func mkProc(t *testing.T, root string, pid int, comm string, start int) {
	dir := filepath.Join(root, fmt.Sprint(pid))
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644)
	fields := make([]string, 22)
	for i := range fields {
		fields[i] = "0"
	}
	fields[19] = fmt.Sprint(start)
	os.WriteFile(filepath.Join(dir, "stat"), []byte(fmt.Sprintf("%d (%s) S %s\n", pid, comm, strings.Join(fields[:21], " "))), 0o644)
}

func TestClose(t *testing.T) {
	es := Index(fixtureDirs(t), nil, []string{"KDE"}, lookPath)
	proc := t.TempDir()
	mkProc(t, proc, 4242, "dolphin", 777)
	comp := &fakeComp{ws: []windows.Window{
		{ID: "{a}", App: "org.kde.konsole", DesktopFile: "org.kde.konsole", PID: 10},
		{ID: "{b}", App: "org.kde.konsole", DesktopFile: "org.kde.konsole", PID: 10},
	}}
	var signalled []int
	ad := Deps{
		Entries:    func(context.Context) []Entry { return es },
		Compositor: func(context.Context) windows.Compositor { return comp },
		ProcRoot:   proc, UID: os.Getuid(),
		Signal: func(pid int, s syscall.Signal) error { signalled = append(signalled, pid); return nil },
	}
	reg := actions.NewRegistry()
	RegisterWith(reg, ad)
	a, _ := reg.Get("applications.close")
	if !a.Def.RequiresConfirmation {
		t.Error("close must require confirmation")
	}
	out, err := a.Run(context.Background(), json.RawMessage(`{"app":"konsole"}`), &actions.Exec{})
	if err != nil || out.(Closed).WindowsClosed != 2 || len(signalled) != 0 {
		t.Fatalf("graceful: %+v %v", out, err)
	}
	// dolphin has no windows: matched by process, SIGTERM after identity check.
	out, err = a.Run(context.Background(), json.RawMessage(`{"app":"dolphin"}`), &actions.Exec{})
	if err != nil || out.(Closed).Method != "sigterm" || len(signalled) != 1 || signalled[0] != 4242 {
		t.Fatalf("sigterm: %+v %v %v", out, err, signalled)
	}
	if _, err := a.Run(context.Background(), json.RawMessage(`{"app":"firefox"}`), &actions.Exec{}); protocol.AsError(err).Code != protocol.CodeNotFound {
		t.Errorf("not running: %v", err)
	}
	r, _ := reg.Get("applications.running")
	rl, _ := r.Run(context.Background(), json.RawMessage(`{}`), &actions.Exec{})
	if len(rl.(RunningList).Applications) != 2 {
		t.Errorf("running %+v", rl)
	}
}
