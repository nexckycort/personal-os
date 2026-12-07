package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/dashboard"
	"github.com/nexckycort/personal-os/internal/transport"
)

func init() { addCommand(newDashCmd) }

// Runtime override environment variables. `pc dash start --port N` writes
// them to a systemd RUNTIME drop-in ($XDG_RUNTIME_DIR/systemd/user/
// pc-dashboard.service.d/50-pc-runtime.conf) which never touches the
// persistent config and disappears on `pc dash stop`, logout or reboot.
const (
	envDashHost   = "PC_DASH_HOST"
	envDashPort   = "PC_DASH_PORT"
	envDashRemote = "PC_DASH_REMOTE"
	envDashCert   = "PC_DASH_TLS_CERT"
	envDashKey    = "PC_DASH_TLS_KEY"
	envDashName   = "PC_DASH_PUBLIC_NAME"
)

var dashEnvKeys = []string{envDashHost, envDashPort, envDashRemote, envDashCert, envDashKey, envDashName}

// dashFlags are the per-instance settings accepted by serve/start/restart.
type dashFlags struct {
	host, cert, key, publicName string
	port                        int
	remote                      bool
}

func (f *dashFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.host, "host", "", "bind address (default from config: 127.0.0.1)")
	fl.IntVar(&f.port, "port", 0, "TCP port (default from config: 8080)")
	fl.BoolVar(&f.remote, "remote", false, "allow paired remote devices (requires remote.enabled and TLS)")
	fl.StringVar(&f.cert, "tls-cert", "", "TLS certificate file (e.g. from `tailscale cert`)")
	fl.StringVar(&f.key, "tls-key", "", "TLS private key file")
	fl.StringVar(&f.publicName, "public-name", "", "extra allowed host name, e.g. machine.tailnet.ts.net")
}

// env renders the flags that were explicitly set as runtime overrides.
func (f *dashFlags) env(cmd *cobra.Command) map[string]string {
	m := map[string]string{}
	set := func(flag, key, val string) {
		if cmd.Flags().Changed(flag) {
			m[key] = val
		}
	}
	set("host", envDashHost, f.host)
	set("port", envDashPort, strconv.Itoa(f.port))
	set("remote", envDashRemote, map[bool]string{true: "1", false: "0"}[f.remote])
	set("tls-cert", envDashCert, absPath(f.cert))
	set("tls-key", envDashKey, absPath(f.key))
	set("public-name", envDashName, f.publicName)
	return m
}

func absPath(p string) string {
	if p == "" {
		return p
	}
	if a, err := filepath.Abs(config.ExpandHome(p)); err == nil {
		return a
	}
	return p
}

// resolveDashOptions merges config < environment overrides < flags.
func (a *App) resolveDashOptions(cmd *cobra.Command, f *dashFlags, env func(string) string) (dashboard.Options, config.Config, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return dashboard.Options{}, cfg, fmt.Errorf("config: %w", err)
	}
	o := dashboard.Options{Host: cfg.Dashboard.Host, Port: cfg.Dashboard.Port}
	if v := env(envDashHost); v != "" {
		o.Host = v
	}
	if v := env(envDashPort); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil {
			return o, cfg, fmt.Errorf("%s: invalid port %q", envDashPort, v)
		}
		o.Port = p
	}
	o.Remote = env(envDashRemote) == "1"
	o.TLSCert, o.TLSKey, o.PublicName = env(envDashCert), env(envDashKey), env(envDashName)
	if cmd != nil {
		fl := cmd.Flags()
		if fl.Changed("host") {
			o.Host = f.host
		}
		if fl.Changed("port") {
			o.Port = f.port
		}
		if fl.Changed("remote") {
			o.Remote = f.remote
		}
		if fl.Changed("tls-cert") {
			o.TLSCert = absPath(f.cert)
		}
		if fl.Changed("tls-key") {
			o.TLSKey = absPath(f.key)
		}
		if fl.Changed("public-name") {
			o.PublicName = f.publicName
		}
	}
	if o.Remote && !cfg.Remote.Enabled {
		return o, cfg, errors.New("remote access is disabled; set [remote] enabled = true in " + a.Paths().ConfigFile + " first")
	}
	return o, cfg, o.Validate()
}

