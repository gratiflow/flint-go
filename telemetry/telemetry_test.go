package telemetry_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/event"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/telemetry"
)

func TestOffPreservesHost(t *testing.T) {
	options := laravel.Options{Middleware: func(*laravel.Middleware, *config.Config) {}}
	pointer := reflect.ValueOf(options.Middleware).Pointer()
	m := telemetry.New(telemetry.Config{Imports: true})
	m.Install(&options)
	if options.Listeners != nil || options.Register != nil || reflect.ValueOf(options.Middleware).Pointer() != pointer ||
		!reflect.DeepEqual(m.Snapshot(), telemetry.Snapshot{}) {
		t.Fatal("a disabled monitor installed a wrapper or collected data")
	}
	obs := m.Imports()
	if allocs := testing.AllocsPerRun(100, func() {
		obs.Read().Finish(obs.Validate().Finish(0))
		obs.Write().Finish(0)
	}); allocs != 0 {
		t.Fatal(allocs)
	}
}

func TestHTTPQueueAndSelectedPool(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	var hostMiddleware, hostEvents int
	file := "sqlite:" + filepath.Join(t.TempDir(), "report.sqlite")
	options := laravel.Options{
		Drivers: []db.Driver{sqlite.Driver},
		Configure: func(cfg *config.Config, _ *config.Env) {
			cfg.Database.Connections = map[string]config.Connection{"report": {URL: file, MaxConnections: 1}}
		},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Global.Prepend(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
				hostMiddleware++
				return next(r)
			}))
		},
		Listeners: []laravel.Listener{laravel.Listen(func(context.Context, queue.JobProcessed) error { hostEvents++; return nil })},
		Routes: laravel.Routes{Web: func(router *routing.Router, _ *config.Config) {
			router.Get("/private-123", func(*web.Request) *web.Response {
				return web.Text("ok").Then(func(*web.Request, *web.Response) error {
					time.Sleep(time.Millisecond)
					return nil
				})
			})
		}},
	}
	m := telemetry.New(telemetry.Config{
		Mode: telemetry.Basic, Connection: "report", Imports: true,
		L2: func() telemetry.CacheStats { panic("basic cache read") },
	})
	m.Install(&options)
	client := laraveltest.New(t, options)
	client.Get("/private-123?filter=private-data").AssertStatus(http.StatusOK)
	ctx := client.Context()
	pool := db.From(db.Connection(ctx, "report")).Pool()
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := pool.Conn(deadline); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pool wait: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	job := queue.JobInfo{Name: "private-job", Queue: "private-queue"}
	for _, ev := range []any{
		queue.JobProcessed{Job: job, Outcome: queue.Retrying, Duration: time.Second},
		queue.JobFailed{Job: job, Err: errors.New("private-failure")},
		queue.JobProcessed{Job: job, Outcome: queue.Failed, Duration: 2 * time.Second},
	} {
		if err := event.Dispatch(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	s := m.Snapshot()
	if hostMiddleware != 1 || hostEvents != 2 || s.HTTP["2xx"].Count != 1 || s.HTTP["2xx"].Duration < time.Millisecond ||
		s.Jobs["failed"].Count != 1 || s.Jobs["retrying"].Count != 1 ||
		s.Jobs["failed"].Duration != 2*time.Second || s.Imports != nil {
		t.Fatalf("host calls %d and %d, stats %+v", hostMiddleware, hostEvents, s)
	}
	if s.Pool == nil || s.Pool.WaitCount != 1 || s.Pool.WaitDuration <= 0 || s.Pool.MaxOpenConnections != 1 {
		t.Fatalf("pool: %+v", s.Pool)
	}
	body := export(t, m)
	if strings.Contains(body, "private") || strings.Contains(body, "report") || strings.Contains(body, "import") ||
		!strings.Contains(body, `flint_queue_attempts_total{process="worker",outcome="failed"} 1`) {
		t.Fatal(body)
	}
}

func TestMonitorSeparatesQueueJobsFromRuntimeEvents(t *testing.T) {
	t.Parallel()
	m := telemetry.New(telemetry.Config{Mode: telemetry.Basic})
	ctx := t.Context()

	// Non-queue runtime events must never inflate Snapshot.Jobs.
	m.Observe(ctx, telemetry.Event{Kind: "embedded_recovery", Name: "workflows", Outcome: "ok", Duration: 10 * time.Millisecond})
	m.Observe(ctx, telemetry.Event{Kind: "mail_outbox", Name: "maintain", Outcome: "ok", Duration: 20 * time.Millisecond})
	m.Observe(ctx, telemetry.Event{Kind: "runtime", Name: "server", Outcome: "ok", Duration: 30 * time.Millisecond})
	m.Observe(ctx, telemetry.Event{Kind: "embedded_worker", Name: "database", Outcome: "ok", Duration: 5 * time.Millisecond})
	m.Observe(ctx, telemetry.Event{
		Kind: "embedded_worker_reserve", Name: "database", Outcome: "error", Duration: 2 * time.Millisecond,
	})

	s := m.Snapshot()
	if s.Jobs["succeeded"].Count != 0 || s.Jobs["failed"].Count != 0 || s.Jobs["retrying"].Count != 0 {
		t.Fatalf("runtime observations polluted queue job counters: %+v", s.Jobs)
	}
	if s.Runtime["embedded_recovery"]["ok"].Count != 1 ||
		s.Runtime["mail_outbox"]["ok"].Count != 1 ||
		s.Runtime["runtime"]["ok"].Count != 1 ||
		s.Runtime["embedded_worker_reserve"]["failed"].Count != 1 {
		t.Fatalf("unexpected runtime counters: %+v", s.Runtime)
	}
	body := export(t, m)
	if !strings.Contains(body, `flint_queue_attempts_total{process="worker",outcome="succeeded"} 0`) {
		t.Fatalf("expected zero queue attempts in Prometheus export:\n%s", body)
	}
	if !strings.Contains(body, `flint_runtime_events_total{process="worker",kind="embedded_recovery",outcome="ok"} 1`) ||
		!strings.Contains(body, `flint_runtime_events_total{process="worker",kind="mail_outbox",outcome="ok"} 1`) ||
		!strings.Contains(body, `flint_runtime_events_total{process="worker",kind="runtime",outcome="ok"} 1`) ||
		!strings.Contains(body, `flint_runtime_events_total{process="worker",kind="embedded_worker_reserve",outcome="failed"} 1`) {
		t.Fatalf("missing runtime event metrics in Prometheus export:\n%s", body)
	}
}

func TestNativeCacheCounters(t *testing.T) {
	calls := 0
	m := telemetry.New(telemetry.Config{Mode: telemetry.Extended, L2: func() telemetry.CacheStats {
		calls++
		return telemetry.CacheStats{Hits: 34, Misses: 9, Evictions: 2}
	}})
	body := export(t, m)
	if calls != 1 || !strings.Contains(body, `flint_cache_hits_total{process="worker",cache="l2"} 34`) ||
		strings.Contains(body, "arc") || strings.Contains(body, "flint_db_") {
		t.Fatal(body)
	}
}

func export(t *testing.T, m *telemetry.Monitor) string {
	t.Helper()
	var output strings.Builder
	if err := telemetry.WritePrometheus(&output, m, true); err != nil {
		t.Fatal(err)
	}
	return output.String()
}
