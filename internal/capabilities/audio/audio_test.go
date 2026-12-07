package audio

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
)

type fakeRunner struct {
	mu    sync.Mutex
	dump  []byte
	calls [][]string
}

func (f *fakeRunner) LookPath(name string) (string, error) { return "/usr/bin/" + name, nil }
func (f *fakeRunner) Run(_ context.Context, c linux.Command) (linux.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{c.Name}, c.Args...))
	if c.Name == "pw-dump" {
		return linux.Result{Stdout: f.dump}, nil
	}
	return linux.Result{}, nil
}

func fixture(t *testing.T) []byte {
	b, err := os.ReadFile("testdata/pw-dump.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParsePWDump(t *testing.T) {
	s, err := ParsePWDump(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Server, "PipeWire ") {
		t.Errorf("server = %q", s.Server)
	}
	if len(s.Outputs) != 4 || len(s.Inputs) != 2 {
		t.Fatalf("outputs=%d inputs=%d", len(s.Outputs), len(s.Inputs))
	}
	out, ok := s.Default("output")
	if !ok || out.ID != 61 || out.Nick != "Speaker" || out.Volume != 100 {
		t.Errorf("default output = %+v", out)
	}
	// channelVolumes 0.063997 is 40% on the cubic scale (matches wpctl).
	hdmi, _, err := s.Resolve("output", "59")
	if err != nil || hdmi.Volume != 40 {
		t.Errorf("hdmi = %+v err=%v", hdmi, err)
	}
	if in, ok := s.Default("input"); !ok || in.ID != 78 {
		t.Errorf("default input = %+v", in)
	}
}

func TestResolve(t *testing.T) {
	s, _ := ParsePWDump(fixture(t))
	if _, cands, err := s.Resolve("output", "hdmi"); err == nil || len(cands) != 3 {
		t.Errorf("expected ambiguity, got %v %d", err, len(cands))
	}
	if d, _, err := s.Resolve("output", "speaker"); err != nil || d.ID != 61 {
		t.Errorf("speaker: %+v %v", d, err)
	}
	if _, _, err := s.Resolve("output", "nope"); err == nil {
		t.Error("expected not found")
	}
	if _, _, err := s.Resolve("input", "61"); err == nil {
		t.Error("sink id must not resolve as input")
	}
}

func TestLinearToPercent(t *testing.T) {
	for in, want := range map[float64]int{0: 0, 1: 100, 0.125: 50, 3.375: 150} {
		if got := LinearToPercent(in); got != want {
			t.Errorf("%v → %d want %d", in, got, want)
		}
	}
}

func run(t *testing.T, reg *actions.Registry, id string, input string, dry bool) (any, error) {
	t.Helper()
	a, ok := reg.Get(id)
	if !ok {
		t.Fatalf("missing %s", id)
	}
	if err := a.Validate(json.RawMessage(input)); err != nil {
		return nil, err
	}
	return a.Run(context.Background(), json.RawMessage(input), &actions.Exec{DryRun: dry})
}

func TestActions(t *testing.T) {
	f := &fakeRunner{dump: fixture(t)}
	reg := actions.NewRegistry()
	Register(reg, capabilities.Deps{Runner: f})

	if _, err := run(t, reg, "audio.volume.set", `{"volume":151}`, false); err == nil {
		t.Error("volume 151 must be rejected")
	}
	if _, err := run(t, reg, "audio.volume.set", `{"volume":30,"extra":1}`, false); err == nil {
		t.Error("unknown field must be rejected")
	}

	out, err := run(t, reg, "audio.volume.set", `{"volume":30}`, true)
	if err != nil {
		t.Fatal(err)
	}
	if st := out.(VolumeState); st.Applied || st.Volume != 30 || *st.Previous != 100 {
		t.Errorf("dry-run state %+v", st)
	}
	for _, c := range f.calls {
		if c[0] == "wpctl" {
			t.Fatalf("dry-run executed %v", c)
		}
	}

	if _, err := run(t, reg, "audio.volume.set", `{"volume":30}`, false); err != nil {
		t.Fatal(err)
	}
	want := "wpctl set-volume -l 1.5 61 0.30"
	if !hasCall(f, want) {
		t.Errorf("missing %q in %v", want, f.calls)
	}

	if _, err := run(t, reg, "audio.volume.up", `{"step":80}`, false); err != nil {
		t.Fatal(err)
	}
	if !hasCall(f, "wpctl set-volume -l 1.5 61 1.50") {
		t.Errorf("volume up must clamp to 150: %v", f.calls)
	}
	if _, err := run(t, reg, "audio.mute", `{"input":true}`, false); err != nil {
		t.Fatal(err)
	}
	if !hasCall(f, "wpctl set-mute 78 1") {
		t.Errorf("mute input: %v", f.calls)
	}
	if _, err := run(t, reg, "audio.outputs.set", `{"device":"hdmi"}`, false); err == nil {
		t.Error("ambiguous device must fail")
	}
}

func hasCall(f *fakeRunner, s string) bool {
	for _, c := range f.calls {
		if strings.Join(c, " ") == s {
			return true
		}
	}
	return false
}
