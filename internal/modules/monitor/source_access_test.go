package monitor_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"go.laravel.com/inertia"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/monitor"
	"github.com/gratiflow/flint-go/resource"
)

type monitorAccess struct {
	allowAllDecision
	denied   string
	readOnly bool
}

func (d monitorAccess) AllowsMutation() bool { return !d.readOnly }
func (d monitorAccess) Check(_ context.Context, key string, _ ...rbac.ScopeRef) error {
	if key == d.denied {
		return rbac.ErrDenied
	}
	return nil
}

func monitorRequest(ctx context.Context, access monitorAccess, method, path string) *web.Request {
	ctx = panel.WithPrincipal(ctx, panel.Principal{Namespace: "staff", Subject: "operator"})
	ctx = accesscheck.Bind(ctx, access)
	r := web.NewRequest(httptest.NewRequestWithContext(ctx, method, path, nil)).WithContext(ctx)
	r.Header.Set("Accept", "application/json")
	r.SetPathValue("adapter", "outbox")
	r.SetPathValue("id", "job-1")
	return r
}

// Invoke the handlers directly to check the callback boundary independently
// of the route middleware and of which links the browser was shown.
func checkMonitorRoute(t *testing.T, mod panelweb.Module, access monitorAccess, route string, status int) {
	t.Helper()
	for _, entry := range mod.Routes {
		if entry.Path == route {
			r := monitorRequest(t.Context(), access, entry.Method, entry.Path)
			if got := entry.Handler(r).Status; got != status {
				t.Fatalf("%s %s: got %d, want %d", entry.Method, route, got, status)
			}
			return
		}
	}
	t.Fatalf("missing route %q", route)
}

