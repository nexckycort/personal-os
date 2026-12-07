// Package telemetry samples system metrics periodically, publishes them on
// the event bus ("system.metrics.updated") and optionally keeps a bounded
// local history in SQLite.
//
// The collector is idle when nobody listens: it samples only while there are
// subscribers to system.metrics.updated or when telemetry.history is enabled.
// Nothing is ever sent off the machine.
package telemetry

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/capabilities/system"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// EventMetrics is the event type published on each sample.
const EventMetrics = "system.metrics.updated"

// Collector samples metrics.
type Collector struct {
	Sampler   *system.Sampler
	Bus       *events.Bus
	DB        *sql.DB // nil disables history
	Interval  time.Duration
	History   bool
	Retention time.Duration
	Log       *slog.Logger
	// Idle is how often to re-check for subscribers when idle.
	Idle time.Duration
}

// Active reports whether a sample should be taken now.
func (c *Collector) Active() bool {
	return (c.History && c.DB != nil) || c.Bus.Subscribers(EventMetrics) > 0
}

// Run samples until ctx is cancelled.
func (c *Collector) Run(ctx context.Context) {
	idle := c.Idle
	if idle <= 0 {
		idle = time.Second
	}
	lastPrune := time.Time{}
	wasActive := false
	for {
		wait := idle
		if c.Active() {
			wait = c.Interval
			m, err := c.Sampler.Sample(250*time.Millisecond, 3*c.Interval)
			if err != nil {
				c.Log.Warn("telemetry sample failed", "err", err)
			} else {
				c.Bus.Publish(EventMetrics, m)
				if c.History && c.DB != nil {
					if err := Store(ctx, c.DB, m); err != nil {
						c.Log.Warn("telemetry store failed", "err", err)
					}
					if time.Since(lastPrune) > time.Hour {
						if _, err := Prune(ctx, c.DB, c.Retention); err != nil {
							c.Log.Warn("telemetry prune failed", "err", err)
						}
						lastPrune = time.Now()
					}
				}
			}
			wasActive = true
		} else if wasActive {
			c.Sampler.Reset() // avoid rates spanning an idle gap
			wasActive = false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func sumNet(m system.Metrics) (rx, tx float64) {
	for _, n := range m.Network {
		rx += n.RxBps
		tx += n.TxBps
	}
	return
}

func sumDisk(m system.Metrics) (r, w float64) {
	for _, d := range m.Disks {
		r += d.ReadBps
		w += d.WriteBps
	}
	return
}

// Store inserts one history sample.
func Store(ctx context.Context, db *sql.DB, m system.Metrics) error {
	rx, tx := sumNet(m)
	rd, wr := sumDisk(m)
	_, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO telemetry_samples(time,cpu,mem_used,mem_total,swap_used,rx_bps,tx_bps,read_bps,write_bps,cpu_temp,battery) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		m.Time.UnixMilli(), m.CPU.UsagePercent, m.Memory.Used, m.Memory.Total, m.Memory.SwapUsed, rx, tx, rd, wr, m.Temperatures.CPUCelsius, m.Battery.Percent)
	return err
}

// Prune deletes samples older than retention.
func Prune(ctx context.Context, db *sql.DB, retention time.Duration) (int64, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM telemetry_samples WHERE time < ?`, time.Now().Add(-retention).UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Point is one history sample.
type Point struct {
	Time       time.Time `json:"time"`
	CPU        float64   `json:"cpu_percent"`
	MemUsed    uint64    `json:"mem_used_bytes"`
	MemTotal   uint64    `json:"mem_total_bytes"`
	SwapUsed   uint64    `json:"swap_used_bytes"`
	RxBps      float64   `json:"rx_bytes_per_sec"`
	TxBps      float64   `json:"tx_bytes_per_sec"`
	ReadBps    float64   `json:"read_bytes_per_sec"`
	WriteBps   float64   `json:"write_bytes_per_sec"`
	CPUTemp    *float64  `json:"cpu_celsius,omitempty"`
	BatteryPct *float64  `json:"battery_percent,omitempty"`
}

// HistoryInput configures system.metrics.history.
type HistoryInput struct {
	Since  string `json:"since,omitempty" jsonschema:"duration back from now, e.g. 15m, 1h, 7d (default 1h)"`
	Points int    `json:"points,omitempty" jsonschema:"maximum points returned (default 300, max 5000); older samples are downsampled"`
}

// Validate implements actions.Validator.
func (h *HistoryInput) Validate() error {
	if h.Points < 0 || h.Points > 5000 {
		return errors.New("points must be between 0 and 5000")
	}
	if h.Since != "" {
		if _, err := parseSince(h.Since); err != nil {
			return err
		}
	}
	return nil
}

func parseSince(s string) (time.Duration, error) {
	if n := len(s); n > 1 && s[n-1] == 'd' {
		d, err := time.ParseDuration(s[:n-1] + "h")
		return d * 24, err
	}
	d, err := time.ParseDuration(s)
	if err == nil && d <= 0 {
		err = errors.New("since must be positive")
	}
	return d, err
}

// History is the output of system.metrics.history.
type History struct {
	Enabled bool    `json:"enabled"`
	Points  []Point `json:"points"`
}

// Query returns downsampled history.
func Query(ctx context.Context, db *sql.DB, since time.Duration, maxPoints int) ([]Point, error) {
	from := time.Now().Add(-since).UnixMilli()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM telemetry_samples WHERE time >= ?`, from).Scan(&n); err != nil {
		return nil, err
	}
	step := 1
	if n > maxPoints {
		step = (n + maxPoints - 1) / maxPoints
	}
	rows, err := db.QueryContext(ctx, `SELECT time,cpu,mem_used,mem_total,swap_used,rx_bps,tx_bps,read_bps,write_bps,cpu_temp,battery FROM telemetry_samples WHERE time >= ? ORDER BY time`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Point{}
	i := 0
	for rows.Next() {
		var p Point
		var ms int64
		var temp, bat sql.NullFloat64
		if err := rows.Scan(&ms, &p.CPU, &p.MemUsed, &p.MemTotal, &p.SwapUsed, &p.RxBps, &p.TxBps, &p.ReadBps, &p.WriteBps, &temp, &bat); err != nil {
			return nil, err
		}
		if i%step == 0 {
			p.Time = time.UnixMilli(ms).UTC()
			if temp.Valid {
				p.CPUTemp = &temp.Float64
			}
			if bat.Valid {
				p.BatteryPct = &bat.Float64
			}
			out = append(out, p)
		}
		i++
	}
	return out, rows.Err()
}

// Register adds system.metrics.history and starts the collector on the
// daemon lifetime context (d.BaseCtx).
func Register(reg *actions.Registry, d capabilities.Deps) {
	var db *sql.DB
	if d.DB != nil {
		db = d.DB.DB
	}
	cfg := d.Config.Telemetry
	def := actions.Definition{
		ID: "system.metrics.history", Name: "Metrics history", Category: "system", Capability: "system",
		Description: "Locally stored telemetry history (requires telemetry.history = true in config.toml)",
		Risk:        protocol.RiskRead, Permissions: []string{"system.read"}, Idempotent: true, Timeout: 10 * time.Second,
	}
	actions.Register(reg, def, func(ctx context.Context, in HistoryInput, _ *actions.Exec) (History, error) {
		out := History{Enabled: cfg.History && db != nil, Points: []Point{}}
		if db == nil {
			return out, nil
		}
		since := time.Hour
		if in.Since != "" {
			since, _ = parseSince(in.Since)
		}
		pts := in.Points
		if pts == 0 {
			pts = 300
		}
		p, err := Query(ctx, db, since, pts)
		if err != nil {
			return out, err
		}
		out.Points = p
		return out, nil
	})
	if !cfg.Enabled || d.BaseCtx == nil || d.Bus == nil {
		return
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	c := &Collector{
		Sampler: &system.Sampler{R: system.Reader{FS: d.FS, Env: d.Env}}, Bus: d.Bus, DB: db,
		Interval: cfg.Interval.Duration, History: cfg.History, Retention: cfg.Retention.Duration, Log: log,
	}
	go c.Run(d.BaseCtx)
}
