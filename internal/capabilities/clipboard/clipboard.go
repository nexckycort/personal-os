// Package clipboard reads and writes the desktop clipboard with
// wl-clipboard (Wayland) or xclip (X11).
//
// Clipboard contents are sensitive: reading requires the separate
// clipboard.read permission (not granted to MCP agents by default), contents
// are never logged, and the audit log only stores an input hash.
package clipboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// MaxRead bounds the text returned by clipboard.get.
const MaxRead = 256 << 10

// MaxWrite bounds the text accepted by clipboard.set.
const MaxWrite = 512 << 10

// Backend reads and writes the clipboard.
type Backend interface {
	Name() string
	Get(ctx context.Context) (text []byte, types []string, truncated bool, err error)
	Set(ctx context.Context, text []byte) error
	Clear(ctx context.Context) error
}

// Wayland uses wl-paste/wl-copy.
type Wayland struct{ Runner linux.Runner }

// Name implements Backend.
func (Wayland) Name() string { return "wl-clipboard" }

func isEmptyErr(err error) bool {
	pe := protocol.AsError(err)
	s, _ := pe.Details["stderr"].(string)
	s = strings.ToLower(s)
	return strings.Contains(s, "nothing is copied") || strings.Contains(s, "no selection") || strings.Contains(s, "no suitable type")
}

// Get implements Backend.
func (w Wayland) Get(ctx context.Context) ([]byte, []string, bool, error) {
	tr, err := w.Runner.Run(ctx, linux.Command{Name: "wl-paste", Args: []string{"--list-types"}, Timeout: 3 * time.Second})
	if err != nil {
		if isEmptyErr(err) {
			return nil, []string{}, false, nil
		}
		return nil, nil, false, err
	}
	types := strings.Fields(string(tr.Stdout))
	if !hasText(types) {
		return nil, types, false, nil
	}
	res, err := w.Runner.Run(ctx, linux.Command{Name: "wl-paste", Args: []string{"--no-newline", "--type", "text"}, Timeout: 3 * time.Second, MaxOutput: MaxRead + 1})
	if err != nil {
		if isEmptyErr(err) {
			return nil, types, false, nil
		}
		return nil, types, false, err
	}
	out, trunc := res.Stdout, false
	if len(out) > MaxRead {
		out, trunc = out[:MaxRead], true
	}
	return out, types, trunc, nil
}

func hasText(types []string) bool {
	for _, t := range types {
		if strings.HasPrefix(t, "text/") || t == "UTF8_STRING" || t == "STRING" || t == "TEXT" {
			return true
		}
	}
	return false
}

// Set implements Backend. wl-copy forks a process that serves the selection,
// so it is started directly (stdio on /dev/null) instead of through Runner,
// which would wait for the forked child to close its pipes.
func (w Wayland) Set(ctx context.Context, text []byte) error {
	return detached(ctx, "wl-copy", []string{"--type", "text/plain;charset=utf-8"}, text)
}

// Clear implements Backend.
func (w Wayland) Clear(ctx context.Context) error {
	return detached(ctx, "wl-copy", []string{"--clear"}, nil)
}

// X11 uses xclip.
type X11 struct{ Runner linux.Runner }

// Name implements Backend.
func (X11) Name() string { return "xclip" }

// Get implements Backend.
func (x X11) Get(ctx context.Context) ([]byte, []string, bool, error) {
	res, err := x.Runner.Run(ctx, linux.Command{Name: "xclip", Args: []string{"-selection", "clipboard", "-o"}, Timeout: 3 * time.Second, MaxOutput: MaxRead + 1})
	if err != nil {
		// xclip exits non-zero when the selection is empty: report an empty
		// clipboard rather than an error.
		return nil, []string{}, false, nil //nolint:nilerr // empty selection is not an error
	}
	out, trunc := res.Stdout, false
	if len(out) > MaxRead {
		out, trunc = out[:MaxRead], true
	}
	return out, []string{"UTF8_STRING"}, trunc, nil
}

// Set implements Backend.
func (x X11) Set(ctx context.Context, text []byte) error {
	return detached(ctx, "xclip", []string{"-selection", "clipboard", "-i"}, text)
}

// Clear implements Backend.
func (x X11) Clear(ctx context.Context) error {
	return detached(ctx, "xclip", []string{"-selection", "clipboard", "-i"}, []byte{})
}

func detached(ctx context.Context, name string, args []string, stdin []byte) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return protocol.ErrUnavailable(name+" is not installed", "missing dependency")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = linux.BaseEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = bytes.NewReader(stdin)
	if err := cmd.Run(); err != nil {
		return protocol.Errorf(protocol.CodeExternalFailure, "%s failed: %v", name, err)
	}
	return nil
}

