package contract

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestGeneratedUpToDate fails when committed contract files differ from what
// the Go types produce. Fix with `make generate`.
func TestGeneratedUpToDate(t *testing.T) {
	files, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join("..", "..")
	for p, want := range files {
		got, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Errorf("%s: %v (run make generate)", p, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is stale; run make generate", p)
		}
	}
}

func TestSchemasCoverProtocol(t *testing.T) {
	s, err := Schemas()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ExecuteRequest", "ExecuteResponse", "Action", "Event", "SessionInfo"} {
		if s[n] == nil {
			t.Errorf("missing schema %s", n)
		}
	}
	if a := s["ExecuteResponse"].Properties["approval"]; len(a.AnyOf) == 0 || a.AnyOf[0].Ref != "#/components/schemas/Approval" {
		t.Errorf("nested named types must be references")
	}
}
