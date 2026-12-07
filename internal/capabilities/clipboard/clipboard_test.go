package clipboard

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

type runner struct {
	types, text string
	emptyErr    bool
}

func (r runner) LookPath(n string) (string, error) { return "/usr/bin/" + n, nil }
func (r runner) Run(_ context.Context, c linux.Command) (linux.Result, error) {
	if r.emptyErr {
		return linux.Result{}, protocol.Errorf(protocol.CodeExternalFailure, "wl-paste exited with code 1").WithDetail("stderr", "Nothing is copied")
	}
	if c.Args[0] == "--list-types" {
		return linux.Result{Stdout: []byte(r.types)}, nil
	}
	out := []byte(r.text)
	if c.MaxOutput > 0 && len(out) > c.MaxOutput {
		out = out[:c.MaxOutput]
	}
	return linux.Result{Stdout: out}, nil
}

type fixed struct {
	Wayland
	set []byte
}

func (f *fixed) Set(_ context.Context, b []byte) error { f.set = b; return nil }

func get(t *testing.T, r runner) Content {
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, &fixed{Runner: r})
	a, _ := reg.Get("clipboard.get")
	out, err := a.Run(context.Background(), json.RawMessage(`{}`), &actions.Exec{})
	if err != nil {
		t.Fatal(err)
	}
	return out.(Content)
}

func TestGet(t *testing.T) {
	c := get(t, runner{types: "text/plain;charset=utf-8\nTEXT\n", text: "hello"})
	if c.Text != "hello" || c.Empty || c.Truncated {
		t.Errorf("%+v", c)
	}
	if c := get(t, runner{emptyErr: true}); !c.Empty {
		t.Errorf("empty: %+v", c)
	}
	if c := get(t, runner{types: "image/png\n"}); !c.Binary || c.Text != "" {
		t.Errorf("binary: %+v", c)
	}
	big := strings.Repeat("x", MaxRead+10)
	if c := get(t, runner{types: "text/plain\n", text: big}); !c.Truncated || c.Bytes != MaxRead {
		t.Errorf("truncation: bytes=%d truncated=%v", c.Bytes, c.Truncated)
	}
}

func TestSetSummaryHidesContent(t *testing.T) {
	f := &fixed{}
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)
	a, _ := reg.Get("clipboard.set")
	in := json.RawMessage(`{"text":"secret-password"}`)
	if err := a.Validate(in); err != nil {
		t.Fatal(err)
	}
	if s := a.Def.Summarize(in); strings.Contains(s, "secret") {
		t.Errorf("summary leaks content: %s", s)
	}
	if _, err := a.Run(context.Background(), in, &actions.Exec{}); err != nil || string(f.set) != "secret-password" {
		t.Fatal(err)
	}
	if g, _ := reg.Get("clipboard.get"); g.Def.Permissions[0] != "clipboard.read" {
		t.Error("clipboard.get must require clipboard.read")
	}
}
