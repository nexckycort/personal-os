package desktop

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
)

func TestParseDesktops(t *testing.T) {
	v := [][]any{{uint32(1), "id-b", "Escritorio 2"}, {uint32(0), "id-a", "Escritorio 1"}}
	ds, err := ParseDesktops(v, "id-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 || ds[0].Number != 1 || !ds[0].Current || ds[1].Name != "Escritorio 2" {
		t.Fatalf("%+v", ds)
	}
	if _, err := ParseDesktops("nope", ""); err == nil {
		t.Error("expected type error")
	}
	if d, ok := pick(ds, "2"); !ok || d.ID != "id-b" {
		t.Errorf("pick by number: %+v", d)
	}
	if d, ok := pick(ds, "Escritorio 1"); !ok || d.ID != "id-a" {
		t.Errorf("pick by name: %+v", d)
	}
	if _, ok := pick(ds, "3"); ok {
		t.Error("3 must not exist")
	}
}

type fakeDesktops struct{ switched string }

func (f *fakeDesktops) List(context.Context) ([]VirtualDesktop, error) {
	return []VirtualDesktop{{Number: 1, ID: "a", Name: "One", Current: true}, {Number: 2, ID: "b", Name: "Two"}}, nil
}
func (f *fakeDesktops) Switch(_ context.Context, id string) error { f.switched = id; return nil }

func TestActions(t *testing.T) {
	f := &fakeDesktops{}
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)
	a, _ := reg.Get("desktop.workspace.switch")
	in := json.RawMessage(`{"workspace":"2"}`)
	if err := a.Validate(in); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), in, &actions.Exec{}); err != nil || f.switched != "b" {
		t.Fatalf("switch: %v %q", err, f.switched)
	}
	s, _ := reg.Get("desktop.screenshot")
	if err := s.Validate(json.RawMessage(`{"destination":"/etc"}`)); err == nil {
		t.Error("arbitrary destinations must be rejected")
	}
	if err := s.Validate(json.RawMessage(`{"mode":"region"}`)); err == nil {
		t.Error("unsupported mode accepted")
	}
}
