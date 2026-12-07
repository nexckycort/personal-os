// Package selfupdate downloads pc release binaries from GitHub Releases and
// verifies them against the release's checksums.txt.
//
// It only fetches and verifies; replacing the binary on disk and restarting
// services is done by internal/install. Assets are the ones GoReleaser
// publishes for every v* tag (see .goreleaser.yml):
//
//	pc_<version>_linux_<arch>   bare binary
//	checksums.txt               "<sha256>  <asset>" lines
package selfupdate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// Repo is the GitHub repository releases are published to.
const Repo = "nexckycort/personal-os"

const (
	maxBinaryBytes   = 256 << 20
	maxMetadataBytes = 1 << 20
)

// Client talks to GitHub Releases. The zero value is not usable; use New.
type Client struct {
	// API is the repository's REST API base (https://api.github.com/repos/<repo>).
	API string
	// Download is the release download base (https://github.com/<repo>/releases/download).
	Download  string
	HTTP      *http.Client
	UserAgent string
	OS, Arch  string
}

// New returns a client for the public GitHub repository and this platform.
func New(userAgent string) *Client {
	return &Client{
		API:       "https://api.github.com/repos/" + Repo,
		Download:  "https://github.com/" + Repo + "/releases/download",
		HTTP:      &http.Client{Timeout: 5 * time.Minute},
		UserAgent: userAgent,
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

// Latest returns the newest stable release (GitHub excludes drafts and
// pre-releases from /releases/latest).
func (c *Client) Latest(ctx context.Context) (Version, error) {
	body, err := c.get(ctx, c.API+"/releases/latest", "application/vnd.github+json", maxMetadataBytes)
	if err != nil {
		return Version{}, fmt.Errorf("latest release: %w", err)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return Version{}, fmt.Errorf("latest release: %w", err)
	}
	v, ok := ParseVersion(rel.TagName)
	if !ok {
		return Version{}, fmt.Errorf("latest release: unexpected tag %q", rel.TagName)
	}
	return v, nil
}

// AssetName is the bare-binary asset for v on this client's platform.
func (c *Client) AssetName(v Version) string {
	return fmt.Sprintf("pc_%s_%s_%s", v, c.OS, c.Arch)
}

// Fetch downloads the binary for v and verifies its SHA-256 against the
// release's checksums.txt. It returns the verified binary and its digest.
func (c *Client) Fetch(ctx context.Context, v Version) (bin []byte, sum string, err error) {
	base := c.Download + "/v" + v.String() + "/"
	asset := c.AssetName(v)
	sums, err := c.get(ctx, base+"checksums.txt", "", maxMetadataBytes)
	if err != nil {
		return nil, "", fmt.Errorf("checksums.txt: %w", err)
	}
	want, err := findChecksum(sums, asset)
	if err != nil {
		return nil, "", err
	}
	bin, err = c.get(ctx, base+asset, "", maxBinaryBytes)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", asset, err)
	}
	got := sha256.Sum256(bin)
	if sum = hex.EncodeToString(got[:]); sum != want {
		return nil, "", fmt.Errorf("%s: checksum mismatch (got %s, want %s)", asset, sum, want)
	}
	if !bytes.HasPrefix(bin, []byte("\x7fELF")) {
		return nil, "", fmt.Errorf("%s: not an ELF executable", asset)
	}
	return bin, sum, nil
}

func findChecksum(sums []byte, asset string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == asset {
			if _, err := hex.DecodeString(f[0]); err != nil || len(f[0]) != 64 {
				return "", fmt.Errorf("checksums.txt: invalid digest for %s", asset)
			}
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("release has no %s asset (no build for this platform?)", asset)
}

// ErrNotFound is returned when the release or asset does not exist.
var ErrNotFound = errors.New("not found")

func (c *Client) get(ctx context.Context, url, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("GET %s: response larger than %d bytes", url, limit)
	}
	return b, nil
}
