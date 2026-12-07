package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// PathInput addresses one path.
type PathInput struct {
	Path string `json:"path" jsonschema:"absolute path or ~/path inside an allowed root"`
}

// ListInput is the input of files.list.
type ListInput struct {
	Path   string `json:"path" jsonschema:"directory to list"`
	Hidden bool   `json:"hidden,omitempty" jsonschema:"include dotfiles"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum entries (default 1000, max 10000)"`
}

func (in *ListInput) Validate() error {
	if in.Limit < 0 || in.Limit > 10000 {
		return errors.New("limit must be between 0 and 10000")
	}
	return nil
}

// ListOutput is the output of files.list.
type ListOutput struct {
	Path      string  `json:"path"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated"`
}

// SearchInput is the input of files.search.
type SearchInput struct {
	Path     string `json:"path" jsonschema:"directory to search beneath"`
	Query    string `json:"query" jsonschema:"case-insensitive substring of the file name"`
	MaxDepth int    `json:"max_depth,omitempty" jsonschema:"maximum directory depth (default 5, max 20)"`
	Limit    int    `json:"limit,omitempty" jsonschema:"maximum results (default 200, max 2000)"`
	Hidden   bool   `json:"hidden,omitempty"`
}

func (in *SearchInput) Validate() error {
	if in.Query == "" {
		return errors.New("query is required")
	}
	if in.MaxDepth < 0 || in.MaxDepth > 20 || in.Limit < 0 || in.Limit > 2000 {
		return errors.New("max_depth must be 0..20 and limit 0..2000")
	}
	return nil
}

// SearchOutput is the output of files.search.
type SearchOutput struct {
	Results   []Entry `json:"results"`
	Truncated bool    `json:"truncated"`
}

// TransferInput is the input of files.copy and files.move.
type TransferInput struct {
	Source      string `json:"source"`
	Destination string `json:"destination" jsonschema:"target path, or an existing directory to place the source in"`
}

// RenameInput is the input of files.rename.
type RenameInput struct {
	Path    string `json:"path"`
	NewName string `json:"new_name" jsonschema:"new file name (single component)"`
}

// RestoreInput is the input of files.restore.
type RestoreInput struct {
	ID string `json:"id" jsonschema:"trash item id from files.trash.list"`
}

// TrashListInput is the input of files.trash.list.
type TrashListInput struct {
	Limit int `json:"limit,omitempty"`
}

// TrashListOutput is the output of files.trash.list.
type TrashListOutput struct {
	Items []TrashItem `json:"items"`
}

// Register adds the files capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	sb := NewSandbox(d.Config.Files.AllowedRoots)
	dataHome := filepath.Dir(d.Paths.DataDir)
	trash := Trash{Dir: filepath.Join(dataHome, "Trash")}
	register(reg, sb, trash)
	registerOpen(reg, sb, capabilities.ScopeSpawner{Runner: d.Runner})
}

func summarizePath(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "file operation"
	}
	return fmt.Sprintf("%v", m)
}

