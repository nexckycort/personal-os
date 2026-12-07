package settings

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// fakeRunner answers `kcmshell6 --list` in English, or in Spanish when the
// command sets LC_ALL=es_MX.UTF-8.
type fakeRunner struct{ en, es []byte }

func (f fakeRunner) Run(_ context.Context, c linux.Command) (linux.Result, error) {
	if c.Name != "kcmshell6" || strings.Join(c.Args, " ") != "--list" {
		return linux.Result{}, errors.New("unexpected command " + c.Name)
	}
	if slices.Contains(c.Env, "LC_ALL=es_MX.UTF-8") {
		return linux.Result{Stdout: f.es}, nil
	}
	return linux.Result{Stdout: f.en}, nil
}

func (fakeRunner) LookPath(name string) (string, error) {
	if name == "systemsettings" || name == "kcmshell6" {
		return "/usr/bin/" + name, nil
	}
	return "", exec.ErrNotFound
}

func fixture(t *testing.T, lang string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/kcmshell6-list-" + lang + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func merged(t *testing.T) []Panel {
	return MergeLocalized(ParsePanels(fixture(t, "C")), ParsePanels(fixture(t, "es")))
}

func TestParseAndMatch(t *testing.T) {
	ps := merged(t)
	if len(ps) < 90 || ps[0].ID != "kcm_about-distro" || ps[0].Description == "" || ps[0].DescriptionEN == "" {
		t.Fatalf("parsed %d panels, first %+v", len(ps), ps[0])
	}
	for q, want := range map[string]string{
		"kcm_bluetooth":            "kcm_bluetooth",
		"bluetooth":                "kcm_bluetooth", // kcm_ prefix optional
		"powerdevilprofilesconfig": "kcm_powerdevilprofilesconfig",
		"BLUETOOTH":                "kcm_bluetooth",                // unique case-insensitive substring
		"Power Management":         "kcm_powerdevilprofilesconfig", // English description
		"gestión de energía":       "kcm_powerdevilprofilesconfig", // localized description
	} {
		p, err := Match(ps, q)
		if err != nil || p.ID != want {
			t.Errorf("Match(%q) = %v, %v; want %s", q, p.ID, err, want)
		}
	}
	if _, err := Match(ps, "energía"); protocol.AsError(err).Code != protocol.CodeAmbiguous {
		t.Errorf("ambiguous term: %v", err)
	}
	if _, err := Match(ps, "no-such-panel-xyz"); protocol.AsError(err).Code != protocol.CodeNotFound {
		t.Errorf("unknown panel: %v", err)
	}
}

func TestOpen(t *testing.T) {
	sp := &capabilities.FakeSpawner{}
	reg := actions.NewRegistry()
	registerWith(reg, fakeRunner{en: fixture(t, "C"), es: fixture(t, "es")}, sp, "es_MX.UTF-8")
	run := func(in string) (any, error) {
		a, _ := reg.Get("settings.open")
		if err := a.Validate(json.RawMessage(in)); err != nil {
			return nil, err
		}
		return a.Run(context.Background(), json.RawMessage(in), &actions.Exec{})
	}

	if out, err := run(`{"panel":"bluetooth"}`); err != nil || out.(Opened).Panel != "kcm_bluetooth" {
		t.Fatalf("open bluetooth: %v %v", out, err)
	}
	if out, err := run(`{"panel":"gestión de energía"}`); err != nil || out.(Opened).Panel != "kcm_powerdevilprofilesconfig" {
		t.Fatalf("open by Spanish name: %v %v", out, err)
	}
	sp.Calls = sp.Calls[:1]
	if _, err := run(`{}`); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemsettings systemsettings kcm_bluetooth", "systemsettings systemsettings"}
	if len(sp.Calls) != 2 || strings.Join(sp.Calls[0], " ") != want[0] || strings.Join(sp.Calls[1], " ") != want[1] {
		t.Fatalf("spawned %v", sp.Calls)
	}
	for _, bad := range []string{`{"panel":"--args=x"}`, `{"panel":"energía"}`, `{"panel":"zzz-none"}`} {
		if _, err := run(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if len(sp.Calls) != 2 {
		t.Fatalf("rejected inputs spawned: %v", sp.Calls)
	}

	a, _ := reg.Get("settings.panels")
	out, err := a.Run(context.Background(), json.RawMessage(`{"query":"bluetooth"}`), &actions.Exec{})
	if err != nil || len(out.(PanelsOutput).Panels) != 1 {
		t.Fatalf("panels: %v %v", out, err)
	}
}
