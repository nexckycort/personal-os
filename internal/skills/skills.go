// Package skills installs the embedded Agent Skills (SKILL.md format) into
// the skill directories of locally installed agents.
//
// Installed copies carry a manifest (.personal-os-skill.json) with a content
// hash, so `pc skill status` can tell up-to-date, outdated, locally modified
// and foreign (user-owned) skills apart. Foreign or modified skills are never
// overwritten or removed without explicit force.
package skills

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// ManifestFile marks a skill directory installed by Personal OS.
const ManifestFile = ".personal-os-skill.json"

// Skill is an embedded skill.
type Skill struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Files       []string `json:"files"`
	Hash        string   `json:"hash"`
}

// Catalog reads skills from an embedded FS.
type Catalog struct {
	fsys   fs.FS
	skills map[string]Skill
}

// NewCatalog indexes every <dir>/SKILL.md in fsys.
func NewCatalog(fsys fs.FS) (*Catalog, error) {
	c := &Catalog{fsys: fsys, skills: map[string]Skill{}}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(fsys, path.Join(e.Name(), "SKILL.md"))
		if err != nil {
			continue
		}
		fm, err := ParseFrontmatter(b)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", e.Name(), err)
		}
		if fm["name"] != e.Name() {
			return nil, fmt.Errorf("skill %s: frontmatter name %q must match directory", e.Name(), fm["name"])
		}
		s := Skill{Name: fm["name"], Description: fm["description"]}
		err = fs.WalkDir(fsys, e.Name(), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			s.Files = append(s.Files, strings.TrimPrefix(p, e.Name()+"/"))
			return nil
		})
		if err != nil {
			return nil, err
		}
		sort.Strings(s.Files)
		s.Hash, err = hashFS(fsys, e.Name(), s.Files)
		if err != nil {
			return nil, err
		}
		c.skills[s.Name] = s
	}
	return c, nil
}