// Select chooses the backend for the session.
func Select(d capabilities.Deps) (Backend, string) {
	wayland := os.Getenv("WAYLAND_DISPLAY") != ""
	x11 := os.Getenv("DISPLAY") != ""
	switch {
	case wayland && linux.Has(d.Runner, "wl-paste") && linux.Has(d.Runner, "wl-copy"):
		return Wayland{Runner: d.Runner}, ""
	case wayland:
		return nil, "Wayland session without wl-clipboard (wl-copy/wl-paste)"
	case x11 && linux.Has(d.Runner, "xclip"):
		return X11{Runner: d.Runner}, ""
	case x11:
		return nil, "X11 session without xclip"
	}
	return nil, "no graphical session visible to the daemon (WAYLAND_DISPLAY/DISPLAY unset)"
}

// Content is the output of clipboard.get.
type Content struct {
	Text      string   `json:"text"`
	Bytes     int      `json:"bytes"`
	Truncated bool     `json:"truncated"`
	Empty     bool     `json:"empty"`
	Binary    bool     `json:"binary" jsonschema:"true when the clipboard holds non-text data only"`
	MimeTypes []string `json:"mime_types"`
}

// SetInput is the input of clipboard.set.
type SetInput struct {
	Text string `json:"text" jsonschema:"UTF-8 text to place on the clipboard"`
}

// Validate implements actions.Validator.
func (s *SetInput) Validate() error {
	if len(s.Text) > MaxWrite {
		return fmt.Errorf("text exceeds %d bytes", MaxWrite)
	}
	if !utf8.ValidString(s.Text) {
		return errors.New("text must be valid UTF-8")
	}
	return nil
}

// Result is the output of clipboard.set/clear.
type Result struct {
	Bytes   int    `json:"bytes"`
	Backend string `json:"backend"`
}

// Register adds the clipboard capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	RegisterWith(reg, d, nil)
}

// RegisterWith allows a fixed backend in tests.
func RegisterWith(reg *actions.Registry, d capabilities.Deps, fixed Backend) {
	backend := func() (Backend, string) {
		if fixed != nil {
			return fixed, ""
		}
		return Select(d)
	}
	reg.AddCapability(actions.Capability{
		ID:          "clipboard",
		Description: "Read, write and clear the desktop clipboard",
		Check: func(context.Context) protocol.Availability {
			if _, why := backend(); why != "" {
				return protocol.Availability{Status: protocol.Unavailable, Reason: why}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	get := func() (Backend, error) {
		b, why := backend()
		if b == nil {
			return nil, protocol.ErrUnavailable("clipboard is unavailable", why)
		}
		return b, nil
	}
	base := actions.Definition{Category: "clipboard", Capability: "clipboard", Timeout: 8 * time.Second, Dependencies: []string{"wl-clipboard|xclip"}}

	def := base
	def.ID, def.Name, def.Description = "clipboard.get", "Read clipboard", "Read the clipboard text (sensitive: requires clipboard.read)"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskRead, []string{"clipboard.read"}, true
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Content, error) {
		b, err := get()
		if err != nil {
			return Content{}, err
		}
		text, types, trunc, err := b.Get(ctx)
		if err != nil {
			return Content{}, err
		}
		if types == nil {
			types = []string{}
		}
		c := Content{Text: strings.ToValidUTF8(string(text), "�"), Bytes: len(text), Truncated: trunc, MimeTypes: types}
		c.Empty = len(text) == 0 && len(types) == 0
		c.Binary = len(text) == 0 && len(types) > 0 && !hasText(types)
		return c, nil
	})

	def = base
	def.ID, def.Name, def.Description = "clipboard.set", "Write clipboard", "Replace the clipboard with text"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskWrite, []string{"clipboard.write"}, true
	def.Summarize = func(raw json.RawMessage) string {
		var in SetInput
		if json.Unmarshal(raw, &in) != nil {
			return "replace clipboard"
		}
		return fmt.Sprintf("replace clipboard with %d bytes of text", len(in.Text))
	}
	actions.Register(reg, def, func(ctx context.Context, in SetInput, _ *actions.Exec) (Result, error) {
		b, err := get()
		if err != nil {
			return Result{}, err
		}
		if err := b.Set(ctx, []byte(in.Text)); err != nil {
			return Result{}, err
		}
		return Result{Bytes: len(in.Text), Backend: b.Name()}, nil
	})

	def = base
	def.ID, def.Name, def.Description = "clipboard.clear", "Clear clipboard", "Clear the clipboard"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskWrite, []string{"clipboard.write"}, true
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Result, error) {
		b, err := get()
		if err != nil {
			return Result{}, err
		}
		return Result{Backend: b.Name()}, b.Clear(ctx)
	})
}
