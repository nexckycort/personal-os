package containers

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/protocol"
)

type fakeEngine struct {
	mu    sync.Mutex
	calls []string
}

func frame(stream byte, s string) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return append(h, s...)
}

func (f *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/_ping":
		w.Write([]byte("OK"))
	case r.URL.Path == "/containers/json":
		json.NewEncoder(w).Encode([]map[string]any{
			{"Id": "abcdef0123456789", "Names": []string{"/api"}, "Image": "api:latest", "State": "running", "Status": "Up 2 hours", "Created": 1700000000,
				"Ports": []map[string]any{{"IP": "0.0.0.0", "PrivatePort": 80, "PublicPort": 8080, "Type": "tcp"}}},
			{"Id": "abc999", "Names": []string{"/db"}, "Image": "postgres", "State": "exited", "Status": "Exited (0)", "Created": 1700000000},
		})
	case strings.HasSuffix(r.URL.Path, "/json") && strings.HasPrefix(r.URL.Path, "/containers/"):
		json.NewEncoder(w).Encode(map[string]any{"Id": "abcdef0123456789", "Config": map[string]any{"Tty": false, "Env": []string{"PASSWORD=hunter2", "PATH=/bin"}}})
	case strings.HasSuffix(r.URL.Path, "/logs"):
		w.Write(frame(1, "2024-01-01T00:00:00.000000000Z hello\n"))
		w.Write(frame(2, "2024-01-01T00:00:01.000000000Z oops\n"))
	case strings.HasSuffix(r.URL.Path, "/stats"):
		w.Write([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":2000},"system_cpu_usage":20000,"online_cpus":4},"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":10000},"memory_stats":{"usage":1000,"limit":4000,"stats":{"inactive_file":200}},"networks":{"eth0":{"rx_bytes":5,"tx_bytes":7}},"pids_stats":{"current":3}}`))
	case strings.HasSuffix(r.URL.Path, "/start"):
		w.WriteHeader(http.StatusNotModified)
	case strings.HasSuffix(r.URL.Path, "/stop"):
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/images/json":
		w.Write([]byte(`[{"Id":"sha256:0123456789abcdef","RepoTags":["api:latest"],"Size":100,"Created":1}]`))
	default:
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message":"not found"}`))
	}
}

func startEngine(t *testing.T) (*fakeEngine, string) {
	dir, err := os.MkdirTemp("/tmp", "pcdk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeEngine{}
	srv := httptest.NewUnstartedServer(f)
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return f, sock
}

func run(t *testing.T, reg *actions.Registry, id, input string) (any, error) {
	a, ok := reg.Get(id)
	if !ok {
		t.Fatalf("no action %s", id)
	}
	if err := a.Validate(json.RawMessage(input)); err != nil {
		return nil, err
	}
	return a.Run(context.Background(), json.RawMessage(input), &actions.Exec{})
}

func TestActionsAgainstFakeEngine(t *testing.T) {
	f, sock := startEngine(t)
	reg := actions.NewRegistry()
	RegisterWith(reg, &Provider{Candidates: func() []Candidate { return []Candidate{{sock, "docker"}} }})

	out, err := run(t, reg, "containers.list", `{"all":true}`)
	if err != nil {
		t.Fatal(err)
	}
	l := out.(ListOutput)
	if len(l.Containers) != 2 || l.Containers[0].Name != "api" || l.Containers[0].ID != "abcdef012345" || l.Containers[0].Ports[0] != "0.0.0.0:8080->80/tcp" {
		t.Fatalf("%+v", l)
	}
	// Ambiguous prefix.
	if _, err := run(t, reg, "containers.inspect", `{"container":"abc"}`); protocol.AsError(err).Code != protocol.CodeAmbiguous {
		t.Fatalf("ambiguity: %v", err)
	}
	out, err = run(t, reg, "containers.inspect", `{"container":"api"}`)
	if err != nil {
		t.Fatal(err)
	}
	env := out.(map[string]any)["Config"].(map[string]any)["Env"].([]any)
	if env[0] != "PASSWORD=<redacted>" {
		t.Fatalf("env not redacted: %v", env)
	}
	out, err = run(t, reg, "containers.logs", `{"container":"api","tail":5}`)
	if err != nil {
		t.Fatal(err)
	}
	lg := out.(LogsOutput)
	if len(lg.Lines) != 2 || lg.Lines[1].Stream != "stderr" || lg.Lines[0].Text != "hello" {
		t.Fatalf("%+v", lg)
	}
	out, err = run(t, reg, "containers.stats", `{"container":"api"}`)
	if err != nil {
		t.Fatal(err)
	}
	st := out.(StatsOutput).Stats[0]
	if st.CPUPercent != 40 || st.MemoryUsage != 800 || st.NetRx != 5 || st.PIDs != 3 {
		t.Fatalf("%+v", st)
	}
	out, err = run(t, reg, "containers.start", `{"container":"api"}`)
	if err != nil || out.(LifecycleOutput).Changed {
		t.Fatalf("start %+v %v", out, err)
	}
	out, err = run(t, reg, "containers.stop", `{"container":"api","timeout":3}`)
	if err != nil || !out.(LifecycleOutput).Changed {
		t.Fatalf("stop %+v %v", out, err)
	}
	if _, err := run(t, reg, "containers.stop", `{"container":"../etc"}`); err == nil {
		t.Fatal("invalid ref accepted")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	found := false
	for _, c := range f.calls {
		if strings.HasPrefix(c, "POST /containers/abcdef012345/stop?t=3") {
			found = true
		}
	}
	if !found {
		t.Fatalf("calls: %v", f.calls)
	}
}

func TestUnavailable(t *testing.T) {
	p := &Provider{Candidates: func() []Candidate { return []Candidate{{"/nonexistent/x.sock", "docker"}} }}
	if av := p.Availability(context.Background()); av.Status != protocol.Unavailable {
		t.Fatalf("%+v", av)
	}
}