// List returns skills sorted by name.
func (c *Catalog) List() []Skill {
	out := make([]Skill, 0, len(c.skills))
	for _, s := range c.skills {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns one skill.
func (c *Catalog) Get(name string) (Skill, error) {
	s, ok := c.skills[name]
	if !ok {
		return s, protocol.Errorf(protocol.CodeNotFound, "unknown skill %q (see `pc skill list`)", name)
	}
	return s, nil
}

// ReadFile returns an embedded file of a skill.
func (c *Catalog) ReadFile(name, file string) ([]byte, error) {
	return fs.ReadFile(c.fsys, path.Join(name, file))
}

// ParseFrontmatter extracts simple `key: value` pairs (including folded `>-`
// blocks) from the YAML frontmatter of a SKILL.md.
func ParseFrontmatter(b []byte) (map[string]string, error) {
	if !bytes.HasPrefix(b, []byte("---\n")) {
		return nil, errors.New("SKILL.md must start with YAML frontmatter (---)")
	}
	rest := b[4:]
	before, _, ok := bytes.Cut(rest, []byte("\n---"))
	if !ok {
		return nil, errors.New("unterminated frontmatter")
	}
	out := map[string]string{}
	var key string
	var folded []string
	flush := func() {
		if key != "" && folded != nil {
			out[key] = strings.Join(folded, " ")
		}
		key, folded = "", nil
	}
	sc := bufio.NewScanner(bytes.NewReader(before))
	for sc.Scan() {
		line := sc.Text()
		if folded != nil && (strings.HasPrefix(line, "  ") || strings.TrimSpace(line) == "") {
			if t := strings.TrimSpace(line); t != "" {
				folded = append(folded, t)
			}
			continue
		}
		flush()
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if v == ">-" || v == ">" || v == "|" {
			key, folded = k, []string{}
			continue
		}
		out[k] = strings.Trim(v, `"'`)
	}
	flush()
	if out["name"] == "" || out["description"] == "" {
		return nil, errors.New("frontmatter requires name and description")
	}
	return out, nil
}

func hashFS(fsys fs.FS, dir string, files []string) (string, error) {
	h := sha256.New()
	for _, f := range files {
		b, err := fs.ReadFile(fsys, path.Join(dir, f))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", f, len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Manifest is written next to installed skills.
type Manifest struct {
	Source  string   `json:"source"`
	Skill   string   `json:"skill"`
	Version string   `json:"version"`
	Hash    string   `json:"hash"`
	Files   []string `json:"files"`
}

// Target is an agent skills directory.
type Target struct {
	Agent  string `json:"agent"`
	Dir    string `json:"dir"`
	Exists bool   `json:"exists"` // the agent's home directory exists
}

// Targets returns the skill directories of supported agents. Locations were
// verified on codex-cli 0.174.0 ($CODEX_HOME/skills, default ~/.codex/skills),
// Claude Code (~/.claude/skills) and the shared Agent Skills location
// (~/.agents/skills, also read by Codex).
func Targets() []Target {
	home, _ := os.UserHomeDir()
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	ts := []Target{
		{Agent: "codex", Dir: filepath.Join(codexHome, "skills")},
		{Agent: "claude", Dir: filepath.Join(home, ".claude", "skills")},
		{Agent: "agents", Dir: filepath.Join(home, ".agents", "skills")},
	}
	for i := range ts {
		_, err := os.Stat(filepath.Dir(ts[i].Dir))
		ts[i].Exists = err == nil
	}
	return ts
}

// TargetFor resolves an agent name to its directory.
func TargetFor(agent string) (Target, error) {
	for _, t := range Targets() {
		if t.Agent == agent {
			return t, nil
		}
	}
	return Target{}, protocol.Errorf(protocol.CodeInvalidInput, "unknown agent %q (codex, claude, agents)", agent)
}

// Status values.
const (
	StatusMissing  = "missing"
	StatusUpToDate = "up-to-date"
	StatusOutdated = "outdated"
	StatusModified = "modified"
	StatusForeign  = "foreign" // exists, not installed by Personal OS
)

// SkillStatus is the installation state of a skill in a directory.
type SkillStatus struct {
	Skill  string `json:"skill"`
	Dir    string `json:"dir"`
	Status string `json:"status"`
}

func readManifest(dir string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// Status reports the state of skill name under root.
func (c *Catalog) Status(name, root string) (SkillStatus, error) {
	s, err := c.Get(name)
	if err != nil {
		return SkillStatus{}, err
	}
	dir := filepath.Join(root, name)
	st := SkillStatus{Skill: name, Dir: dir}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		st.Status = StatusMissing
		return st, nil
	}
	// A missing or unreadable manifest means the directory was not written
	// by pc: report it as foreign (never overwritten) rather than failing.
	m, mErr := readManifest(dir)
	if foreign := mErr != nil || m.Source != "personal-os"; foreign {
		st.Status = StatusForeign
		return st, nil
	}
	cur, err := hashFS(os.DirFS(dir), ".", m.Files)
	switch {
	case err != nil || cur != m.Hash:
		st.Status = StatusModified
	case m.Hash != s.Hash:
		st.Status = StatusOutdated
	default:
		st.Status = StatusUpToDate
	}
	return st, nil
}

// ErrConflict means an existing skill would be overwritten or removed.
var ErrConflict = errors.New("conflict")

// Install writes skill name into root/name. Existing foreign or modified
// skills are only replaced when force is true.
func (c *Catalog) Install(name, root string, force bool) (SkillStatus, error) {
	s, err := c.Get(name)
	if err != nil {
		return SkillStatus{}, err
	}
	st, err := c.Status(name, root)
	if err != nil {
		return st, err
	}
	if (st.Status == StatusForeign || st.Status == StatusModified) && !force {
		return st, fmt.Errorf("%w: %s exists and is %s; refusing to overwrite without confirmation", ErrConflict, st.Dir, st.Status)
	}
	if st.Status == StatusUpToDate {
		return st, nil
	}
	dir := st.Dir
	// Write into a temp dir then swap, so a failure leaves no half skill.
	if err := os.MkdirAll(root, 0o700); err != nil {
		return st, err
	}
	tmp, err := os.MkdirTemp(root, "."+name+".tmp-")
	if err != nil {
		return st, err
	}
	defer os.RemoveAll(tmp)
	for _, f := range s.Files {
		b, err := c.ReadFile(name, f)
		if err != nil {
			return st, err
		}
		dst := filepath.Join(tmp, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return st, err
		}
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			return st, err
		}
	}
	mb, _ := json.MarshalIndent(Manifest{Source: "personal-os", Skill: name, Version: buildinfo.Version, Hash: s.Hash, Files: s.Files}, "", "  ")
	if err := os.WriteFile(filepath.Join(tmp, ManifestFile), mb, 0o600); err != nil {
		return st, err
	}
	if st.Status != StatusMissing {
		if err := os.RemoveAll(dir); err != nil {
			return st, err
		}
	}
	if err := os.Rename(tmp, dir); err != nil {
		return st, err
	}
	st.Status = StatusUpToDate
	return st, nil
}

// Uninstall removes a skill installed by Personal OS. Foreign or modified
// skills require force.
func (c *Catalog) Uninstall(name, root string, force bool) (SkillStatus, error) {
	st, err := c.Status(name, root)
	if err != nil {
		return st, err
	}
	switch st.Status {
	case StatusMissing:
		return st, protocol.Errorf(protocol.CodeNotFound, "%s is not installed in %s", name, root)
	case StatusForeign, StatusModified:
		if !force {
			return st, fmt.Errorf("%w: %s is %s; refusing to remove without confirmation", ErrConflict, st.Dir, st.Status)
		}
	}
	if err := os.RemoveAll(st.Dir); err != nil {
		return st, err
	}
	st.Status = StatusMissing
	return st, nil
}
