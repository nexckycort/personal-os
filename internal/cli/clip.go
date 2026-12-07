package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/clipboard"
)

func init() { addCommand(newClipCmd) }

func newClipCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "clip", Short: "Read and write the clipboard"}
	get := &cobra.Command{
		Use: "get", Short: "Print the clipboard text", Args: cobra.NoArgs, Example: "  pc clip get\n  pc clip get --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "clipboard.get", nil, func(w io.Writer, c clipboard.Content) {
				switch {
				case c.Empty:
					fmt.Fprintln(app.Stderr, "clipboard is empty")
				case c.Binary:
					fmt.Fprintf(app.Stderr, "clipboard holds non-text data: %s\n", strings.Join(c.MimeTypes, ", "))
				default:
					fmt.Fprint(w, c.Text)
					if c.Truncated {
						fmt.Fprintf(app.Stderr, "\n(truncated to %d bytes)\n", c.Bytes)
					}
				}
			})
		},
	}
	set := &cobra.Command{
		Use: "set [text]", Short: "Replace the clipboard (reads stdin when no text is given)", Args: cobra.MaximumNArgs(1),
		Example: "  pc clip set \"hello\"\n  echo hello | pc clip set\n  pc clip set < notes.txt   # keeps secrets out of shell history",
		RunE: func(cmd *cobra.Command, args []string) error {
			var text string
			if len(args) == 1 {
				text = args[0]
			} else {
				b, err := io.ReadAll(io.LimitReader(app.Stdin, clipboard.MaxWrite+1))
				if err != nil {
					return err
				}
				text = string(b)
			}
			return RunAction(app, cmd, "clipboard.set", clipboard.SetInput{Text: text}, func(w io.Writer, r clipboard.Result) {
				if !app.Quiet {
					fmt.Fprintf(w, "copied %d bytes\n", r.Bytes)
				}
			})
		},
	}
	clear := &cobra.Command{
		Use: "clear", Short: "Clear the clipboard", Args: cobra.NoArgs, Example: "  pc clip clear",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "clipboard.clear", nil, func(w io.Writer, _ clipboard.Result) {
				if !app.Quiet {
					fmt.Fprintln(w, "clipboard cleared")
				}
			})
		},
	}
	cmd.AddCommand(get, set, clear)
	return cmd
}
