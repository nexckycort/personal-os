// Package media controls media players through MPRIS (org.mpris.MediaPlayer2)
// on the session D-Bus. No playerctl dependency is required.
package media

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

const (
	prefix      = "org.mpris.MediaPlayer2."
	objPath     = "/org/mpris/MediaPlayer2"
	rootIface   = "org.mpris.MediaPlayer2"
	playerIface = "org.mpris.MediaPlayer2.Player"
)

// Bus abstracts the D-Bus calls used by this package.
type Bus interface {
	Names(ctx context.Context) ([]string, error)
	Props(ctx context.Context, name, iface string) (map[string]dbus.Variant, error)
	Call(ctx context.Context, name, method string) error
}

// SessionBus is the real Bus.
type SessionBus struct{}

func session() (*dbus.Conn, error) {
	c, err := dbus.SessionBus()
	if err != nil {
		return nil, protocol.ErrUnavailable("session D-Bus unreachable", err.Error())
	}
	return c, nil
}

// Names implements Bus.
func (SessionBus) Names(ctx context.Context) ([]string, error) {
	c, err := session()
	if err != nil {
		return nil, err
	}
	var names []string
	err = c.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.ListNames", 0).Store(&names)
	return names, err
}

// Props implements Bus.
func (SessionBus) Props(ctx context.Context, name, iface string) (map[string]dbus.Variant, error) {
	c, err := session()
	if err != nil {
		return nil, err
	}
	var p map[string]dbus.Variant
	err = c.Object(name, objPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", 0, iface).Store(&p)
	return p, err
}

// Call implements Bus.
func (SessionBus) Call(ctx context.Context, name, method string) error {
	c, err := session()
	if err != nil {
		return err
	}
	return c.Object(name, objPath).CallWithContext(ctx, playerIface+"."+method, 0).Err
}

// Player is an MPRIS player and its current track.
type Player struct {
	ID           string   `json:"id" jsonschema:"player id (bus name without the MPRIS prefix)"`
	Identity     string   `json:"identity"`
	DesktopEntry string   `json:"desktop_entry,omitempty"`
	Status       string   `json:"status" jsonschema:"Playing, Paused or Stopped"`
	Title        string   `json:"title,omitempty"`
	Artist       string   `json:"artist,omitempty"`
	Album        string   `json:"album,omitempty"`
	LengthMS     int64    `json:"length_ms,omitempty"`
	PositionMS   int64    `json:"position_ms,omitempty"`
	Volume       *float64 `json:"volume,omitempty"`
	CanControl   bool     `json:"can_control"`
}

func vs(m map[string]dbus.Variant, k string) string {
	if v, ok := m[k]; ok {
		if s, ok := v.Value().(string); ok {
			return s
		}
	}
	return ""
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case uint64:
		return int64(min(n, math.MaxInt64))
	case int32:
		return int64(n)
	case uint32:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}

// ParsePlayer builds a Player from MPRIS properties.
func ParsePlayer(busName string, root, player map[string]dbus.Variant) Player {
	p := Player{ID: strings.TrimPrefix(busName, prefix), Identity: vs(root, "Identity"), DesktopEntry: vs(root, "DesktopEntry"),
		Status: vs(player, "PlaybackStatus")}
	if p.Identity == "" {
		p.Identity = p.ID
	}
	if v, ok := player["CanControl"]; ok {
		p.CanControl, _ = v.Value().(bool)
	}
	if v, ok := player["Position"]; ok {
		p.PositionMS = toInt64(v.Value()) / 1000
	}
	if v, ok := player["Volume"]; ok {
		if f, ok := v.Value().(float64); ok {
			p.Volume = &f
		}
	}
	if v, ok := player["Metadata"]; ok {
		if md, ok := v.Value().(map[string]dbus.Variant); ok {
			p.Title = vs(md, "xesam:title")
			p.Album = vs(md, "xesam:album")
			if a, ok := md["xesam:artist"]; ok {
				switch av := a.Value().(type) {
				case []string:
					p.Artist = strings.Join(av, ", ")
				case string:
					p.Artist = av
				}
			}
			if l, ok := md["mpris:length"]; ok {
				p.LengthMS = toInt64(l.Value()) / 1000
			}
		}
	}
	return p
}

// Players lists players sorted with playing ones first.
func Players(ctx context.Context, b Bus) ([]Player, map[string]string, error) {
	names, err := b.Names(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []Player
	busNames := map[string]string{}
	for _, n := range names {
		if !strings.HasPrefix(n, prefix) {
			continue
		}
		root, _ := b.Props(ctx, n, rootIface)
		pl, err := b.Props(ctx, n, playerIface)
		if err != nil {
			continue
		}
		p := ParsePlayer(n, root, pl)
		busNames[p.ID] = n
		out = append(out, p)
	}
	rank := map[string]int{"Playing": 0, "Paused": 1}
	sort.SliceStable(out, func(i, j int) bool {
		ri, ok := rank[out[i].Status]
		if !ok {
			ri = 2
		}
		rj, ok := rank[out[j].Status]
		if !ok {
			rj = 2
		}
		if ri != rj {
			return ri < rj
		}
		return out[i].ID < out[j].ID
	})
	return out, busNames, nil
}

// Select picks a player by id/identity, or the most relevant one.
func Select(ps []Player, sel string) (Player, error) {
	if len(ps) == 0 {
		return Player{}, protocol.Errorf(protocol.CodeNotFound, "no MPRIS media players are running")
	}
	if sel == "" {
		return ps[0], nil
	}
	var m []Player
	for _, p := range ps {
		if p.ID == sel {
			return p, nil
		}
		if strings.Contains(strings.ToLower(p.ID), strings.ToLower(sel)) || strings.Contains(strings.ToLower(p.Identity), strings.ToLower(sel)) {
			m = append(m, p)
		}
	}
	switch len(m) {
	case 0:
		return Player{}, protocol.Errorf(protocol.CodeNotFound, "no media player matches %q", sel)
	case 1:
		return m[0], nil
	}
	c := make([]string, 0, len(m))
	for _, p := range m {
		c = append(c, p.ID+" ("+p.Identity+")")
	}
	return Player{}, protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d players", sel, len(m)).WithDetail("candidates", c)
}

// PlayerList is the output of media.players.
type PlayerList struct {
	Players []Player `json:"players"`
}

// Target selects a player.
type Target struct {
	Player string `json:"player,omitempty" jsonschema:"player id or name; defaults to the playing (or first) player"`
}

// Register adds the media capability.
func Register(reg *actions.Registry, d capabilities.Deps) { RegisterWith(reg, d, SessionBus{}) }

// RegisterWith allows injecting a fake bus.
func RegisterWith(reg *actions.Registry, _ capabilities.Deps, b Bus) {
	reg.AddCapability(actions.Capability{
		ID:          "media",
		Description: "Media player control through MPRIS",
		Check: func(ctx context.Context) protocol.Availability {
			if _, err := b.Names(ctx); err != nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "session D-Bus unreachable"}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	read := actions.Definition{Category: "media", Capability: "media", Risk: protocol.RiskRead, Permissions: []string{"media.read"},
		Idempotent: true, Timeout: 5 * time.Second, Dependencies: []string{"mpris"}}

	def := read
	def.ID, def.Name, def.Description = "media.players", "Media players", "Running MPRIS players and their current tracks"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (PlayerList, error) {
		ps, _, err := Players(ctx, b)
		if ps == nil {
			ps = []Player{}
		}
		return PlayerList{Players: ps}, err
	})
	def = read
	def.ID, def.Name, def.Description = "media.status", "Media status", "Playback status and track of the active (or selected) player"
	actions.Register(reg, def, func(ctx context.Context, in Target, _ *actions.Exec) (Player, error) {
		ps, _, err := Players(ctx, b)
		if err != nil {
			return Player{}, err
		}
		return Select(ps, in.Player)
	})

	controls := []struct{ id, method, desc string }{
		{"media.play", "Play", "Start or resume playback"},
		{"media.pause", "Pause", "Pause playback"},
		{"media.toggle", "PlayPause", "Toggle play/pause"},
		{"media.next", "Next", "Skip to the next track"},
		{"media.previous", "Previous", "Go to the previous track"},
		{"media.stop", "Stop", "Stop playback"},
	}
	for _, c := range controls {
		def := actions.Definition{ID: c.id, Name: c.method, Description: c.desc, Category: "media", Capability: "media",
			Risk: protocol.RiskWrite, Permissions: []string{"media.write"}, Timeout: 5 * time.Second, Dependencies: []string{"mpris"},
			Idempotent: c.method == "Play" || c.method == "Pause" || c.method == "Stop"}
		actions.Register(reg, def, func(ctx context.Context, in Target, _ *actions.Exec) (Player, error) {
			ps, names, err := Players(ctx, b)
			if err != nil {
				return Player{}, err
			}
			p, err := Select(ps, in.Player)
			if err != nil {
				return Player{}, err
			}
			if err := b.Call(ctx, names[p.ID], c.method); err != nil {
				return Player{}, protocol.Errorf(protocol.CodeExternalFailure, "%s: %v", c.method, err)
			}
			// Report the state after the command settles.
			time.Sleep(150 * time.Millisecond)
			if root, rerr := b.Props(ctx, names[p.ID], rootIface); rerr == nil {
				if pl, perr := b.Props(ctx, names[p.ID], playerIface); perr == nil {
					return ParsePlayer(names[p.ID], root, pl), nil
				}
			}
			return p, nil
		})
	}
}
