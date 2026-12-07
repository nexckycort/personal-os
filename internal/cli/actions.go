package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/protocol"
)

func init() {
	addCommand(newActionsCmd)
	addCommand(newActionCmd)
}

func newActionsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "actions", Short: "Discover registered actions"}
	var category string
	var allowed bool
	list := &cobra.Command{
		Use:     "list",
		Short:   "List actions and whether this client may run them",
		Example: "  pc actions list\n  pc actions list --category audio --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			l, err := app.Client().Actions(ctx, category, allowed)
			if err != nil {
				return err
			}
			return app.Output(l, func(w io.Writer) {
				t := Table(w)
				fmt.Fprintln(t, "ID\tRISK\tAVAILABILITY\tALLOWED\tDESCRIPTION")
				for _, a := range l.Actions {
					fmt.Fprintf(t, "%s\t%s\t%s\t%v\t%s\n", a.ID, a.Risk, app.statusColor(a.Availability.Status), a.Allowed, a.Description)
				}
				t.Flush()
			})
		},
	}
	list.Flags().StringVar(&category, "category", "", "filter by category")
	list.Flags().BoolVar(&allowed, "allowed", false, "only actions this client may run")
	inspect := &cobra.Command{
		Use:     "inspect <action-id>",
		Short:   "Show an action's definition and schemas",
		Example: "  pc actions inspect system.memory",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			a, err := app.Client().Action(ctx, args[0])
			if err != nil {
				return err
			}
			return app.Output(a, func(w io.Writer) {
				KV(w, "ID", a.ID, "Name", a.Name, "Description", a.Description, "Category", a.Category,
					"Capability", a.Capability, "Risk", a.Risk, "Permissions", strings.Join(a.Permissions, ", "),
					"Privileged", a.Privileged, "Confirmation", a.RequiresConfirmation, "Dry-run", a.DryRun,
					"Idempotent", a.Idempotent, "Mode", a.Mode, "Timeout", fmt.Sprintf("%dms", a.TimeoutMS),
					"Availability", app.statusColor(a.Availability.Status)+" "+a.Availability.Reason, "Allowed", a.Allowed)
				fmt.Fprintf(w, "\nInput schema:\n%s\n\nOutput schema:\n%s\n", indent(a.InputSchema), indent(a.OutputSchema))
			})
		},
	}
	cmd.AddCommand(list, inspect)
	return cmd
}

func indent(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.MarshalIndent(v, "  ", "  ")
	return "  " + string(b)
}

func newActionCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "action", Short: "Run any registered action"}
	var input string
	var background bool
	run := &cobra.Command{
		Use:   "run <action-id>",
		Short: "Execute an action with a JSON input",
		Example: `  pc action run system.uptime
  pc action run audio.volume.set --input '{"volume":50}'
  echo '{"volume":50}' | pc action run audio.volume.set --input -`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw := json.RawMessage(input)
			if input == "-" {
				b, err := io.ReadAll(io.LimitReader(app.Stdin, protocol.MaxRequestBytes))
				if err != nil {
					return err
				}
				raw = b
			}
			if input != "" && !json.Valid(raw) {
				return usageError("--input is not valid JSON")
			}
			resp, err := app.Execute(cmd, args[0], raw, background)
			if err != nil {
				return err
			}
			if app.JSON {
				return app.PrintJSON(resp)
			}
			if resp.TaskID != "" {
				fmt.Fprintf(app.Stdout, "started task %s (pc task status %s)\n", resp.TaskID, resp.TaskID)
				return nil
			}
			fmt.Fprintln(app.Stdout, strings.TrimPrefix(indent(resp.Output), "  "))
			return nil
		},
	}
	run.Flags().StringVarP(&input, "input", "i", "", "JSON input object, or - to read stdin")
	run.Flags().BoolVar(&background, "background", false, "run as a background task")
	cmd.AddCommand(run)
	return cmd
}

// Execute runs an action through the daemon and handles the approval flow:
// when the daemon requires approval and the CLI runs in an interactive
// terminal, the user is asked to confirm; the daemon verifies the approval
// (exact action+input, this client, expiry, single use).
func (a *App) Execute(cmd *cobra.Command, id string, input json.RawMessage, background bool) (protocol.ExecuteResponse, error) {
	ctx, cancel := a.Ctx(cmd)
	defer cancel()
	req := protocol.ExecuteRequest{Input: input, DryRun: a.DryRun, Background: background}
	resp, err := a.Client().Execute(ctx, id, req)
	if err != nil {
		return resp, err
	}
	if resp.Status == protocol.ExecApprovalRequired && resp.Approval != nil {
		apr := resp.Approval
		if !isTerminal(a.Stdin) || !isTerminal(a.Stderr) {
			return resp, &exitError{code: ExitApproval, err: fmt.Errorf("%s requires approval (id %s). Approve from a terminal or the dashboard:\n  pc approvals approve %s", id, apr.ID, apr.ID)}
		}
		fmt.Fprintf(a.Stderr, "%s %s\n  %s\nApprove? [y/N] ", a.yellow("⚠ confirmation required:"), id, apr.Summary)
		line, _ := bufio.NewReader(a.Stdin).ReadString('\n')
		if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
			if _, err := a.Client().ResolveApproval(ctx, apr.ID, false); err != nil {
				return resp, err
			}
			return resp, &exitError{code: ExitApproval, err: errors.New("cancelled")}
		}
		if _, err := a.Client().ResolveApproval(ctx, apr.ID, true); err != nil {
			return resp, err
		}
		req.ApprovalID = apr.ID
		resp, err = a.Client().Execute(ctx, id, req)
		if err != nil {
			return resp, err
		}
	}
	if resp.Error != nil {
		return resp, resp.Error
	}
	return resp, nil
}

// Call executes an action and decodes its output into out.
func (a *App) Call(cmd *cobra.Command, id string, input any, out any) error {
	var raw json.RawMessage
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		raw = b
	}
	resp, err := a.Execute(cmd, id, raw, false)
	if err != nil {
		return err
	}
	if out != nil && len(resp.Output) > 0 {
		return json.Unmarshal(resp.Output, out)
	}
	return nil
}

// RunAction executes an action and prints its output: raw JSON with --json,
// otherwise via human (which receives the decoded output).
func RunAction[O any](app *App, cmd *cobra.Command, id string, input any, human func(w io.Writer, out O)) error {
	var out O
	if err := app.Call(cmd, id, input, &out); err != nil {
		return err
	}
	return app.Output(out, func(w io.Writer) { human(w, out) })
}

var _ = os.Stdin
