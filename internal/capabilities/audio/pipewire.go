// Package audio implements the "audio" capability on PipeWire/WirePlumber.
//
// State is read from `pw-dump` (structured JSON) and changed with `wpctl`
// (set-volume, set-mute, set-default). Volumes are reported on the same cubic
// scale that wpctl and desktop mixers show (percent of nominal, 0–150).
package audio

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Device is an audio sink (output) or source (input).
type Device struct {
	ID          int    `json:"id" jsonschema:"PipeWire node id"`
	Name        string `json:"name" jsonschema:"stable node name"`
	Description string `json:"description"`
	Nick        string `json:"nick,omitempty"`
	Kind        string `json:"kind" jsonschema:"output or input"`
	Default     bool   `json:"default"`
	Volume      int    `json:"volume" jsonschema:"volume percent (cubic scale, as shown by mixers)"`
	Mute        bool   `json:"mute"`
	Channels    int    `json:"channels"`
}

// Snapshot is the parsed PipeWire graph relevant to audio.
type Snapshot struct {
	Server  string
	Outputs []Device
	Inputs  []Device
}

type pwObject struct {
	ID       int             `json:"id"`
	Type     string          `json:"type"`
	Info     json.RawMessage `json:"info"`
	Props    map[string]any  `json:"props"`
	Metadata []struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	} `json:"metadata"`
}

type pwNodeInfo struct {
	Props  map[string]any `json:"props"`
	Params struct {
		Props []struct {
			ChannelVolumes []float64 `json:"channelVolumes"`
			Mute           *bool     `json:"mute"`
		} `json:"Props"`
	} `json:"params"`
}

type pwCoreInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func str(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

// LinearToPercent converts a linear channel volume to the cubic percent scale.
func LinearToPercent(v float64) int {
	if v <= 0 {
		return 0
	}
	return int(math.Round(math.Cbrt(v) * 100))
}

// ParsePWDump parses `pw-dump` output.
func ParsePWDump(b []byte) (Snapshot, error) {
	var objs []pwObject
	if err := json.Unmarshal(b, &objs); err != nil {
		return Snapshot{}, fmt.Errorf("parse pw-dump: %w", err)
	}
	var snap Snapshot
	defaults := map[string]string{}
	for _, o := range objs {
		switch {
		case strings.HasSuffix(o.Type, "Interface:Core"):
			var ci pwCoreInfo
			if json.Unmarshal(o.Info, &ci) == nil && ci.Version != "" {
				snap.Server = "PipeWire " + ci.Version
			}
		case strings.HasSuffix(o.Type, "Interface:Metadata") && str(o.Props, "metadata.name") == "default":
			for _, m := range o.Metadata {
				var v struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(m.Value, &v) == nil {
					defaults[m.Key] = v.Name
				}
			}
		}
	}
	for _, o := range objs {
		if !strings.HasSuffix(o.Type, "Interface:Node") {
			continue
		}
		var ni pwNodeInfo
		if json.Unmarshal(o.Info, &ni) != nil {
			continue
		}
		class := str(ni.Props, "media.class")
		var kind, defKey string
		switch class {
		case "Audio/Sink":
			kind, defKey = "output", "default.audio.sink"
		case "Audio/Source", "Audio/Source/Virtual":
			kind, defKey = "input", "default.audio.source"
		default:
			continue
		}
		d := Device{
			ID: o.ID, Name: str(ni.Props, "node.name"), Description: str(ni.Props, "node.description"),
			Nick: str(ni.Props, "node.nick"), Kind: kind,
		}
		if d.Description == "" {
			d.Description = d.Name
		}
		d.Default = d.Name != "" && defaults[defKey] == d.Name
		for _, p := range ni.Params.Props {
			if len(p.ChannelVolumes) > 0 {
				max := 0.0
				for _, v := range p.ChannelVolumes {
					max = math.Max(max, v)
				}
				d.Volume = LinearToPercent(max)
				d.Channels = len(p.ChannelVolumes)
			}
			if p.Mute != nil {
				d.Mute = *p.Mute
			}
		}
		if kind == "output" {
			snap.Outputs = append(snap.Outputs, d)
		} else {
			snap.Inputs = append(snap.Inputs, d)
		}
	}
	sort.Slice(snap.Outputs, func(i, j int) bool { return snap.Outputs[i].ID < snap.Outputs[j].ID })
	sort.Slice(snap.Inputs, func(i, j int) bool { return snap.Inputs[i].ID < snap.Inputs[j].ID })
	return snap, nil
}

// Default returns the default device of a kind.
func (s Snapshot) Default(kind string) (Device, bool) {
	for _, d := range s.list(kind) {
		if d.Default {
			return d, true
		}
	}
	return Device{}, false
}

func (s Snapshot) list(kind string) []Device {
	if kind == "input" {
		return s.Inputs
	}
	return s.Outputs
}

// Resolve finds a device of a kind by id, node name, or a unique
// case-insensitive substring of its description/nick. Empty selects default.
func (s Snapshot) Resolve(kind, sel string) (Device, []Device, error) {
	if sel == "" {
		d, ok := s.Default(kind)
		if !ok {
			return Device{}, nil, fmt.Errorf("no default %s device", kind)
		}
		return d, nil, nil
	}
	devs := s.list(kind)
	if id, err := strconv.Atoi(sel); err == nil {
		for _, d := range devs {
			if d.ID == id {
				return d, nil, nil
			}
		}
		return Device{}, nil, fmt.Errorf("no %s device with id %d", kind, id)
	}
	for _, d := range devs {
		if d.Name == sel {
			return d, nil, nil
		}
	}
	q := strings.ToLower(sel)
	var matches []Device
	for _, d := range devs {
		if strings.EqualFold(d.Nick, sel) || strings.EqualFold(d.Description, sel) {
			return d, nil, nil
		}
		if strings.Contains(strings.ToLower(d.Description), q) || strings.Contains(strings.ToLower(d.Nick), q) {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 0:
		return Device{}, nil, fmt.Errorf("no %s device matches %q", kind, sel)
	case 1:
		return matches[0], nil, nil
	default:
		return Device{}, matches, fmt.Errorf("%q matches %d %s devices", sel, len(matches), kind)
	}
}
