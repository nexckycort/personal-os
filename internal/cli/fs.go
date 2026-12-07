package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/files"
)

func init() { addCommand(newFsCmd) }

func printFileEntries(app *App, w io.Writer, es []files.Entry, full bool) {
	t := Table(w)
	for _, e := range es {
		name := e.Name
		if full {
			name = e.Path
		}
		if e.Type == "dir" {
			name = app.color("34", name+"/")
		}
		if e.SymlinkTarget != "" {
			name += " -> " + e.SymlinkTarget
		}
		size := "-"
		if e.Type == "file" {
			size = SizeBytes(e.Size)
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", e.Mode, size, e.ModTime.Local().Format("2006-01-02 15:04"), name)
	}
	t.Flush()
}

func newFsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "fs", Short: "Browse and manage files inside the allowed directories (files.allowed_roots)"}

	var hidden bool
	var limit int
	list := &cobra.Command{
		Use: "list [path]", Short: "List a directory", Example: "  pc fs list ~/Downloads\n  pc fs list ~/Documents --hidden --json", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := "~/Downloads"
			if len(args) == 1 {
				p = args[0]
			}
			return RunAction(app, cmd, "files.list", map[string]any{"path": p, "hidden": hidden, "limit": limit}, func(w io.Writer, out files.ListOutput) {
				printFileEntries(app, w, out.Entries, false)
				if out.Truncated {
					fmt.Fprintln(w, app.dim("(truncated; use --limit)"))
				}
			})
		},
	}
	list.Flags().BoolVar(&hidden, "hidden", false, "include dotfiles")
	list.Flags().IntVar(&limit, "limit", 1000, "maximum entries")

	var depth int
	search := &cobra.Command{
		Use: "search <path> <query>", Short: "Find files by name (case-insensitive substring)", Example: "  pc fs search ~/Documents invoice", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "files.search", map[string]any{"path": args[0], "query": args[1], "max_depth": depth, "limit": limit, "hidden": hidden}, func(w io.Writer, out files.SearchOutput) {
				printFileEntries(app, w, out.Results, true)
				if out.Truncated {
					fmt.Fprintln(w, app.dim("(truncated)"))
				}
			})
		},
	}
	search.Flags().IntVar(&depth, "depth", 5, "maximum directory depth")
	search.Flags().IntVar(&limit, "limit", 200, "maximum results")
	search.Flags().BoolVar(&hidden, "hidden", false, "include dotfiles")

	stat := &cobra.Command{
		Use: "stat <path>", Short: "Show file metadata", Example: "  pc fs stat ~/Downloads/file.pdf", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "files.stat", map[string]string{"path": args[0]}, func(w io.Writer, e files.Entry) {
				KV(w, "Path", e.Path, "Type", e.Type, "Size", SizeBytes(e.Size), "Mode", e.Mode, "Modified", e.ModTime.Local().Format("2006-01-02 15:04:05"), "Symlink", e.SymlinkTarget)
			})
		},
	}

	transfer := func(cmdName string, r files.TransferResult, w io.Writer) {
		prefix := ""
		if r.DryRun {
			prefix = "[dry-run] would "
		}
		fmt.Fprintf(w, "%s%s %s -> %s\n", prefix, cmdName, r.Source, r.Destination)
	}

	mkdir := &cobra.Command{
		Use: "mkdir <path>", Short: "Create a directory", Example: "  pc fs mkdir ~/Documents/taxes", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "files.mkdir", map[string]string{"path": args[0]}, func(w io.Writer, e files.Entry) {
				if app.DryRun {
					fmt.Fprintf(w, "[dry-run] would create %s\n", e.Path)
					return
				}
				fmt.Fprintf(w, "created %s\n", e.Path)
			})
		},
	}
	var noWait bool
	cp := &cobra.Command{
		Use: "copy <source> <destination>", Aliases: []string{"cp"}, Short: "Copy a file (never overwrites)", Example: "  pc fs copy ~/Downloads/a.pdf ~/Documents/", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTaskAction(app, cmd, "files.copy", map[string]string{"source": args[0], "destination": args[1]}, noWait, func(w io.Writer, r files.TransferResult) {
				transfer("copied", r, w)
			})
		},
	}
	cp.Flags().BoolVar(&noWait, "no-wait", false, "return the task ID immediately")
	mv := &cobra.Command{
		Use: "move <source> <destination>", Aliases: []string{"mv"}, Short: "Move a file or directory (never overwrites)", Example: "  pc fs move ~/Downloads/a.pdf ~/Documents/", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "files.move", map[string]string{"source": args[0], "destination": args[1]}, func(w io.Writer, r files.TransferResult) {
				transfer("moved", r, w)
			})
		},
	}
	rename := &cobra.Command{
		Use: "rename <path> <new-name>", Short: "Rename within the same directory", Example: "  pc fs rename ~/Documents/a.pdf b.pdf", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "files.rename", map[string]string{"path": args[0], "new_name": args[1]}, func(w io.Writer, r files.TransferResult) {
				transfer("renamed", r, w)
			})
		},
	}
	var listTrash bool
	trash := &cobra.Command{
		Use: "trash [path]", Short: "Move to the trash (recoverable), or list it with --list", Example: "  pc fs trash ~/Downloads/old.zip\n  pc fs trash --list", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if listTrash || len(args) == 0 {
				return RunAction(app, cmd, "files.trash.list", map[string]any{}, func(w io.Writer, out files.TrashListOutput) {
					if len(out.Items) == 0 {
						fmt.Fprintln(w, "trash is empty")
						return
					}
					t := Table(w)
					fmt.Fprintln(t, "ID\tDELETED\tORIGINAL PATH")
					for _, it := range out.Items {
						fmt.Fprintf(t, "%s\t%s\t%s\n", it.ID, it.DeletedAt.Local().Format("2006-01-02 15:04"), it.OriginalPath)
					}
					t.Flush()
				})
			}
			return RunAction(app, cmd, "files.trash", map[string]string{"path": args[0]}, func(w io.Writer, it files.TrashItem) {
				if app.DryRun {
					fmt.Fprintf(w, "[dry-run] would trash %s\n", it.OriginalPath)
					return
				}
				fmt.Fprintf(w, "trashed %s (restore with: pc fs restore %s)\n", it.OriginalPath, quoteArg(it.ID))
			})
		},
	}
	trash.Flags().BoolVar(&listTrash, "list", false, "list trashed items")
	restore := &cobra.Command{
		Use: "restore <trash-id>", Short: "Restore a trashed item to its original location", Example: "  pc fs restore old.zip", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "files.restore", map[string]string{"id": args[0]}, func(w io.Writer, it files.TrashItem) {
				if app.DryRun {
					fmt.Fprintf(w, "[dry-run] would restore %s\n", it.OriginalPath)
					return
				}
				fmt.Fprintf(w, "restored %s\n", it.OriginalPath)
			})
		},
	}
	open := &cobra.Command{
		Use: "open [path]", Short: "Open a file or folder with its default application (folders open in the file manager)",
		Example: "  pc fs open ~/Downloads\n  pc fs open ~/Documents/report.pdf", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := "~/Downloads"
			if len(args) == 1 {
				p = args[0]
			}
			return RunAction(app, cmd, "files.open", files.PathInput{Path: p}, func(w io.Writer, o files.Opened) {
				if !app.Quiet {
					fmt.Fprintf(w, "opened %s\n", o.Path)
				}
			})
		},
	}
	cmd.AddCommand(list, search, stat, open, mkdir, cp, mv, rename, trash, restore)
	return cmd
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " '\"$`\\") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}
