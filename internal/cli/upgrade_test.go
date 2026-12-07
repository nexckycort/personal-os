package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/selfupdate"
)

// releaseServer publishes v0.2.0 (latest) and v0.1.0, each with a bare binary.
func releaseServer(t *testing.T) *selfupdate.Client {
	t.Helper()
	assets := map[string][]byte{}
	for _, v := range []string{"0.1.0", "0.2.0"} {
		bin := []byte("\x7fELF pc " + v)
		sum := sha256.Sum256(bin)
		name := "pc_" + v + "_linux_amd64"
		assets["v"+v+"/"+name] = bin
		assets["v"+v+"/checksums.txt"] = []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"tag_name":"v0.2.0"}`))
	})
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		if b, ok := assets[strings.TrimPrefix(r.URL.Path, "/dl/")]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &selfupdate.Client{API: srv.URL + "/api", Download: srv.URL + "/dl", HTTP: srv.Client(), UserAgent: "pc/test", OS: "linux", Arch: "amd64"}
}

func TestPlanUpgrade(t *testing.T) {
	gh := releaseServer(t)
	ctx := context.Background()
	cases := []struct {
		name, current, want string
		check, force        bool
		wantErr             string
		wantBin             string // "" means nothing to install
		available           bool
	}{
		{name: "older release upgrades", current: "0.1.0", wantBin: "0.2.0", available: true},
		{name: "up to date", current: "0.2.0"},
		{name: "newer than latest", current: "0.3.0"},
		{name: "check only", current: "0.1.0", check: true, available: true},
		{name: "dev build refused", current: "v0.2.0-3-gabc1234", wantErr: "development build", available: true},
		{name: "unversioned dev build refused", current: "dev", wantErr: "development build", available: true},
		{name: "dev build forced", current: "dev", force: true, wantBin: "0.2.0", available: true},
		{name: "downgrade refused", current: "0.2.0", want: "v0.1.0", wantErr: "older than"},
		{name: "downgrade forced", current: "0.2.0", want: "v0.1.0", force: true, wantBin: "0.1.0"},
		{name: "reinstall forced", current: "0.2.0", force: true, wantBin: "0.2.0"},
		{name: "missing release", current: "0.1.0", want: "v9.9.9", wantErr: "not found", available: true},
		{name: "bad version flag", current: "0.1.0", want: "latest", wantErr: "v1.2.3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, bin, err := planUpgrade(ctx, gh, tc.current, tc.want, tc.check, tc.force)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimPrefix(string(bin), "\x7fELF pc "); got != tc.wantBin {
				t.Fatalf("installs %q, want %q", got, tc.wantBin)
			}
			if res.UpdateAvailable != tc.available {
				t.Fatalf("update_available = %v, want %v", res.UpdateAvailable, tc.available)
			}
			if bin != nil && len(res.SHA256) != 64 {
				t.Fatalf("sha256 = %q", res.SHA256)
			}
		})
	}
}
