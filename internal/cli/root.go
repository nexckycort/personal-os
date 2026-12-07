// Package cli implements the `pc` command-line interface.
//
// Commands are thin: they call the daemon through internal/client and render
// the result. Business logic lives in the daemon. Every command that returns
// data supports --json (stable, documented output on stdout only).
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/client"
	"github.com/nexckycort/personal-os/internal/config"
)

// App holds global flags and lazily constructed dependencies.
type App struct {
	JSON    bool
	Verbose bool
	Quiet   bool
	NoColor bool
	DryRun  bool
	Timeout time.Duration
	Socket  string
	Config  string

	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader

	paths  config.Paths
	client *client.Client
}

// Paths returns XDG paths honouring --config/--socket overrides.
func (a *App) Paths() config.Paths {
	p := a.paths
	if a.Config != "" {
		p.ConfigFile = a.Config
	}
	if a.Socket != "" {
		p.Socket = a.Socket
	}
	return p
}

// LoadConfig loads the persistent configuration.
func (a *App) LoadConfig() (config.Config, error) {
	return config.Load(a.Paths().ConfigFile)
}

// Client returns the daemon client.
func (a *App) Client() *client.Client {
	if a.client == nil {
		a.client = client.New(a.Paths().Socket, a.Timeout)
	}
	return a.client
}

// Ctx returns a context bounded by --timeout.
func (a *App) Ctx(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return context.WithTimeout(cmd.Context(), a.Timeout)
}

// commandGroups lets domain files add their commands without editing root.go
// beyond one line each: they append constructors in init().
var commandGroups []func(*App) *cobra.Command

// addCommand registers a top-level command constructor (called from init).
func addCommand(f func(*App) *cobra.Command) { commandGroups = append(commandGroups, f) }

// NewRoot builds the command tree.
func NewRoot(app *App) *cobra.Command {
	root := &cobra.Command{
		Use:           "pc",
		Short:         "Personal OS — a programmable layer over your Linux system",
		Long:          "pc controls the Personal OS daemon and the capabilities it exposes.\n\nThe daemon must be running for most commands (pc daemon start).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Example: `  pc status
  pc status --json
  pc sys memory
  pc actions list
  pc action run system.uptime --json`,
	}
	f := root.PersistentFlags()
	f.BoolVar(&app.JSON, "json", false, "print machine-readable JSON on stdout")
	f.BoolVarP(&app.Verbose, "verbose", "v", false, "verbose diagnostics on stderr")
	f.BoolVarP(&app.Quiet, "quiet", "q", false, "suppress non-essential output")
	f.BoolVar(&app.NoColor, "no-color", os.Getenv("NO_COLOR") != "", "disable colored output")
	f.BoolVar(&app.DryRun, "dry-run", false, "ask the daemon to simulate (rejected by actions that do not support it)")
	f.DurationVar(&app.Timeout, "timeout", 30*time.Second, "request timeout")
	f.StringVar(&app.Socket, "socket", "", "daemon socket path (default $XDG_RUNTIME_DIR/personal-os/daemon.sock)")
	f.StringVar(&app.Config, "config", "", "config file path (default ~/.config/personal-os/config.toml)")

	for _, g := range commandGroups {
		root.AddCommand(g(app))
	}
	return root
}

// Main runs the CLI and returns the process exit code.
func Main(args []string) int {
	app := &App{Stdout: os.Stdout, Stderr: os.Stderr, Stdin: os.Stdin, paths: config.ResolvePaths()}
	root := NewRoot(app)
	root.SetArgs(args)
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	if ec, ok := errors.AsType[*exitError](err); ok {
		if ec.err != nil && !ec.silent {
			app.printError(ec.err)
		}
		return ec.code
	}
	app.printError(err)
	return exitCodeFor(err)
}

func (a *App) printError(err error) {
	if a.JSON {
		writeJSONError(a.Stdout, err)
		return
	}
	fmt.Fprintln(a.Stderr, "error:", err)
}
