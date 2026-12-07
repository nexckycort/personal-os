package contract

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/daemon"
	"github.com/nexckycort/personal-os/internal/schema"
)

// TestProductionActionSchemas builds the real registry (registration
// does not modify the host) and checks that every action's input
// schema round-trips, accepts a synthesized minimal input and rejects
// unknown fields; output schemas must round-trip too.
func TestProductionActionSchemas(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{
		ConfigDir: filepath.Join(dir, "cfg"), ConfigFile: filepath.Join(dir, "cfg", "config.toml"),
		DataDir: filepath.Join(dir, "data"), Database: filepath.Join(dir, "data", "pos.db"),
		StateDir: filepath.Join(dir, "state"), CacheDir: filepath.Join(dir, "cache"), RuntimeDir: filepath.Join(dir, "rt"),
	}
	log := slog.New(slog.DiscardHandler)
	core, err := daemon.Build(t.Context(), daemon.Options{Paths: paths, Config: config.Default(), Log: log}, daemon.DefaultDeps())
	if err != nil {
		t.Fatal(err)
	}
	defer core.DB.Close()

	list := core.Registry.List()
	if len(list) == 0 {
		t.Fatal("no actions registered")
	}
	for _, a := range list {
		t.Run(a.Def.ID, func(t *testing.T) {
			var in, out schema.Schema
			if err := json.Unmarshal(a.InputSchema(), &in); err != nil {
				t.Fatalf("input schema: %v", err)
			}
			if err := json.Unmarshal(a.OutputSchema(), &out); err != nil {
				t.Fatalf("output schema: %v", err)
			}
			if err := in.Check(); err != nil {
				t.Fatal(err)
			}
			if in.Type != "object" || !in.AdditionalProperties.IsFalse() {
				t.Fatalf("input must be a closed object, got %s", a.InputSchema())
			}
			example, err := json.Marshal(exampleFor(&in))
			if err != nil {
				t.Fatal(err)
			}
			if err := in.ValidateJSON(example); err != nil {
				t.Errorf("example %s rejected: %v", example, err)
			}
			if err := in.ValidateJSON([]byte(`{"__unknown__":1}`)); err == nil {
				t.Error("unknown field accepted")
			}
		})
	}
}

// exampleFor synthesizes a minimal value satisfying an inferred schema.
func exampleFor(s *schema.Schema) any {
	types := s.Types
	if s.Type != "" {
		types = []string{s.Type}
	}
	t := ""
	for _, c := range types {
		if c != "null" {
			t = c
			break
		}
	}
	switch t {
	case "object":
		m := map[string]any{}
		for _, r := range s.Required {
			m[r] = exampleFor(s.Properties[r])
		}
		return m
	case "array":
		return []any{}
	case "string":
		return "x"
	case "integer", "number":
		if s.Minimum != nil {
			return *s.Minimum
		}
		return 0
	case "boolean":
		return false
	}
	return nil
}
