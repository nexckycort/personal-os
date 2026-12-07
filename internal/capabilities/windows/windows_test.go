package windows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

const listFixture = `[
 {"id":"{a}","title":"~ : zsh — Konsole","app":"org.kde.konsole","desktop_file":"org.kde.konsole","pid":10,"active":false,"minimized":false,"full_screen":false,"desktops":[1],"output":"eDP-1","geometry":{"x":1,"y":2,"width":3,"height":4}},
 {"id":"{b}","title":"Inbox - Mozilla Firefox","app":"firefox","desktop_file":"firefox","pid":20,"active":true,"minimized":false,"full_screen":false,"desktops":[1],"output":"eDP-1","geometry":{"x":0,"y":0,"width":10,"height":10}},
 {"id":"{c}","title":"Docs - Mozilla Firefox","app":"firefox","desktop_file":"firefox","pid":20,"active":false,"minimized":true,"full_screen":false,"desktops":null,"output":"eDP-1","geometry":{"x":0,"y":0,"width":10,"height":10}}
]`

type fakeComp struct {
	ws  []Window
	ops []string
}

func (f *fakeComp) Name() string { return "fake" }
func (f *fakeComp) Available(context.Context) protocol.Availability {
	return protocol.Availability{Status: protocol.Available}
}
func (f *fakeComp) List(context.Context) ([]Window, error) { return f.ws, nil }
func (f *fakeComp) Do(_ context.Context, id, op string, d int) error {
	f.ops = append(f.ops, op+" "+id)
	return nil
}

func TestParseAndResolve(t *testing.T) {
	ws, err := ParseWindows([]byte(listFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 3 || ws[2].Desktops == nil {
		t.Fatalf("%+v", ws)
	}
	if m := Resolve(ws, "firefox"); len(m) != 2 {
		t.Errorf("firefox → %d", len(m))
	}
	if m := Resolve(ws, "konsole"); len(m) != 1 || m[0].ID != "{a}" {
		t.Errorf("konsole (last dotted segment) → %+v", m)
	}
	if m := Resolve(ws, "docs"); len(m) != 1 || m[0].ID != "{c}" {
		t.Errorf("title → %+v", m)
	}
	if m := Resolve(ws, "{b}"); len(m) != 1 {
		t.Errorf("id → %+v", m)
	}
}

func TestScriptsEscapeInput(t *testing.T) {
	evil := `"); callDBus("x"); ("`
	body, err := OpBody(evil, "close", 0)
	if err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(evil)
	if !strings.Contains(body, "pcFind("+string(quoted)+")") {
		t.Fatalf("id not embedded as JSON literal: %s", body)
	}
	s := BuildScript(":1.42", "tok", body)
	for _, want := range []string{`callDBus(":1.42"`, `"/org/personalos/KWinBridge"`, `"tok"`, "function pcAll"} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %s", want)
		}
	}
	if _, err := OpBody("{a}", "explode", 0); err == nil {
		t.Error("unknown op accepted")
	}
	if b, _ := OpBody("{a}", "move", 2); !strings.Contains(b, "var n = 2;") {
		t.Errorf("move body: %s", b)
	}
}

func exec(t *testing.T, reg *actions.Registry, id, in string) (any, error) {
	a, _ := reg.Get(id)
	if err := a.Validate(json.RawMessage(in)); err != nil {
		return nil, err
	}
	return a.Run(context.Background(), json.RawMessage(in), &actions.Exec{})
}

func TestActions(t *testing.T) {
	ws, _ := ParseWindows([]byte(listFixture))
	f := &fakeComp{ws: ws}
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)

	if _, err := exec(t, reg, "windows.focus", `{"window":"firefox"}`); err != nil {
		t.Errorf("focus same-app should pick first: %v", err)
	}
	_, err := exec(t, reg, "windows.close", `{"window":"firefox"}`)
	if pe := protocol.AsError(err); pe == nil || pe.Code != protocol.CodeAmbiguous {
		t.Errorf("close must be unambiguous, got %v", err)
	}
	if _, err := exec(t, reg, "windows.move", `{"window":"{a}","desktop":2}`); err != nil {
		t.Error(err)
	}
	if _, err := exec(t, reg, "windows.move", `{"window":"{a}","desktop":0}`); err == nil {
		t.Error("desktop 0 accepted")
	}
	if _, err := exec(t, reg, "windows.minimize", `{"window":"nothing"}`); protocol.AsError(err).Code != protocol.CodeNotFound {
		t.Errorf("expected not found: %v", err)
	}
	if strings.Join(f.ops, ",") != "focus {b},move {a}" {
		t.Errorf("ops = %v", f.ops)
	}
	a, _ := reg.Get("windows.close")
	if !reg.Describe(context.Background(), a).RequiresConfirmation {
		t.Error("windows.close must require confirmation")
	}
}
