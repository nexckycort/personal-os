package telemetry

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/capabilities/system"
	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/platform/linux"
)

func TestHistoryStoreQueryPrune(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	temp := 55.0
	for i := range 10 {
		m := system.Metrics{Time: now.Add(-time.Duration(i) * time.Minute)}
		m.CPU.UsagePercent = float64(i)
		m.Memory.Used = 100
		m.Network = []system.NetIO{{RxBps: 1, TxBps: 2}, {RxBps: 3}}
		m.Temperatures.CPUCelsius = &temp
		if err := Store(ctx, db.DB, m); err != nil {
			t.Fatal(err)
		}
	}
	old := system.Metrics{Time: now.Add(-30 * 24 * time.Hour)}
	Store(ctx, db.DB, old)
	pts, err := Query(ctx, db.DB, time.Hour, 5)
	if err != nil || len(pts) != 5 {
		t.Fatalf("downsample: %d %v", len(pts), err)
	}
	if pts[0].RxBps != 4 || pts[0].TxBps != 2 || *pts[0].CPUTemp != 55 || pts[0].BatteryPct != nil {
		t.Fatalf("%+v", pts[0])
	}
	if n, err := Prune(ctx, db.DB, 7*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("prune %d %v", n, err)
	}
	if (&HistoryInput{Since: "-1h"}).Validate() == nil || (&HistoryInput{Since: "7d"}).Validate() != nil {
		t.Fatal("since validation")
	}
}

func fixtureSampler(t *testing.T) *system.Sampler {
	root := t.TempDir()
	for rel, c := range map[string]string{
		"proc/stat":    "cpu  1 0 1 8 0 0 0 0\ncpu0 1 0 1 8 0 0 0 0\n",
		"proc/meminfo": "MemTotal: 1000 kB\nMemAvailable: 500 kB\n",
	} {
		os.MkdirAll(filepath.Join(root, filepath.Dir(rel)), 0o755)
		os.WriteFile(filepath.Join(root, rel), []byte(c), 0o644)
	}
	return &system.Sampler{R: system.Reader{FS: linux.FS{Proc: filepath.Join(root, "proc"), Sys: filepath.Join(root, "sys")}}}
}

func TestCollectorIdleWithoutSubscribers(t *testing.T) {
	bus := events.New()
	c := &Collector{Sampler: fixtureSampler(t), Bus: bus, Interval: 20 * time.Millisecond, Idle: 10 * time.Millisecond, Log: slog.New(slog.DiscardHandler)}
	if c.Active() {
		t.Fatal("must be idle without subscribers or history")
	}
	ctx := t.Context()
	go c.Run(ctx)
	sub := bus.Subscribe(4, EventMetrics)
	defer sub.Close()
	select {
	case ev := <-sub.C:
		if ev.Type != EventMetrics || len(ev.Data) == 0 {
			t.Fatalf("%+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no metrics event while subscribed")
	}
}
