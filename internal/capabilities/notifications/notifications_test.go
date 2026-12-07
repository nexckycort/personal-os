package notifications

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
)

type fake struct{ got []Notification }

func (f *fake) Available(context.Context) error { return nil }
func (f *fake) Send(_ context.Context, n Notification) (uint32, error) {
	f.got = append(f.got, n)
	return 7, nil
}

func TestSend(t *testing.T) {
	f := &fake{}
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)
	a, _ := reg.Get("notifications.send")
	for _, bad := range []string{`{}`, `{"summary":""}`, `{"summary":"x","urgency":"loud"}`, `{"summary":"x","timeout_ms":-1}`} {
		if a.Validate(json.RawMessage(bad)) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	in := json.RawMessage(`{"summary":"Build completed","body":"ok","urgency":"critical"}`)
	if err := a.Validate(in); err != nil {
		t.Fatal(err)
	}
	out, err := a.Run(context.Background(), in, &actions.Exec{})
	if err != nil || out.(Sent).ID != 7 {
		t.Fatal(out, err)
	}
	n := f.got[0]
	if n.AppName != "Personal OS" || n.Urgency != 2 || n.TimeoutMS != -1 || n.Body != "ok" {
		t.Errorf("%+v", n)
	}
}
