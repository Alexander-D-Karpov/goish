// Package metrics keeps every Prometheus family in one place; labels are closed lists.
package metrics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"go.akarpov.ru/goish/internal/service"
)

var (
	Registry = prometheus.NewRegistry()
	factory  = promauto.With(Registry)
	seconds  = []float64{.002, .005, .01, .02, .03, .06, .08, .1, .15, .2, .4, 1, 2.5, 10}

	Requests = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_http_requests_total", Help: "Requests by route template."}, []string{"route", "method", "status_class"})
	Duration = factory.NewHistogramVec(prometheus.HistogramOpts{Name: "goish_http_request_duration_seconds", Help: "Server time of a request.", Buckets: seconds}, []string{"route", "method"})
	Queries  = factory.NewHistogram(prometheus.HistogramOpts{Name: "goish_db_query_duration_seconds", Help: "Time of one SQL statement.", Buckets: seconds})
	Errors   = factory.NewCounter(prometheus.CounterOpts{Name: "goish_db_errors_total", Help: "Failed SQL statements except expected conflicts."})
	Changes  = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_issue_changes_total", Help: "Commands by operation, source and result."}, []string{"operation", "source", "result"})
	Abuse    = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_abuse_actions_total", Help: "Anti-spam decisions."}, []string{"channel", "decision"})
	Streams  = factory.NewGauge(prometheus.GaugeOpts{Name: "goish_sse_connections", Help: "Open live update connections."})
	Calls    = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_mcp_calls_total", Help: "MCP tool calls."}, []string{"tool", "result"})
	Runs     = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_codex_runs_total", Help: "Finished Codex runs."}, []string{"kind", "result"})
	Phases   = factory.NewHistogramVec(prometheus.HistogramOpts{Name: "goish_codex_duration_seconds", Help: "Time of analysis phases.", Buckets: []float64{.1, .5, 1, 5, 10, 20, 40, 60, 90, 180, 600}}, []string{"phase"})
	Tokens   = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_codex_tokens_total", Help: "Tokens reported by Codex."}, []string{"kind"})
	Mail     = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_mail_messages_total", Help: "Letters in both directions."}, []string{"direction", "result"})
	Git      = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_git_deliveries_total", Help: "Webhook deliveries."}, []string{"provider", "result"})
	Push     = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_push_messages_total", Help: "Browser notifications."}, []string{"result"})
	Jobs     = factory.NewCounterVec(prometheus.CounterOpts{Name: "goish_jobs_total", Help: "Finished background jobs."}, []string{"kind", "result"})
)

func init() {
	Registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

func Class(status int) string { return strconv.Itoa(status/100) + "xx" }

// Watch connects service hooks to counters.
func Watch(s *service.Service) {
	s.Hooks.Changed = func(op, source, result string) { Changes.WithLabelValues(op, source, result).Inc() }
	s.Hooks.Abuse = func(channel, decision string) { Abuse.WithLabelValues(channel, decision).Inc() }
}

// Tracer times statements without recording their text.
type Tracer struct{}

type startKey struct{}

func (Tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, startKey{}, time.Now())
}

func (Tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if at, ok := ctx.Value(startKey{}).(time.Time); ok {
		Queries.Observe(time.Since(at).Seconds())
	}
	if d.Err != nil && !errors.Is(d.Err, pgx.ErrNoRows) && !errors.Is(d.Err, context.Canceled) {
		Errors.Inc()
	}
}

type state struct {
	pool *pgxpool.Pool
	svc  *service.Service
	dir  string

	pending, oldest, event, jobs, conns, wait, backup, connected, day *prometheus.Desc
}

// Gauges reads the database at scrape time; only one replica should be scraped for them.
func Gauges(svc *service.Service, dataDir string) {
	d := func(name, help string, labels ...string) *prometheus.Desc {
		return prometheus.NewDesc(name, help, labels, nil)
	}
	Registry.MustRegister(&state{pool: svc.Pool(), svc: svc, dir: dataDir,
		pending: d("goish_inbox_pending", "Reports without a decision."), oldest: d("goish_inbox_oldest_age_seconds", "Age of the oldest report without a decision."),
		event: d("goish_outbox_oldest_age_seconds", "Age of the oldest undelivered event."), jobs: d("goish_codex_jobs", "Issues by analysis state.", "state"),
		conns: d("goish_db_connections", "Pool connections.", "state"), wait: d("goish_db_wait_seconds_total", "Time spent waiting for a connection."),
		backup: d("goish_backup_last_success_timestamp_seconds", "Time of the last verified backup."), connected: d("goish_codex_connected", "1 when Codex is signed in and not paused."),
		day: d("goish_codex_budget_used_ratio", "Share of the daily token budget.")})
}

func (s *state) Describe(ch chan<- *prometheus.Desc) { prometheus.DescribeByCollect(s, ch) }

func (s *state) Collect(ch chan<- prometheus.Metric) {
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	st := s.pool.Stat()
	gauge(s.conns, float64(st.AcquiredConns()), "busy")
	gauge(s.conns, float64(st.IdleConns()), "idle")
	ch <- prometheus.MustNewConstMetric(s.wait, prometheus.CounterValue, st.AcquireDuration().Seconds())
	if b, err := os.ReadFile(filepath.Join(s.dir, "last-backup")); err == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err == nil {
			gauge(s.backup, float64(t.Unix()))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	g, err := s.svc.Queries().Gauges(ctx)
	if err != nil {
		return
	}
	gauge(s.pending, float64(g.Pending))
	gauge(s.oldest, g.OldestPending)
	gauge(s.event, g.OldestEvent)
	for name, v := range map[string]int64{"queued": g.Queued, "running": g.Running, "retry_wait": g.Retrying, "paused": g.Paused, "failed": g.Failed} {
		gauge(s.jobs, float64(v), name)
	}
	c, err := s.svc.CodexSettings(ctx)
	if err != nil {
		return
	}
	on := 0.0
	if c.Connected && !c.Paused {
		on = 1
	}
	gauge(s.connected, on)
	if u, err := s.svc.Queries().SpentToday(ctx, nil); err == nil && c.DailyTokens > 0 {
		gauge(s.day, float64(u.Tokens)/float64(c.DailyTokens))
	}
}