func TestExternalQueueSourcePermissions(t *testing.T) {
	t.Parallel()
	const jobs = "/queues/external/{adapter}/jobs"
	const retry = jobs + "/{id}/retry"
	type calls struct{ summary, jobs, retry, audit int }
	for _, tc := range []struct {
		name   string
		denied monitor.QueueAction
		access monitorAccess
		want   calls
		status [3]int
	}{
		{"summary denied", monitor.QueueViewSummary, monitorAccess{}, calls{}, [3]int{200, 403, 403}},
		{"inspect denied", monitor.QueueInspectJobs, monitorAccess{}, calls{summary: 1}, [3]int{200, 403, 403}},
		{"retry denied", monitor.QueueRetryJob, monitorAccess{}, calls{summary: 1, jobs: 1}, [3]int{200, 200, 403}},
		{"global retry denied", "", monitorAccess{denied: monitor.QueuesRetry}, calls{summary: 1, jobs: 1}, [3]int{200, 200, 403}},
		{"preview", "", monitorAccess{readOnly: true}, calls{summary: 1, jobs: 1}, [3]int{200, 200, 403}},
		{"all allowed", "", monitorAccess{}, calls{1, 1, 1, 1}, [3]int{200, 200, 204}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got calls
			denied := tc.denied
			adapter := monitor.ExternalQueueAdapter{
				ID: "outbox", Title: "Outbox",
				Authorize: func(ctx context.Context, action monitor.QueueAction) error {
					if p, _ := panel.PrincipalFrom(ctx); p.Subject != "operator" {
						t.Fatal("source policy did not receive request principal")
					}
					if action == monitor.QueueRetryJob && (tc.access.readOnly || tc.access.denied == monitor.QueuesRetry) {
						t.Fatal("source policy reached before global retry permission")
					}
					if denied == action {
						return resource.ErrForbidden
					}
					return nil
				},
				Summary: func(context.Context) (monitor.QueueSnapshot, error) {
					got.summary++
					return monitor.QueueSnapshot{}, nil
				},
				Jobs: func(context.Context, int) ([]monitor.ExternalQueueJob, error) {
					got.jobs++
					return []monitor.ExternalQueueJob{{ID: "job-1", Retryable: true}}, nil
				},
				Retry: func(context.Context, string) error { got.retry++; return nil },
				Audit: func(context.Context, panel.Principal, string) error { got.audit++; return nil },
			}
			mod := monitor.Queues(monitor.QueueOptions{Adapters: []monitor.ExternalQueueAdapter{adapter}})
			for i, path := range []string{"/queues", jobs, retry} {
				checkMonitorRoute(t, mod, tc.access, path, tc.status[i])
			}
			// A previously visible job or action grants no rights on the next request.
			denied = monitor.QueueViewSummary
			checkMonitorRoute(t, mod, tc.access, jobs, http.StatusForbidden)
			checkMonitorRoute(t, mod, tc.access, retry, http.StatusForbidden)
			if got != tc.want {
				t.Fatalf("callbacks = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestQueuesEmptyWhenAllSourcesDenied(t *testing.T) {
	t.Parallel()
	var checks, reads int
	deny := func(context.Context, monitor.QueueAction) error {
		checks++
		return resource.ErrForbidden
	}
	read := func(context.Context) (monitor.QueueSnapshot, error) {
		reads++
		return monitor.QueueSnapshot{}, nil
	}
	mod := monitor.Queues(monitor.QueueOptions{
		Targets: []monitor.QueueTarget{{
			Title: "Native", Policy: &monitor.QueuePolicy{Authorize: deny},
		}},
		Snapshots: []monitor.QueueSnapshotSource{{
			Backend: "Host", Title: "Warehouse", Read: read,
			Authorize: func(context.Context) error {
				checks++
				return resource.ErrForbidden
			},
		}},
		Adapters: []monitor.ExternalQueueAdapter{{
			ID: "outbox", Title: "Outbox", Summary: read, Authorize: deny,
		}},
	})
	// The bare kernel has no queue manager, so even looking up the hidden native queue would fail.
	handler := mod.Routes[0].Handler.Through(inertia.Middleware{Version: func(*web.Request) string { return "" }})
	client := webtest.New(t, &web.Kernel{Handler: handler}).WithContext(func(ctx context.Context) context.Context {
		ctx = panel.WithPrincipal(ctx, panel.Principal{Namespace: "staff", Subject: "operator"})
		return accesscheck.Bind(ctx, monitorAccess{})
	})
	client.WithHeader("X-Inertia", "true").Get("/queues").AssertOK().
		AssertInertia("Flint/Monitor/Queues").
		AssertProp("monitor.empty", "No queues available.").
		AssertProp("monitor.rows", []any{}).
		AssertPropMissing("monitor.snapshots")
	if checks != 3 || reads != 0 {
		t.Fatalf("source checks = %d, reads = %d, want 3 checks and no reads", checks, reads)
	}
}

func TestSnapshotAccessFollowsPrincipalAndRevocation(t *testing.T) {
	t.Parallel()
	allowed := true
	var reads int
	source := monitor.QueueSnapshotSource{
		Backend: "Outbox", Title: "Warehouse",
		Authorize: func(ctx context.Context) error {
			p, ok := panel.PrincipalFrom(ctx)
			if !ok || !allowed || p.Namespace != panel.AdminNamespace {
				return resource.ErrForbidden
			}
			return nil
		},
		Read: func(context.Context) (monitor.QueueSnapshot, error) {
			reads++
			return monitor.QueueSnapshot{Ready: new(int64(41))}, nil
		},
	}
	snapshots := []monitor.QueueSnapshotSource{source}
	queues := monitor.Queues(monitor.QueueOptions{Snapshots: snapshots})
	health := monitor.Health(monitor.HealthConfig{Sources: []monitor.HealthSource{
		monitor.QueueHealthSource(monitor.QueueHealthConfig{Snapshots: snapshots}),
	}})
	office := monitorRequest(t.Context(), monitorAccess{}, http.MethodGet, "/admin")
	owner := panel.Principal{Namespace: panel.AdminNamespace, Subject: "1"}
	admin := office.WithContext(panel.WithPrincipal(office.Context(), owner))
	check := func(r *web.Request, wantRows, wantReads int) {
		t.Helper()
		for _, route := range []panelweb.Route{queues.Routes[0], health.Routes[0]} {
			if res := route.Handler(r); res.Status != http.StatusOK {
				t.Fatalf("GET %s returned %d", route.Path, res.Status)
			}
		}
		widget, err := health.Widgets[0].Load(r)
		if err != nil || len(widget.Items) != wantRows || reads != wantReads {
			t.Fatalf("rows = %d, reads = %d, err = %v, want %d/%d", len(widget.Items), reads, err, wantRows, wantReads)
		}
	}
	check(office, 0, 0)
	check(admin, 1, 3)
	allowed = false
	check(admin, 0, 3)
}

type queueOwner struct{ monitorAccess }

func (queueOwner) Principal() panel.Principal {
	return panel.Principal{Namespace: panel.AdminNamespace, Subject: "1"}
}
func (queueOwner) Superuser() (bool, error) { return true, nil }

func TestNativeQueueSourceAccess(t *testing.T) {
	t.Parallel()
	var denied monitor.QueueAction
	var calls []monitor.QueueAction
	target := monitor.QueueTarget{
		Title: "Private", DatabaseJobs: true,
		Policy: &monitor.QueuePolicy{Authorize: func(_ context.Context, action monitor.QueueAction) error {
			calls = append(calls, action)
			if action == denied {
				return resource.ErrForbidden
			}
			return nil
		}},
	}
	// QueueTarget remains usable as a map key. Each monitor captures its
	// policy at registration, but asks it about every new request.
	targets := []monitor.QueueTarget{target}
	labels := map[monitor.QueueTarget]string{target: "Private"}
	queues := monitor.Queues(monitor.QueueOptions{Targets: targets})
	health := monitor.Health(monitor.HealthConfig{Sources: []monitor.HealthSource{
		monitor.QueueHealthSource(monitor.QueueHealthConfig{Targets: targets}),
	}})
	target.Policy.Authorize = func(context.Context, monitor.QueueAction) error { return nil }
	owner := queueOwner{}
	ctx := accesscheck.Bind(panel.WithPrincipal(t.Context(), owner.Principal()), owner)
	r := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin", nil)).WithContext(ctx)
	r.SetPathValue("target", "0")
	r.SetPathValue("id", "1")
	// Without a Laravel queue manager the widget reports unavailable for
	// visible queues. It must not leak even that fallback for a hidden one.
	data, err := health.Widgets[0].Load(r)
	if err != nil || len(data.Items) != 1 || data.Items[0].Label != labels[target] {
		t.Fatalf("authorized queue health: %+v, %v", data.Items, err)
	}
	denied = monitor.QueueViewSummary
	data, err = health.Widgets[0].Load(r)
	if err != nil || len(data.Items) != 0 {
		t.Fatalf("revoked queue health: %+v, %v", data.Items, err)
	}
	// With no Laravel app, reaching queue.From here would panic. A denied
	// target must be removed before the first native read or connection check.
	if res := queues.Routes[0].Handler(r); res.Status != http.StatusOK {
		t.Fatalf("queue summaries returned %d", res.Status)
	}
	if want := []monitor.QueueAction{denied, denied, denied}; !slices.Equal(calls, want) {
		t.Fatalf("summary checks = %v, want %v", calls, want)
	}

	if len(queues.Routes) != 3 || queues.Routes[1].Method != http.MethodGet || queues.Routes[2].Method != http.MethodPost {
		t.Fatal("expected native job inspection and wake-up removal routes")
	}
	for _, action := range []monitor.QueueAction{monitor.QueueViewSummary, monitor.QueueInspectJobs} {
		denied = action
		want := []monitor.QueueAction{monitor.QueueViewSummary}
		if action == monitor.QueueInspectJobs {
			want = append(want, action)
		}
		for _, route := range queues.Routes[1:] {
			calls = nil
			r.Method = route.Method
			if res := route.Handler(r); res.Status != http.StatusForbidden || !slices.Equal(calls, want) {
				t.Fatalf("owner %s: status=%d check=%v, want 403 and %v", route.Path, res.Status, calls, want)
			}
		}
	}
}

func TestEmptyNativePolicyDeniesAccess(t *testing.T) {
	t.Parallel()
	source := monitor.QueueHealthSource(monitor.QueueHealthConfig{Targets: []monitor.QueueTarget{
		{Title: "Restricted", Policy: &monitor.QueuePolicy{}},
		{Title: "Legacy"},
	}})
	results, err := source.Read(t.Context())
	if err != nil || len(results) != 1 || results[0].Label != "Legacy" {
		t.Fatalf("empty policy should hide only the restricted target: %+v, %v", results, err)
	}
}

func TestMonitorGlobalPermissionsAndUnrestrictedRetry(t *testing.T) {
	t.Parallel()
	noView := monitorAccess{denied: monitor.QueuesView}
	adapter := monitor.ExternalQueueAdapter{
		ID: "outbox", Title: "Outbox",
		Summary: func(context.Context) (monitor.QueueSnapshot, error) {
			t.Fatal("read summary with no global grant")
			return monitor.QueueSnapshot{}, nil
		},
		Jobs: func(context.Context, int) ([]monitor.ExternalQueueJob, error) {
			t.Fatal("read jobs with no global grant")
			return nil, nil
		},
		Retry: func(context.Context, string) error { return nil },
	}
	mod := monitor.Queues(monitor.QueueOptions{Adapters: []monitor.ExternalQueueAdapter{adapter}})
	const jobs = "/queues/external/{adapter}/jobs"
	checkMonitorRoute(t, mod, noView, "/queues", http.StatusForbidden)
	checkMonitorRoute(t, mod, noView, jobs, http.StatusForbidden)
	// Without a source policy, retain the existing independent queues:retry grant.
	checkMonitorRoute(t, mod, noView, jobs+"/{id}/retry", http.StatusNoContent)

	health := monitor.Health(monitor.HealthConfig{Sources: []monitor.HealthSource{{
		ID:        "workers",
		Authorize: func(context.Context) error { t.Fatal("called policy before global grant"); return nil },
		Read: func(context.Context) ([]monitor.HealthCheckResult, error) {
			t.Fatal("read health with no global grant")
			return nil, nil
		},
	}}})
	noHealth := monitorAccess{denied: monitor.HealthView}
	checkMonitorRoute(t, health, noHealth, "/health", http.StatusForbidden)
	r := monitorRequest(t.Context(), noHealth, http.MethodGet, "/admin")
	if _, err := health.Widgets[0].Load(r); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("denied widget returned %v", err)
	}
}
