package packages

import (
	"strings"
	"testing"
)

func TestParsers(t *testing.T) {
	ss := ParseSs([]byte("cachyos-v3/bash 5.3.20-2 [installed]\n    The GNU Bourne Again shell\nextra/fish 4.0-1\n    Smart shell\n"))
	if len(ss) != 2 || !ss[0].Installed || ss[0].Repo != "cachyos-v3" || ss[1].Installed || ss[1].Description != "Smart shell" {
		t.Fatalf("%+v", ss)
	}
	q := ParseQ([]byte("a52dec 0.8.0-3.1\nbash 5.3\n"))
	if len(q) != 2 || q[1].Version != "5.3" {
		t.Fatalf("%+v", q)
	}
	info := ParseInfo([]byte("Name            : bash\nDepends On      : readline  glibc\n                  ncurses\nVersion         : 5.3\n\nName            : bash\nVersion         : 5.2\n"))
	if len(info) != 2 || info[0]["Depends On"] != "readline  glibc ncurses" || info[1]["Version"] != "5.2" {
		t.Fatalf("%+v", info)
	}
	up := ParseUpdates([]byte("bash 5.3.20-2 -> 5.3.20-3\nnoise\n"))
	if len(up) != 1 || up[0].NewVersion != "5.3.20-3" {
		t.Fatalf("%+v", up)
	}
}

func TestCommandsNeverPartialUpgrade(t *testing.T) {
	in := strings.Join(InstallArgs([]string{"firefox"}, false), " ")
	if in != "-S --needed --noconfirm -- firefox" {
		t.Fatal(in)
	}
	if strings.Join(UpdateArgs(false), " ") != "-Syu --noconfirm" {
		t.Fatal("update must be a full -Syu")
	}
	if strings.Join(UpdateArgs(true), " ") != "-Su --print" {
		t.Fatal("dry-run update must not refresh databases")
	}
	if strings.Join(RemoveArgs([]string{"x"}, true), " ") != "-Rs --print -- x" {
		t.Fatal("remove dry-run")
	}
	c := PrivilegedCommand(InstallArgs([]string{"x"}, false))
	if c.Name != "pkexec" || c.Args[0] != "pacman" {
		t.Fatalf("%+v", c)
	}
}

func TestValidation(t *testing.T) {
	for _, bad := range []string{"-x", "--overwrite=*", "a b", "", "A", "x;y", strings.Repeat("a", 200)} {
		if (&TargetsInput{Packages: []string{bad}}).Validate() == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, good := range []string{"firefox", "lib32-glibc", "gtk+3", "python-pip", "r8168-dkms", "a52dec"} {
		if err := (&TargetsInput{Packages: []string{good}}).Validate(); err != nil {
			t.Errorf("rejected %q: %v", good, err)
		}
	}
	if (&SearchInput{Query: "--help"}).Validate() == nil {
		t.Fatal("option-like query accepted")
	}
}
