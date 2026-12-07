package display

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func TestParseKScreen(t *testing.T) {
	b, err := os.ReadFile("testdata/kscreen.json")
	if err != nil {
		t.Fatal(err)
	}
	ds, err := ParseKScreen(b)
	if err != nil {
		t.Fatal(err)
	}
	d := ds[0]
	if d.Name != "eDP-1" || !d.Internal || !d.Primary || d.Width != 1920 || d.Height != 1200 || d.RefreshHz != 60 || d.Rotation != "normal" {
		t.Errorf("%+v", d)
	}
}

func TestReadDRM(t *testing.T) {
	root := t.TempDir()
	mk := func(name, status, modes string) {
		dir := filepath.Join(root, "class/drm", name)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "status"), []byte(status+"\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "enabled"), []byte("enabled\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "modes"), []byte(modes), 0o644)
	}
	mk("card1-eDP-1", "connected", "1920x1200\n1600x1200\n")
	mk("card1-HDMI-A-1", "disconnected", "")
	ds, err := ReadDRM(root)
	if err != nil || len(ds) != 2 {
		t.Fatal(ds, err)
	}
	if ds[0].Name != "HDMI-A-1" || ds[0].Connected || ds[1].Width != 1920 || !ds[1].Internal {
		t.Errorf("%+v", ds)
	}
}

func TestDDCParsing(t *testing.T) {
	out := "Display 1\n   I2C bus:  /dev/i2c-3\n   Monitor:             DEL:DELL U2415:ABC\n\nInvalid display\n   I2C bus:          /dev/i2c-10\n   Monitor:          CSO::\n\nDisplay 2\n   I2C bus:  /dev/i2c-4\n"
	m := ParseDetect(out)
	if len(m) != 2 || m["1"] != "DELL U2415" || m["2"] != "Display 2" {
		t.Errorf("%v", m)
	}
	c, mx, err := ParseGetVCP("VCP 10 C 50 100\n")
	if err != nil || c != 50 || mx != 100 {
		t.Error(c, mx, err)
	}
	if _, _, err := ParseGetVCP("garbage"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestSysfsList(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "class/backlight/intel_backlight")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "brightness"), []byte("52364\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "max_brightness"), []byte("174545\n"), 0o644)
	ps, _ := Sysfs{Root: root}.List(context.Background())
	if len(ps) != 1 || ps[0].Percent != 30 {
		t.Errorf("%+v", ps)
	}
}

type fakeB struct {
	panels []Panel
	set    map[string]int
}

func (f *fakeB) Name() string                                { return "fake" }
func (f *fakeB) List(context.Context) ([]Panel, error)       { return f.panels, nil }
func (f *fakeB) Set(_ context.Context, p Panel, v int) error { f.set[p.ID] = v; return nil }

func TestBrightnessActions(t *testing.T) {
	f := &fakeB{panels: []Panel{{ID: "display1", Label: "Built-in", Internal: true, Value: 3000, Max: 10000, Percent: 30}, {ID: "ddc-1", Label: "DELL U2415", Max: 100}}, set: map[string]int{}}
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)
	a, _ := reg.Get("display.brightness.set")
	if a.Validate(json.RawMessage(`{"percent":0}`)) == nil {
		t.Error("0% accepted")
	}
	out, err := a.Run(context.Background(), json.RawMessage(`{"percent":50}`), &actions.Exec{DryRun: true})
	if err != nil || len(f.set) != 0 || out.(Panel).Value != 5000 {
		t.Fatalf("dry-run: %v %v %v", out, err, f.set)
	}
	if _, err := a.Run(context.Background(), json.RawMessage(`{"percent":40,"display":"dell"}`), &actions.Exec{}); err != nil || f.set["ddc-1"] != 40 {
		t.Fatalf("set dell: %v %v", err, f.set)
	}
	_, err = a.Run(context.Background(), json.RawMessage(`{"percent":40,"display":"lg"}`), &actions.Exec{})
	if protocol.AsError(err).Code != protocol.CodeNotFound {
		t.Errorf("expected not found: %v", err)
	}
}
