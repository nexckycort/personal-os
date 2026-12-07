package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeGitHub serves /api/releases/latest and /dl/v<ver>/<asset>.
func fakeGitHub(t *testing.T, tag string, assets map[string][]byte) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "pc/test" {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		if tag == "" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"tag_name":%q,"draft":false}`, tag)
	})
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		b, ok := assets[strings.TrimPrefix(r.URL.Path, "/dl/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Client{API: srv.URL + "/api", Download: srv.URL + "/dl", HTTP: srv.Client(), UserAgent: "pc/test", OS: "linux", Arch: "amd64"}
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestLatestAndFetch(t *testing.T) {
	bin := []byte("\x7fELF fake binary")
	sums := sha([]byte("other")) + "  personal-os_1.2.3_linux_amd64.tar.gz\n" + sha(bin) + "  pc_1.2.3_linux_amd64\n"
	c := fakeGitHub(t, "v1.2.3", map[string][]byte{
		"v1.2.3/checksums.txt":        []byte(sums),
		"v1.2.3/pc_1.2.3_linux_amd64": bin,
	})
	ctx := context.Background()
	v, err := c.Latest(ctx)
	if err != nil || v.String() != "1.2.3" {
		t.Fatalf("Latest = %v, %v", v, err)
	}
	got, sum, err := c.Fetch(ctx, v)
	if err != nil || string(got) != string(bin) || sum != sha(bin) {
		t.Fatalf("Fetch = %q, %s, %v", got, sum, err)
	}
}

func TestFetchRejects(t *testing.T) {
	v := Version{Major: 1, Minor: 2, Patch: 3}
	elf := []byte("\x7fELF good")
	cases := map[string]struct {
		assets map[string][]byte
		want   string
	}{
		"checksum mismatch": {map[string][]byte{
			"v1.2.3/checksums.txt":        []byte(sha(elf) + "  pc_1.2.3_linux_amd64\n"),
			"v1.2.3/pc_1.2.3_linux_amd64": []byte("\x7fELF tampered"),
		}, "checksum mismatch"},
		"not elf": {map[string][]byte{
			"v1.2.3/checksums.txt":        []byte(sha([]byte("#!/bin/sh")) + "  pc_1.2.3_linux_amd64\n"),
			"v1.2.3/pc_1.2.3_linux_amd64": []byte("#!/bin/sh"),
		}, "not an ELF"},
		"no asset for platform": {map[string][]byte{
			"v1.2.3/checksums.txt": []byte(sha(elf) + "  pc_1.2.3_linux_arm64\n"),
		}, "no pc_1.2.3_linux_amd64 asset"},
		"bad digest": {map[string][]byte{
			"v1.2.3/checksums.txt": []byte("zz  pc_1.2.3_linux_amd64\n"),
		}, "invalid digest"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := fakeGitHub(t, "", tc.assets).Fetch(context.Background(), v)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if _, _, err := fakeGitHub(t, "", nil).Fetch(context.Background(), v); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing release: %v", err)
	}
	if _, err := fakeGitHub(t, "", nil).Latest(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no releases: %v", err)
	}
}

func TestVersion(t *testing.T) {
	for _, s := range []string{"", "dev", "1.2", "v1.2.x", "01.2.3", "1.2.3.4"} {
		if _, ok := ParseVersion(s); ok {
			t.Errorf("ParseVersion(%q) accepted", s)
		}
	}
	// Ascending order (semver 2.0.0 precedence, plus build metadata ignored).
	order := []string{"0.1.0-5-gabc1234", "0.1.0", "v0.1.1-next", "0.1.1", "0.2.0-alpha", "0.2.0-alpha.1", "0.2.0-alpha.beta", "0.2.0-beta.2", "0.2.0-beta.11", "0.2.0-rc.1", "0.2.0+build.7", "1.0.0"}
	for i := range len(order) - 1 {
		a, okA := ParseVersion(order[i])
		b, okB := ParseVersion(order[i+1])
		if !okA || !okB || a.Compare(b) >= 0 || b.Compare(a) <= 0 {
			t.Errorf("want %s < %s", order[i], order[i+1])
		}
	}
	v, _ := ParseVersion("v0.1.0-5-gabc1234")
	if v.IsRelease() || v.String() != "0.1.0-5-gabc1234" {
		t.Errorf("dev build parsed as %v", v)
	}
}
