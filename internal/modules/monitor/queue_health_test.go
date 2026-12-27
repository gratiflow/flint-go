package monitor_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/inertia"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/modules/monitor"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/rbac"
)

type allowAllDecision struct{}

func (allowAllDecision) Check(context.Context, string, ...rbac.ScopeRef) error { return nil }
func (allowAllDecision) Grants(context.Context, string) ([]rbac.ScopeRef, error) {
	return []rbac.ScopeRef{{}}, nil
}
func (allowAllDecision) AllowsMutation() bool { return true }

func TestQueueHealthSourceClassifiesLagAndFailures(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	var readyZero int64
	var readyThree int64 = 3
	var activeOne int64 = 1

	src := monitor.QueueHealthSource(monitor.QueueHealthConfig{
		ID:      "outbox-health",
		Title:   "Outbox queues",
		WarnLag: 2 * time.Minute,
		FailLag: 10 * time.Minute,
		Snapshots: []monitor.QueueSnapshotSource{
			{
				Backend: "Outbox",
				Title:   "Healthy",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{Ready: &readyZero, Active: &activeOne}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "WarningLag",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{
						Ready:            &readyThree,
						Active:           &activeOne,
						OldestEligibleAt: now.Add(-5 * time.Minute),
					}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "StalledWorker",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{
						Ready:            &readyThree,
						Active:           &readyZero,
						OldestEligibleAt: now.Add(-12 * time.Minute),
					}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "Broken",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{}, errors.New("db down")
				},
			},
		},
	})

	results, err := src.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 4 {
		t.Fatalf("expected 4 health results, got %d", len(results))
	}
	want := []monitor.HealthStatus{monitor.HealthOK, monitor.HealthWarning, monitor.HealthFailed, monitor.HealthFailed}
	for i, w := range want {
		if results[i].Status != w {
			t.Errorf("result[%d] (%s): status=%q, want %q (summary=%q)", i, results[i].Label, results[i].Status, w, results[i].Summary)
		}
	}
	if !strings.Contains(results[2].Summary, "3 pending; oldest job waiting") {
		t.Fatalf("unexpected stalled summary: %q", results[2].Summary)
	}
}

func TestExternalQueueAttemptHistoryAndAuditFailureHandling(t *testing.T) {
	t.Parallel()

	var retries atomic.Int32
	var auditCalls atomic.Int32
	failedAt := time.Date(2026, 12, 27, 8, 15, 0, 0, time.UTC)

	mod := monitor.QueueModule(monitor.QueueMonitorOptions{
		Adapters: []monitor.ExternalQueueAdapter{{
			ID:      "outbox",
			Backend: "Postgres Outbox",
			Title:   "Lesson Outbox",
			Summary: func(context.Context) (monitor.QueueSnapshot, error) {
				var ready int64 = 1
				return monitor.QueueSnapshot{Ready: &ready}, nil
			},
			Jobs: func(context.Context, int) ([]monitor.ExternalQueueJob, error) {
				return []monitor.ExternalQueueJob{{
					ID:        "job-42",
					Task:      "recordings.transcode",
					Status:    "failed",
					Attempts:  2,
					LastError: "upstream 503",
					Retryable: true,
					History: []monitor.ExternalQueueAttempt{
						{Attempt: 1, FailedAt: failedAt.Add(-time.Minute), Error: "timeout"},
						{Attempt: 2, FailedAt: failedAt, Error: "upstream 503"},
					},
				}}, nil
			},
			Retry: func(_ context.Context, id string) error {
				if id != "job-42" {
					return errors.New("unexpected id")
				}
				retries.Add(1)
				return nil
			},
			Audit: func(context.Context, panel.Principal, string) error {
				auditCalls.Add(1)
				return errors.New("audit sink temporarily offline")
			},
		}},
	}, func(_, text string) string { return text })

	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver},
		Routes: laravel.Routes{
			Web: func(r *routing.Router, _ *config.Config) {
				r = r.Middleware(
					inertia.Middleware{},
					web.MiddlewareFunc(func(req *web.Request, next web.Next) *web.Response {
						ctx := panel.WithPrincipal(req.Context(), panel.Principal{Namespace: "staff", Subject: "1"})
						ctx = accesscheck.Bind(ctx, allowAllDecision{})
						return next(req.WithContext(ctx))
					}),
				)
				for _, route := range mod.Routes {
					switch route.Method {
					case http.MethodGet:
						r.Get("/admin"+route.Path, route.Handler)
					case http.MethodPost:
						r.Post("/admin"+route.Path, route.Handler)
					}
				}
			},
		},
	})

	// External jobs page serializes cell.history for attempt inspection.
	client.WithHeader("X-Inertia", "true").
		Get("/admin/queues/external/outbox/jobs").
		AssertOK().
		AssertInertia("Flint/Monitor/QueueJobs").
		AssertProp("monitor.rows.0.5.text", "upstream 503").
		AssertProp("monitor.rows.0.5.history.0.attempt", 1).
		AssertProp("monitor.rows.0.5.history.0.error", "timeout").
		AssertProp("monitor.rows.0.5.history.1.attempt", 2).
		AssertProp("monitor.rows.0.5.history.1.error", "upstream 503")

	// Retry succeeds even if the optional host Audit callback fails (error is logged, not swallowed silently).
	client.WithHeader("Accept", "application/json").
		PostJSON("/admin/queues/external/outbox/jobs/job-42/retry", map[string]any{}).
		AssertStatus(http.StatusNoContent)

	if retries.Load() != 1 || auditCalls.Load() != 1 {
		t.Fatalf("expected 1 retry and 1 audit callback, got retries=%d audit=%d", retries.Load(), auditCalls.Load())
	}
}