func (a *App) controlSocket() string { return filepath.Join(a.Paths().RuntimeDir, "dashboard.sock") }

// controlCall performs a request on the dashboard control socket.
func (a *App) controlCall(ctx context.Context, method, path string, body any, out any) error {
	hc := &http.Client{Transport: &http.Transport{DialContext: transport.Dialer(a.controlSocket())}, Timeout: 5 * time.Second}
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://dashboard"+path, rdr)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return &exitError{code: ExitUnavailable, err: errors.New("the dashboard is not running; start it with `pc dash start` (or `pc dash serve` in the foreground)")}
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		var eb struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if json.Unmarshal(b, &eb) == nil && eb.Error.Message != "" {
			return fmt.Errorf("%s", eb.Error.Message)
		}
		return fmt.Errorf("dashboard control: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func dropInPath() (string, error) {
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		return "", errors.New("XDG_RUNTIME_DIR is not set; cannot write a runtime override")
	}
	return filepath.Join(rt, "systemd", "user", DashboardUnit+".d", "50-pc-runtime.conf"), nil
}

// readDropIn returns the overrides currently in the runtime drop-in.
func readDropIn() map[string]string {
	m := map[string]string{}
	p, err := dropInPath()
	if err != nil {
		return m
	}
	f, err := os.Open(p)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "Environment=")
		if !ok {
			continue
		}
		k, v, ok := strings.Cut(strings.Trim(line, `"`), "=")
		if ok {
			m[k] = v
		}
	}
	return m
}

// renderDropIn renders the drop-in unit text for the given overrides.
func renderDropIn(env map[string]string) (string, error) {
	var b strings.Builder
	b.WriteString("# Written by `pc dash start/restart`: runtime-only overrides (removed by `pc dash stop`).\n[Service]\n")
	for _, k := range dashEnvKeys {
		v, ok := env[k]
		if !ok {
			continue
		}
		if strings.ContainsAny(v, "\"\\\n\r%$") {
			return "", fmt.Errorf("invalid characters in %s value", k)
		}
		fmt.Fprintf(&b, "Environment=\"%s=%s\"\n", k, v)
	}
	return b.String(), nil
}

// writeDropIn writes (or with an empty map removes) the runtime drop-in.
func writeDropIn(ctx context.Context, env map[string]string) error {
	p, err := dropInPath()
	if err != nil {
		return err
	}
	if len(env) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		content, err := renderDropIn(env)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			return err
		}
	}
	if out, err := systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload: %w: %s", err, out)
	}
	return nil
}

func unitActive(ctx context.Context, unit string) bool {
	out, _ := systemctl(ctx, "is-active", unit)
	return string(trimNL(out)) == "active"
}

func newDashCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dash",
		Short: "Manage the optional web dashboard (independent of the daemon)",
		Long: `The dashboard is a separate process (pc-dashboard.service). Stopping it never
stops the daemon, MCP, the CLI, workspaces, automations or running tasks.

Default bind: 127.0.0.1:8080, autostart disabled, remote access disabled.`,
	}
	cmd.AddCommand(dashServeCmd(app), dashStartCmd(app, "start"), dashStartCmd(app, "restart"), dashStopCmd(app),
		unitStatusCmd(app, DashboardUnit, func(ctx context.Context) any { return dashDetail(ctx, app) }),
		dashOpenCmd(app), dashPairCmd(app), logsCmd(app, DashboardUnit),
		systemctlCmd(app, "enable", "Start the dashboard automatically at login", DashboardUnit),
		systemctlCmd(app, "disable", "Do not start the dashboard at login (default)", DashboardUnit))
	return cmd
}

