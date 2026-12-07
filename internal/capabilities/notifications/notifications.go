// Package notifications sends desktop notifications through the
// org.freedesktop.Notifications D-Bus service (Plasma, GNOME, mako, dunst...).
package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

const (
	busName = "org.freedesktop.Notifications"
	objPath = "/org/freedesktop/Notifications"
	appName = "Personal OS"
)

// Notification is a notification request.
type Notification struct {
	AppName   string
	Summary   string
	Body      string
	Icon      string
	Urgency   byte // 0 low, 1 normal, 2 critical
	TimeoutMS int32
}

// Sender delivers notifications. The D-Bus implementation is DBusSender.
type Sender interface {
	Available(ctx context.Context) error
	Send(ctx context.Context, n Notification) (uint32, error)
}

// DBusSender uses the session bus.
type DBusSender struct{}

// Available implements Sender.
func (DBusSender) Available(ctx context.Context) error {
	conn, err := dbus.SessionBus()
	if err != nil {
		return fmt.Errorf("session D-Bus unreachable: %w", err)
	}
	var has bool
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, busName).Store(&has); err != nil {
		return err
	}
	if !has {
		return fmt.Errorf("no notification server owns %s", busName)
	}
	return nil
}

// Send implements Sender.
func (DBusSender) Send(ctx context.Context, n Notification) (uint32, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return 0, protocol.ErrUnavailable("session D-Bus unreachable", err.Error())
	}
	hints := map[string]dbus.Variant{"urgency": dbus.MakeVariant(n.Urgency)}
	var id uint32
	err = conn.Object(busName, objPath).CallWithContext(ctx, busName+".Notify", 0,
		n.AppName, uint32(0), n.Icon, n.Summary, n.Body, []string{}, hints, n.TimeoutMS).Store(&id)
	if err != nil {
		return 0, protocol.Errorf(protocol.CodeExternalFailure, "notify: %v", err)
	}
	return id, nil
}

// SendInput is the input of notifications.send.
type SendInput struct {
	Summary   string `json:"summary" jsonschema:"title line, 1-256 characters"`
	Body      string `json:"body,omitempty" jsonschema:"optional body text (up to 4096 characters)"`
	Urgency   string `json:"urgency,omitempty" jsonschema:"low, normal (default) or critical"`
	Icon      string `json:"icon,omitempty" jsonschema:"icon name from the icon theme"`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"expiration in milliseconds; 0 uses the server default"`
}

// Validate implements actions.Validator.
func (s *SendInput) Validate() error {
	if strings.TrimSpace(s.Summary) == "" || utf8.RuneCountInString(s.Summary) > 256 {
		return errors.New("summary must be 1-256 characters")
	}
	if utf8.RuneCountInString(s.Body) > 4096 {
		return errors.New("body must be at most 4096 characters")
	}
	if len(s.Icon) > 256 || strings.ContainsAny(s.Icon, "\x00") {
		return errors.New("invalid icon")
	}
	if s.TimeoutMS < 0 || s.TimeoutMS > 600000 {
		return errors.New("timeout_ms must be between 0 and 600000")
	}
	if _, ok := urgencies[s.Urgency]; !ok {
		return errors.New("urgency must be low, normal or critical")
	}
	return nil
}

var urgencies = map[string]byte{"": 1, "low": 0, "normal": 1, "critical": 2}

// Sent is the output of notifications.send.
type Sent struct {
	ID uint32 `json:"id" jsonschema:"notification id assigned by the server"`
}

// Register adds the notifications capability.
func Register(reg *actions.Registry, d capabilities.Deps) { RegisterWith(reg, d, DBusSender{}) }

// RegisterWith allows tests to inject a sender.
func RegisterWith(reg *actions.Registry, _ capabilities.Deps, s Sender) {
	reg.AddCapability(actions.Capability{
		ID:          "notifications",
		Description: "Desktop notifications via org.freedesktop.Notifications",
		Check: func(ctx context.Context) protocol.Availability {
			if err := s.Available(ctx); err != nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: err.Error()}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	actions.Register(reg, actions.Definition{
		ID: "notifications.send", Name: "Send notification", Category: "notifications", Capability: "notifications",
		Description: "Show a desktop notification",
		Risk:        protocol.RiskWrite, Permissions: []string{"notifications.send"}, Timeout: 5 * time.Second,
		Dependencies: []string{"org.freedesktop.Notifications"},
		Summarize: func(raw json.RawMessage) string {
			var in SendInput
			if json.Unmarshal(raw, &in) != nil {
				return "send a notification"
			}
			return fmt.Sprintf("notify %q", in.Summary)
		},
	}, func(ctx context.Context, in SendInput, _ *actions.Exec) (Sent, error) {
		t := int32(-1)
		if in.TimeoutMS > 0 {
			t = int32(min(in.TimeoutMS, math.MaxInt32)) // validated to <= 600000
		}
		id, err := s.Send(ctx, Notification{AppName: appName, Summary: in.Summary, Body: in.Body, Icon: in.Icon, Urgency: urgencies[in.Urgency], TimeoutMS: t})
		return Sent{ID: id}, err
	})
}
