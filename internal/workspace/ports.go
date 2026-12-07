package workspace

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/platform/linux"
)

// ListeningPorts returns TCP ports in LISTEN state from /proc/net/tcp{,6}.
func ListeningPorts(fs linux.FS) map[int]bool {
	out := map[int]bool{}
	for _, f := range []string{"net/tcp", "net/tcp6"} {
		b, err := fs.ReadProc(f)
		if err != nil {
			continue
		}
		for port := range parseProcNetTCP(b) {
			out[port] = true
		}
	}
	return out
}

func parseProcNetTCP(b []byte) map[int]bool {
	out := map[int]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Scan() // header
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || f[3] != "0A" { // 0A = TCP_LISTEN
			continue
		}
		_, portHex, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		if p, err := strconv.ParseUint(portHex, 16, 16); err == nil {
			out[int(p)] = true
		}
	}
	return out
}

// checkHealth performs one readiness probe.
func checkHealth(ctx context.Context, p Process) error {
	h := p.Health
	if h == nil {
		if p.Port == 0 {
			return nil
		}
		h = &HealthCheck{Type: "tcp", Port: p.Port}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	switch h.Type {
	case "http":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.URL, nil)
		if err != nil {
			return err
		}
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	default:
		port := h.Port
		if port == 0 {
			port = p.Port
		}
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			c, err = d.DialContext(ctx, "tcp", net.JoinHostPort("::1", strconv.Itoa(port)))
			if err != nil {
				return err
			}
		}
		c.Close()
		return nil
	}
}

func healthTimeout(p Process) time.Duration {
	if p.Health != nil && p.Health.Timeout != "" {
		if d, err := time.ParseDuration(p.Health.Timeout); err == nil {
			return d
		}
	}
	return 30 * time.Second
}

// HealthStatus is reported per process by workspace.status.
func healthStatus(ctx context.Context, p Process) string {
	if p.Health == nil && p.Port == 0 {
		return "n/a"
	}
	if err := checkHealth(ctx, p); err != nil {
		return "unhealthy: " + err.Error()
	}
	return "healthy"
}