func dashServeCmd(app *App) *cobra.Command {
	var f dashFlags
	c := &cobra.Command{
		Use:   "serve",
		Short: "Run the dashboard server in the foreground (used by systemd)",
		Example: `  pc dash serve
  pc dash serve --port 9090
  pc dash serve --remote --host 100.101.102.103 --tls-cert ~/.local/state/personal-os/tls/host.crt --tls-key ~/.local/state/personal-os/tls/host.key`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, cfg, err := app.resolveDashOptions(cmd, &f, os.Getenv)
			if err != nil {
				return &exitError{code: ExitUsage, err: err}
			}
			level := slog.LevelInfo
			if app.Verbose || cfg.Daemon.LogLevel == "debug" {
				level = slog.LevelDebug
			}
			p := app.Paths()
			if err := os.MkdirAll(p.RuntimeDir, 0o700); err != nil {
				return err
			}
			o.Log = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
			o.DaemonSocket = p.Socket
			o.ControlSocket = app.controlSocket()
			o.DevicesFile = filepath.Join(p.StateDir, "dashboard-devices.json")
			o.Version = buildinfo.Version
			srv, err := dashboard.New(o)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return srv.Serve(ctx)
		},
	}
	f.register(c)
	return c
}

func dashStartCmd(app *App, verb string) *cobra.Command {
	var f dashFlags
	short := "Start the dashboard service"
	if verb == "restart" {
		short = "Restart the dashboard service (optionally with new runtime settings)"
	}
	c := &cobra.Command{
		Use:   verb,
		Short: short,
		Example: fmt.Sprintf(`  pc dash %s
  pc dash %s --port 9090
  pc dash %s --remote --host 100.101.102.103 --tls-cert host.crt --tls-key host.key`, verb, verb, verb),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if !unitInstalled(ctx, DashboardUnit) {
				return &exitError{code: ExitUnavailable, err: fmt.Errorf("%s is not installed; run `pc install` first (or use `pc dash serve`)", DashboardUnit)}
			}
			overrides := f.env(cmd)
			// Settings the new process would get: config < drop-in/flags.
			effective := readDropIn()
			if verb == "start" || len(overrides) > 0 {
				effective = overrides
			}
			if _, _, err := app.resolveDashOptions(nil, nil, func(k string) string { return effective[k] }); err != nil {
				return &exitError{code: ExitUsage, err: err}
			}
			if verb == "start" && unitActive(ctx, DashboardUnit) {
				var st dashboard.ControlStatus
				if err := app.controlCall(ctx, http.MethodGet, "/status", nil, &st); err == nil && len(overrides) > 0 {
					want, _, _ := app.resolveDashOptions(nil, nil, func(k string) string { return overrides[k] })
					if want.Host != st.Host || want.Port != st.Port || want.Remote != st.Remote {
						return &exitError{code: ExitError, err: fmt.Errorf("the dashboard is already running at %s with different settings; apply them with `pc dash restart%s`", st.URL, flagString(cmd))}
					}
				}
				return app.Output(map[string]string{"unit": DashboardUnit, "result": "already running"}, func(w io.Writer) {
					fmt.Fprintln(w, "dashboard already running (pc dash open)")
				})
			}
			if verb == "start" || len(overrides) > 0 {
				if err := writeDropIn(ctx, overrides); err != nil {
					return err
				}
			}
			if out, err := systemctl(ctx, verb, DashboardUnit); err != nil {
				return fmt.Errorf("systemctl --user %s %s: %w: %s", verb, DashboardUnit, err, out)
			}
			if err := waitActive(ctx, DashboardUnit); err != nil {
				return err
			}
			var st dashboard.ControlStatus
			deadline := time.Now().Add(5 * time.Second)
			for {
				err := app.controlCall(ctx, http.MethodGet, "/status", nil, &st)
				if err == nil && st.PID != 0 {
					break
				}
				if time.Now().After(deadline) {
					return errors.New("dashboard service is active but not answering; see `pc dash logs`")
				}
				time.Sleep(150 * time.Millisecond)
			}
			return app.Output(st, func(w io.Writer) {
				fmt.Fprintf(w, "dashboard %sed at %s — run `pc dash open` to sign in\n", verb, st.URL)
			})
		},
	}
	f.register(c)
	return c
}

func flagString(cmd *cobra.Command) string {
	var parts []string
	cmd.Flags().Visit(func(fl *pflag.Flag) {
		if fl.Value.Type() == "bool" {
			parts = append(parts, " --"+fl.Name)
		} else {
			parts = append(parts, " --"+fl.Name+" "+fl.Value.String())
		}
	})
	return strings.Join(parts, "")
}

func dashStopCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "stop",
		Short:   "Stop the dashboard (the daemon and tasks keep running)",
		Example: "  pc dash stop",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if !unitInstalled(ctx, DashboardUnit) {
				return &exitError{code: ExitUnavailable, err: fmt.Errorf("%s is not installed", DashboardUnit)}
			}
			if out, err := systemctl(ctx, "stop", DashboardUnit); err != nil {
				return fmt.Errorf("systemctl --user stop %s: %w: %s", DashboardUnit, err, out)
			}
			if err := writeDropIn(ctx, nil); err != nil {
				return err
			}
			return app.Output(map[string]string{"unit": DashboardUnit, "result": "stopped"}, func(w io.Writer) {
				fmt.Fprintln(w, "dashboard stopped (daemon still running)")
			})
		},
	}
}

// DashDetail is the "detail" of `pc dash status --json`.
type DashDetail struct {
	URL       string                   `json:"url"`
	Listening bool                     `json:"listening"`
	Overrides map[string]string        `json:"runtime_overrides,omitempty"`
	Server    *dashboard.ControlStatus `json:"server,omitempty"`
}

func dashDetail(ctx context.Context, app *App) any {
	ov := readDropIn()
	d := DashDetail{Overrides: ov}
	if len(ov) == 0 {
		d.Overrides = nil
	}
	var st dashboard.ControlStatus
	if err := app.controlCall(ctx, http.MethodGet, "/status", nil, &st); err == nil {
		d.Server = &st
		d.URL = st.URL
		d.Listening = tcpListening(ctx, st.Host, st.Port)
		return d
	}
	if o, _, err := app.resolveDashOptions(nil, nil, func(k string) string { return ov[k] }); err == nil {
		d.URL = o.BaseURL()
		d.Listening = tcpListening(ctx, o.Host, o.Port)
	}
	return d
}

func tcpListening(ctx context.Context, host string, port int) bool {
	d := net.Dialer{Timeout: 300 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func dashOpenCmd(app *App) *cobra.Command {
	var printOnly bool
	c := &cobra.Command{
		Use:   "open",
		Short: "Sign in to the dashboard in your browser (one-time login link)",
		Long: `Requests a single-use login link (valid 60 seconds) from the running dashboard
over its private control socket and opens it with xdg-open.`,
		Example: "  pc dash open\n  pc dash open --print   # print the link instead of opening it",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			var t dashboard.LoginToken
			if err := app.controlCall(ctx, http.MethodPost, "/login-token", nil, &t); err != nil {
				return err
			}
			opened := false
			if !printOnly {
				// xdg-open must outlive this command's timeout context.
				x := exec.CommandContext(context.WithoutCancel(ctx), "xdg-open", t.URL)
				x.Stdout, x.Stderr = nil, nil
				if err := x.Start(); err != nil {
					return fmt.Errorf("xdg-open: %w (use --print to get the link)", err)
				}
				go func() { _ = x.Wait() }() // reap; the browser is detached by xdg-open
				opened = true
			}
			out := map[string]any{"url": t.URL, "expires_at": t.ExpiresAt, "opened": opened}
			return app.Output(out, func(w io.Writer) {
				if opened {
					fmt.Fprintln(w, "opened the dashboard in your browser")
				} else {
					fmt.Fprintln(w, t.URL)
				}
			})
		},
	}
	c.Flags().BoolVar(&printOnly, "print", false, "print the single-use login URL instead of opening a browser")
	return c
}

func dashPairCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "pair",
		Short:   "Create a one-time code to pair a remote device (remote mode only)",
		Example: "  pc dash pair",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			var pc dashboard.PairingCode
			if err := app.controlCall(ctx, http.MethodPost, "/pairing-code", nil, &pc); err != nil {
				return err
			}
			return app.Output(pc, func(w io.Writer) {
				fmt.Fprintf(w, "On the device open %s and enter:\n\n    %s\n\nThe code is single-use and expires at %s.\n", pc.URL, pc.Code, pc.ExpiresAt.Local().Format(time.Kitchen))
			})
		},
	}
}