func TestQueueHealthGuardsNilReaderAndMissingQueueContext(t *testing.T) {
	t.Parallel()
	src := monitor.QueueHealthSource(monitor.QueueHealthConfig{
		Targets: []monitor.QueueMonitorTarget{{Connection: "database", Queue: "  mail  ", Title: "Mail Queue"}},
		Snapshots: []monitor.QueueSnapshotSource{
			{Backend: "outbox", Title: "Broken", Read: nil},
		},
	})
	results, err := src.Read(t.Context())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Status != monitor.HealthFailed || results[0].Name != "database:mail" {
		t.Fatalf("expected failed normalized native target without queue ctx, got %+v", results[0])
	}
	if results[1].Status != monitor.HealthFailed || results[1].Name != "outbox:Broken" {
		t.Fatalf("expected failed status for nil snapshot reader, got %+v", results[1])
	}
}

func TestQueueHealthSourceDistinguishesUnknownFromZero(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	var zero int64
	var neg int64 = -1
	var activeTwo int64 = 2

	src := monitor.QueueHealthSource(monitor.QueueHealthConfig{
		ID:      "partial-snapshots",
		Title:   "Partial Snapshots",
		WarnLag: 2 * time.Minute,
		FailLag: 10 * time.Minute,
		Snapshots: []monitor.QueueSnapshotSource{
			{
				Backend: "Outbox",
				Title:   "EmptySnapshot",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "NegativeCounts",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{Ready: &neg, Active: &neg}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "ReadyOnly",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{Ready: &zero}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "ActiveOnly",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{Active: &activeTwo}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "LagOnlyHealthy",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{OldestEligibleAt: now.Add(-30 * time.Second)}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "LagOnlyWarn",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{OldestEligibleAt: now.Add(-5 * time.Minute)}, nil
				},
			},
			{
				Backend: "Outbox",
				Title:   "LagOnlyFail",
				Read: func(context.Context) (monitor.QueueSnapshot, error) {
					return monitor.QueueSnapshot{OldestEligibleAt: now.Add(-15 * time.Minute)}, nil
				},
			},
		},
	})

	results, err := src.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		status  monitor.HealthStatus
		snippet string
	}{
		{monitor.HealthSkipped, "no metrics"},
		{monitor.HealthSkipped, "no metrics"},
		{monitor.HealthOK, "0 pending, active unknown"},
		{monitor.HealthOK, "pending unknown, 2 active"},
		{monitor.HealthOK, "counts unknown"},
		{monitor.HealthWarning, "Oldest job waiting"},
		{monitor.HealthFailed, "Oldest job waiting"},
	}
	if len(results) != len(want) {
		t.Fatalf("got %d results, want %d", len(results), len(want))
	}
	for i, w := range want {
		if results[i].Status != w.status || !strings.Contains(results[i].Summary, w.snippet) {
			t.Errorf("result[%d] (%s): got status=%q summary=%q, want status=%q containing %q",
				i, results[i].Label, results[i].Status, results[i].Summary, w.status, w.snippet)
		}
	}
}
