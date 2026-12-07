package dashboard

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func selfSigned(t *testing.T, dir string) (string, string) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	cp, kp := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	return cp, kp
}

// TestRemotePairingOverTLS exercises remote mode end to end: HTTPS listener,
// pairing page, single-use code, Secure __Host- cookie, remote session.
func TestRemotePairingOverTLS(t *testing.T) {
	dir, _ := os.MkdirTemp("/tmp", "pcrem")
	defer os.RemoveAll(dir)
	cert, key := selfSigned(t, dir)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	s, err := New(Options{Host: "127.0.0.1", Port: port, Remote: true, TLSCert: cert, TLSKey: key,
		DaemonSocket: filepath.Join(dir, "none.sock"), ControlSocket: filepath.Join(dir, "ctl.sock"),
		DevicesFile: filepath.Join(dir, "devices.json"), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() { cancel(); <-done }()
	base := "https://127.0.0.1:" + strconv.Itoa(port)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var resp *http.Response
	for i := 0; i < 50; i++ {
		if resp, err = c.Get(base + "/pair"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("pair page: %v", err)
	}
	if resp.Header.Get("Strict-Transport-Security") == "" {
		t.Error("HSTS missing")
	}

	// Pairing code obtained through the private control socket.
	ctl := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "ctl.sock"))
	}}}
	r, err := ctl.Post("http://x/pairing-code", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var pc PairingCode
	json.NewDecoder(r.Body).Decode(&pc)
	post := func(code string) *http.Response {
		req, _ := http.NewRequest("POST", base+"/pair", strings.NewReader(url.Values{"code": {code}, "name": {"phone"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", base)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if r := post(pc.Code); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("pair: %d", r.StatusCode)
	} else {
		ck := r.Cookies()
		if len(ck) != 1 || ck[0].Name != "__Host-pc_session" || !ck[0].Secure || !ck[0].HttpOnly {
			t.Fatalf("bad cookie %+v", ck)
		}
	}
	if r := post(pc.Code); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("pairing code reused: %d", r.StatusCode)
	}
	r, _ = c.Get(base + "/api/session")
	var si SessionInfo
	json.NewDecoder(r.Body).Decode(&si)
	if si.Kind != "remote" || si.DeviceID == "" {
		t.Fatalf("session %+v", si)
	}
	// The daemon is down: errors are structured, not leaked.
	r, _ = c.Get(base + "/api/health")
	if r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("health without daemon: %d", r.StatusCode)
	}
}
