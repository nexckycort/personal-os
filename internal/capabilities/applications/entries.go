// Package applications lists installed applications (XDG desktop entries),
// launches them in their own systemd scope, and maps running processes and
// windows back to applications.
package applications

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Entry is a parsed XDG desktop entry of Type=Application.
type Entry struct {
	ID          string   `json:"id" jsonschema:"desktop file id, e.g. org.kde.konsole.desktop"`
	Name        string   `json:"name"`
	GenericName string   `json:"generic_name,omitempty"`
	Comment     string   `json:"comment,omitempty"`
	Icon        string   `json:"icon,omitempty"`
	Exec        string   `json:"exec,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Terminal    bool     `json:"terminal"`
	NoDisplay   bool     `json:"no_display"`
	Path        string   `json:"path"`

	hidden     bool
	onlyShowIn []string
	notShowIn  []string
	tryExec    string
}

// Program returns the executable named by Exec (basename), skipping `env`
// assignments. Empty for flatpak/snap wrappers.
func (e Entry) Program() string {
	f := splitExec(e.Exec)
	for len(f) > 0 && (f[0] == "env" || strings.Contains(f[0], "=")) {
		f = f[1:]
	}
	if len(f) == 0 {
		return ""
	}
	p := filepath.Base(f[0])
	if p == "flatpak" || p == "snap" {
		return ""
	}
	return p
}

func splitExec(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && inQ && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case c == '"':
			inQ = !inQ
		case c == ' ' && !inQ:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// Locales returns lookup suffixes for a POSIX locale ("es_CO.UTF-8" → es_CO, es).
func Locales(lang string) []string {
	lang, _, _ = strings.Cut(lang, ".")
	lang, _, _ = strings.Cut(lang, "@")
	if lang == "" || lang == "C" || lang == "POSIX" {
		return nil
	}
	out := []string{lang}
	if l, _, ok := strings.Cut(lang, "_"); ok {
		out = append(out, l)
	}
	return out
}

// ParseEntry parses a desktop file. ok is false for non-application entries.
func ParseEntry(r *bufio.Scanner, id, path string, locales []string) (Entry, bool) {
	e := Entry{ID: id, Path: path}
	inMain := false
	typ := ""
	localized := map[string]string{}
	vals := map[string]string{}
	for r.Scan() {
		line := strings.TrimSpace(r.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		if line[0] == '[' {
			inMain = line == "[Desktop Entry]"
			continue
		}
		if !inMain {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if i := strings.IndexByte(k, '['); i > 0 && strings.HasSuffix(k, "]") {
			localized[k] = v
			continue
		}
		vals[k] = v
	}
	typ = vals["Type"]
	if typ != "Application" {
		return e, false
	}
	pick := func(k string) string {
		for _, l := range locales {
			if v, ok := localized[k+"["+l+"]"]; ok && v != "" {
				return v
			}
		}
		return vals[k]
	}
	e.Name = pick("Name")
	e.GenericName = pick("GenericName")
	e.Comment = pick("Comment")
	e.Icon = vals["Icon"]
	e.Exec = vals["Exec"]
	e.Terminal = vals["Terminal"] == "true"
	e.NoDisplay = vals["NoDisplay"] == "true"
	e.hidden = vals["Hidden"] == "true"
	e.tryExec = vals["TryExec"]
	e.Categories = list(vals["Categories"])
	e.Keywords = list(pick("Keywords"))
	e.onlyShowIn = list(vals["OnlyShowIn"])
	e.notShowIn = list(vals["NotShowIn"])
	return e, e.Name != ""
}

func list(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// DataDirs returns the application directories in precedence order.
func DataDirs() []string {
	home, _ := os.UserHomeDir()
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local/share")
	}
	dirs := []string{filepath.Join(dataHome, "applications")}
	dd := os.Getenv("XDG_DATA_DIRS")
	if dd == "" {
		dd = "/usr/local/share:/usr/share"
	}
	seen := map[string]bool{dirs[0]: true}
	for d := range strings.SplitSeq(dd, ":") {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		p := filepath.Join(d, "applications")
		if !seen[p] {
			seen[p] = true
			dirs = append(dirs, p)
		}
	}
	return dirs
}

// Index loads entries from dirs (earlier dirs take precedence). Entries with
// Hidden=true mask lower-precedence ones. desktops is XDG_CURRENT_DESKTOP.
func Index(dirs []string, locales []string, desktops []string, lookPath func(string) (string, error)) []Entry {
	byID := map[string]Entry{}
	masked := map[string]bool{}
	for _, dir := range dirs {
		// The callback never returns an error (unreadable entries are skipped),
		// so WalkDir cannot fail.
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".desktop") {
				return nil
			}
			rel, _ := filepath.Rel(dir, path)
			id := strings.ReplaceAll(rel, string(filepath.Separator), "-")
			if _, ok := byID[id]; ok || masked[id] {
				return nil
			}
			f, err := os.Open(path) //nolint:gosec // G122: read-only parse of XDG application dirs; a swapped symlink can only change which .desktop text is read
			if err != nil {
				return nil
			}
			defer f.Close()
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			e, ok := ParseEntry(sc, id, path, locales)
			if !ok {
				return nil
			}
			if e.hidden {
				masked[id] = true
				return nil
			}
			if !shownIn(e, desktops) {
				return nil
			}
			if e.tryExec != "" && lookPath != nil {
				if _, err := lookPath(e.tryExec); err != nil {
					return nil
				}
			}
			byID[id] = e
			return nil
		})
	}
	out := make([]Entry, 0, len(byID))
	for _, e := range byID {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func shownIn(e Entry, desktops []string) bool {
	has := func(list []string) bool {
		for _, l := range list {
			for _, d := range desktops {
				if strings.EqualFold(l, d) {
					return true
				}
			}
		}
		return false
	}
	if len(e.onlyShowIn) > 0 && !has(e.onlyShowIn) {
		return false
	}
	return !has(e.notShowIn)
}

// Search ranks entries for a query: exact id/name, name prefix, name
// substring, then generic name/keywords/comment matches.
func Search(entries []Entry, q string) []Entry {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	type scored struct {
		e Entry
		s int
	}
	var res []scored
	for _, e := range entries {
		name := strings.ToLower(e.Name)
		id := strings.ToLower(strings.TrimSuffix(e.ID, ".desktop"))
		s := 0
		switch {
		case id == q || name == q || strings.HasSuffix(id, "."+q):
			s = 100
		case strings.HasPrefix(name, q):
			s = 80
		case strings.Contains(name, q) || strings.Contains(id, q):
			s = 60
		case strings.Contains(strings.ToLower(e.GenericName), q):
			s = 40
		default:
			for _, k := range e.Keywords {
				if strings.Contains(strings.ToLower(k), q) {
					s = 30
					break
				}
			}
			if s == 0 && strings.Contains(strings.ToLower(e.Comment), q) {
				s = 20
			}
		}
		if s > 0 {
			if e.NoDisplay {
				s -= 10
			}
			res = append(res, scored{e, s})
		}
	}
	sort.SliceStable(res, func(i, j int) bool { return res[i].s > res[j].s })
	out := make([]Entry, len(res))
	for i, r := range res {
		out[i] = r.e
	}
	return out
}

// Resolve finds exactly one entry for a target (id, id without .desktop,
// exact name, or a unique best search hit).
func Resolve(entries []Entry, target string) (Entry, []Entry) {
	t := strings.TrimSpace(target)
	for _, e := range entries {
		if e.ID == t || e.ID == t+".desktop" {
			return e, nil
		}
	}
	var exact []Entry
	for _, e := range entries {
		if strings.EqualFold(e.Name, t) {
			exact = append(exact, e)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return Entry{}, exact
	}
	hits := Search(entries, t)
	var top []Entry
	for _, h := range hits {
		if h.NoDisplay {
			continue
		}
		top = append(top, h)
	}
	if len(top) == 1 {
		return top[0], nil
	}
	// A single exact id-suffix match (e.g. "konsole" → org.kde.konsole) wins.
	var suffix []Entry
	for _, h := range top {
		if strings.HasSuffix(strings.ToLower(strings.TrimSuffix(h.ID, ".desktop")), "."+strings.ToLower(t)) {
			suffix = append(suffix, h)
		}
	}
	if len(suffix) == 1 {
		return suffix[0], nil
	}
	return Entry{}, top
}
