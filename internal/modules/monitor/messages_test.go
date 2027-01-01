package monitor_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/monitor"
)

func TestQueueHealthLocalizesCountsAndWaitBoundaries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := panelweb.WithNoticeLocaleContext(t.Context(), "ru-RU")
		zero, one, three := new(int64(0)), new(int64(1)), new(int64(3))
		for _, tc := range []struct {
			ready, active *int64
			age           time.Duration
			status        monitor.HealthStatus
			summary       string
		}{
			{nil, nil, 0, monitor.HealthSkipped, "Источник не вернул метрики очереди"},
			{zero, one, time.Hour, monitor.HealthOK, "В очереди — 0, в работе — 1"},
			{one, nil, 0, monitor.HealthOK, "В очереди — 1, число задач в работе неизвестно"},
			{nil, one, 0, monitor.HealthOK, "Размер очереди неизвестен, в работе — 1"},
			{nil, nil, 2*time.Minute - 1, monitor.HealthOK, "Задержка в норме, количество задач неизвестно"},
			{nil, nil, 2 * time.Minute, monitor.HealthWarning, "Самая старая задача ждёт 2 мин"},
			{three, one, 10*time.Minute - 1, monitor.HealthWarning, "В очереди — 3, самая старая задача ждёт 10 мин"},
			{three, one, 10 * time.Minute, monitor.HealthFailed, "В очереди — 3, самая старая задача ждёт 10 мин"},
			{nil, nil, 3723 * time.Second, monitor.HealthFailed, "Самая старая задача ждёт 1 ч 2 мин 3 с"},
		} {
			snap := monitor.QueueSnapshot{Ready: tc.ready, Active: tc.active}
			if tc.age > 0 {
				snap.OldestEligibleAt = time.Now().Add(-tc.age)
			}
			src := monitor.QueueHealthSource(monitor.QueueHealthConfig{Snapshots: []monitor.QueueSnapshotSource{{
				Backend: "Host", Title: "Outbox",
				Read: func(context.Context) (monitor.QueueSnapshot, error) { return snap, nil },
			}}})
			got, err := src.Read(ctx)
			if err != nil || len(got) != 1 || got[0].Status != tc.status || got[0].Summary != tc.summary {
				t.Fatalf("age %v: got %+v, %v, want %s/%q", tc.age, got, err, tc.status, tc.summary)
			}
		}
	})
}

func TestQueueHealthLocalizesUnavailableMetrics(t *testing.T) {
	t.Parallel()
	ctx := panelweb.WithNoticeLocaleContext(t.Context(), "ru")
	src := monitor.QueueHealthSource(monitor.QueueHealthConfig{
		Targets: []monitor.QueueTarget{{Title: "Default"}},
		Snapshots: []monitor.QueueSnapshotSource{
			{Backend: "Host", Title: "Missing"},
			{Backend: "Host", Title: "Down", Read: func(context.Context) (monitor.QueueSnapshot, error) {
				return monitor.QueueSnapshot{}, errors.New("private details")
			}},
			{Backend: "Host", Title: "Slow", Read: func(context.Context) (monitor.QueueSnapshot, error) {
				return monitor.QueueSnapshot{}, context.DeadlineExceeded
			}},
		},
	})
	got, err := src.Read(ctx)
	want := []string{
		"Сервис очередей недоступен", "Чтение метрик очереди не настроено",
		"Метрики очереди недоступны", "Время проверки истекло",
	}
	if err != nil || len(got) != len(want) {
		t.Fatalf("checks: %+v, %v", got, err)
	}
	for i, result := range got {
		if result.Status != monitor.HealthFailed || result.Summary != want[i] {
			t.Errorf("check %d = %+v, want failure %q", i, result, want[i])
		}
	}
}

func TestExpiredHealthWidgetOmitsUnverifiedSource(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(panelweb.WithNoticeLocaleContext(t.Context(), "ru"))
	defer cancel()
	read := func(context.Context) ([]monitor.HealthCheckResult, error) {
		t.Fatal("read after deadline")
		return nil, nil
	}
	health := monitor.Health(monitor.HealthConfig{Sources: []monitor.HealthSource{
		{ID: "first", Read: func(context.Context) ([]monitor.HealthCheckResult, error) {
			cancel()
			return []monitor.HealthCheckResult{{Summary: "stale"}}, nil
		}},
		{ID: "hidden", Authorize: func(context.Context) error { return nil }, Read: read},
		{ID: "last", Read: read},
	}})
	r := monitorRequest(ctx, monitorAccess{}, http.MethodGet, "/admin")
	got, err := health.Widgets[0].Load(r)
	if err != nil || len(got.Items) != 2 || got.Items[0].Label != "first" || got.Items[1].Label != "last" {
		t.Fatalf("widget items after cancellation: %+v, %v", got.Items, err)
	}
	for _, item := range got.Items {
		if item.Detail != "Время проверки истекло" || item.Value != 0 {
			t.Fatalf("timed out widget detail: %+v", item)
		}
	}
}