func register(reg *actions.Registry, sb *Sandbox, trash Trash) {
	reg.AddCapability(actions.Capability{
		ID:          "files",
		Description: "File browsing and safe file operations restricted to allowed directories",
		Check: func(context.Context) protocol.Availability {
			if len(sb.Roots()) == 0 {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "no allowed roots configured (files.allowed_roots)"}
			}
			return protocol.Availability{Status: protocol.Available, Details: map[string]string{"roots": fmt.Sprint(sb.Roots())}}
		},
	})
	read := actions.Definition{Category: "files", Capability: "files", Risk: protocol.RiskRead, Permissions: []string{"files.read"}, Idempotent: true, Timeout: 10 * time.Second}
	write := actions.Definition{Category: "files", Capability: "files", Risk: protocol.RiskWrite, Permissions: []string{"files.write"}, DryRun: true, Timeout: 30 * time.Second, Summarize: summarizePath}

	def := read
	def.ID, def.Name, def.Description = "files.list", "List directory", "List entries of a directory inside the allowed roots"
	actions.Register(reg, def, func(ctx context.Context, in ListInput, _ *actions.Exec) (ListOutput, error) {
		limit := in.Limit
		if limit == 0 {
			limit = 1000
		}
		es, trunc, err := sb.List(in.Path, in.Hidden, limit)
		if err != nil {
			return ListOutput{}, err
		}
		p, _ := normalize(in.Path)
		return ListOutput{Path: p, Entries: es, Truncated: trunc}, nil
	})

	def = read
	def.ID, def.Name, def.Description = "files.stat", "Stat path", "Metadata of a file or directory (symlinks are not followed)"
	actions.Register(reg, def, func(ctx context.Context, in PathInput, _ *actions.Exec) (Entry, error) {
		return sb.Stat(in.Path)
	})

	def = read
	def.ID, def.Name, def.Description, def.Timeout = "files.search", "Search files", "Find files by name beneath a directory (symlinks are not followed)", 30*time.Second
	actions.Register(reg, def, func(ctx context.Context, in SearchInput, _ *actions.Exec) (SearchOutput, error) {
		depth, limit := in.MaxDepth, in.Limit
		if depth == 0 {
			depth = 5
		}
		if limit == 0 {
			limit = 200
		}
		res, trunc, err := sb.Search(ctx, in.Path, in.Query, depth, limit, in.Hidden)
		if err != nil {
			return SearchOutput{}, err
		}
		if res == nil {
			res = []Entry{}
		}
		return SearchOutput{Results: res, Truncated: trunc}, nil
	})

	def = read
	def.ID, def.Name, def.Description = "files.trash.list", "List trash", "List items in the home trash"
	actions.Register(reg, def, func(ctx context.Context, in TrashListInput, _ *actions.Exec) (TrashListOutput, error) {
		items, err := trash.List(in.Limit)
		return TrashListOutput{Items: items}, err
	})

	def = write
	def.ID, def.Name, def.Description = "files.mkdir", "Create directory", "Create a directory (parent must exist)"
	actions.Register(reg, def, func(ctx context.Context, in PathInput, x *actions.Exec) (Entry, error) {
		return sb.Mkdir(in.Path, x.DryRun)
	})

	def = write
	def.ID, def.Name, def.Description = "files.copy", "Copy file", "Copy a regular file; never overwrites existing files"
	def.Mode, def.Timeout = protocol.ModeTask, 2*time.Hour
	actions.Register(reg, def, func(ctx context.Context, in TransferInput, x *actions.Exec) (TransferResult, error) {
		return sb.Copy(ctx, in.Source, in.Destination, x.DryRun, x.ReportProgress)
	})

	def = write
	def.ID, def.Name, def.Description = "files.move", "Move", "Move a file or directory on the same filesystem; never overwrites"
	actions.Register(reg, def, func(ctx context.Context, in TransferInput, x *actions.Exec) (TransferResult, error) {
		return sb.Move(in.Source, in.Destination, x.DryRun)
	})

	def = write
	def.ID, def.Name, def.Description = "files.rename", "Rename", "Rename a file or directory within its directory"
	actions.Register(reg, def, func(ctx context.Context, in RenameInput, x *actions.Exec) (TransferResult, error) {
		return sb.Rename(in.Path, in.NewName, x.DryRun)
	})

	def = write
	def.ID, def.Name, def.Description, def.Permissions = "files.trash", "Move to trash", "Move a file or directory to the FreeDesktop home trash (recoverable)", []string{"files.trash"}
	actions.Register(reg, def, func(ctx context.Context, in PathInput, x *actions.Exec) (TrashItem, error) {
		return trash.Put(sb, in.Path, x.DryRun)
	})

	def = write
	def.ID, def.Name, def.Description, def.Permissions = "files.restore", "Restore from trash", "Restore a trashed item to its original location", []string{"files.trash"}
	actions.Register(reg, def, func(ctx context.Context, in RestoreInput, x *actions.Exec) (TrashItem, error) {
		return trash.Restore(sb, in.ID, x.DryRun)
	})
}
