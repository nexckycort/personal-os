package media

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

type fakeBus struct {
	players map[string][2]map[string]dbus.Variant
	calls   []string
}

func (f *fakeBus) Names(context.Context) ([]string, error) {
	out := []string{"org.freedesktop.Notifications"}
	for n := range f.players {
		out = append(out, n)
	}
	return out, nil
}
func (f *fakeBus) Props(_ context.Context, name, iface string) (map[string]dbus.Variant, error) {
	if iface == rootIface {
		return f.players[name][0], nil
	}
	return f.players[name][1], nil
}
func (f *fakeBus) Call(_ context.Context, name, m string) error {
	f.calls = append(f.calls, name+" "+m)
	return nil
}

func player(identity, status, title string) [2]map[string]dbus.Variant {
	return [2]map[string]dbus.Variant{
		{"Identity": dbus.MakeVariant(identity)},
		{"PlaybackStatus": dbus.MakeVariant(status), "CanControl": dbus.MakeVariant(true), "Position": dbus.MakeVariant(int64(5_000_000)),
			"Metadata": dbus.MakeVariant(map[string]dbus.Variant{
				"xesam:title": dbus.MakeVariant(title), "xesam:artist": dbus.MakeVariant([]string{"A", "B"}), "mpris:length": dbus.MakeVariant(int64(180_000_000)),
			})},
	}
}

func TestPlayers(t *testing.T) {
	f := &fakeBus{players: map[string][2]map[string]dbus.Variant{
		"org.mpris.MediaPlayer2.chromium.instance1": player("Chromium", "Paused", "Video"),
		"org.mpris.MediaPlayer2.spotify":            player("Spotify", "Playing", "Song"),
	}}
	ps, _, err := Players(context.Background(), f)
	if err != nil || len(ps) != 2 {
		t.Fatal(ps, err)
	}
	if ps[0].ID != "spotify" || ps[0].Artist != "A, B" || ps[0].LengthMS != 180000 || ps[0].PositionMS != 5000 {
		t.Errorf("first = %+v", ps[0])
	}
	if _, err := Select(ps, "chrom"); err != nil {
		t.Error(err)
	}
	if _, err := Select(nil, ""); protocol.AsError(err).Code != protocol.CodeNotFound {
		t.Error("expected not found")
	}

	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)
	a, _ := reg.Get("media.pause")
	if _, err := a.Run(context.Background(), json.RawMessage(`{}`), &actions.Exec{}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0] != "org.mpris.MediaPlayer2.spotify Pause" {
		t.Errorf("calls %v", f.calls)
	}
}
