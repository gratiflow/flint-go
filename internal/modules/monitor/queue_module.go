package monitor

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/queue"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/modules/workflowmonitor"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	// QueuesView permits reading the configured queue snapshots.
	QueuesView          = "queues:view"
	queueMonitorID      = "flint.queues"
	queueMonitorPath    = "/queues"
	queueMonitorLimit   = 12
	queueMonitorTimeout = 2 * time.Second
)

// QueueAction names an operation on a native queue or external adapter.
type QueueAction string

const (
	QueueViewSummary QueueAction = "summary"
	QueueInspectJobs QueueAction = "inspect"
	QueueRetryJob    QueueAction = "retry"
)

func authorizeQueue(ctx context.Context, authorize func(context.Context, QueueAction) error, actions ...QueueAction) error {
	if authorize == nil {
		return nil
	}
	for _, action := range actions {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := authorize(ctx, action); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// QueuePolicy restricts access to one native queue in Queues and QueueHealthSource.
type QueuePolicy struct {
	// Authorize checks QueueViewSummary for queue depths and health checks.
	// Database job inspection and wake-up removal also require QueueInspectJobs.
	// Return nil to allow the action, resource.ErrForbidden to deny it.
	// A policy with no callback denies all access.
	Authorize func(context.Context, QueueAction) error
}

func (p *QueuePolicy) check(ctx context.Context, actions ...QueueAction) error {
	if p == nil {
		return nil
	}
	if p.Authorize == nil {
		return resource.ErrForbidden
	}
	return authorizeQueue(ctx, p.Authorize, actions...)
}

// QueueMonitorTarget names one queue the host is willing to expose to
// operators. An empty connection or queue uses the native Laravel default.
type QueueMonitorTarget struct {
	Title      string
	Connection string
	Queue      string
	// DatabaseJobs opts this configured target into inspection of Laravel's built-in
	// database queue. Do not enable it on custom or overridden queue connections.
	DatabaseJobs bool
	// Workflows is the same visibility policy used by this panel's WorkflowMonitor.
	// Nil disables workflow links and cleanup; ordinary queue metadata remains visible.
	Workflows *workflowmonitor.Config
	// Policy optionally narrows global permissions. Both monitors copy
	// the policy on registration. A nil policy preserves global access.
	Policy *QueuePolicy
}

// QueueMonitorOptions configures read-only queue monitoring targets,
// optional host-owned queue snapshots, and inspectable external queue adapters.
type QueueMonitorOptions struct {
	Targets   []QueueMonitorTarget
	Snapshots []QueueSnapshotSource
	Adapters  []ExternalQueueAdapter
}

func cloneQueueTargets(input []QueueMonitorTarget) []QueueMonitorTarget {
	targets := slices.Clone(input)
	for i, t := range targets {
		if t.Workflows != nil {
			policy := workflowmonitor.CloneVisibility(*t.Workflows)
			targets[i].Workflows = &policy
		}
		if t.Policy != nil {
			targets[i].Policy = new(*t.Policy)
		}
	}
	return targets
}

// QueueModule exposes read-only depths from Laravel's configured queue drivers
// and optional host-owned queue snapshots or external queue adapters. It requires
// Flint Access and never registers queues, jobs, or migrations.
func QueueModule(options QueueMonitorOptions) panelweb.Module {
	sources := slices.Clone(options.Snapshots)
	adapters := slices.Clone(options.Adapters)
	targets := cloneQueueTargets(options.Targets)
	module := panelweb.Module{
		ID:    queueMonitorID,
		Pages: []string{QueuesPage},
		Validate: func() error {
			return errors.Join(
				validateQueueMonitor(targets, sources, adapters),
				validateQueueSnapshotSources(sources),
				validateExternalAdapters(adapters),
			)
		},
		Navigation: []panelweb.Navigation{{
			ID: queueMonitorID, Path: queueMonitorPath, Title: QueuesTitle, Parent: panelweb.HomeDestination, Order: 86,
			Titles: map[string]string{"ru": "Очереди"}, Authorize: canViewQueues,
		}},
		Routes: []panelweb.Route{{
			Method: http.MethodGet, Path: queueMonitorPath, Destination: queueMonitorID, Permission: QueuesView,
			Page:    QueuesPage,
			Handler: func(r *web.Request) *web.Response { return queueMonitorPage(r, targets, sources, adapters) },
		}},
	}
	hasQueueJobsPage := false
	if slices.ContainsFunc(targets, func(t QueueMonitorTarget) bool { return t.DatabaseJobs }) {
		module.Routes = append(module.Routes,
			panelweb.Route{
				Method: http.MethodGet, Path: queueJobsPath, Permission: QueuesView,
				Page:    QueueJobsPage,
				Handler: func(r *web.Request) *web.Response { return queueJobsPage(r, targets) },
			}.WithNavigation(panelweb.Navigation{
				ID: queueMonitorID + ".jobs", Title: queuedTasksTitle, Parent: queueMonitorID, Hidden: true,
				Titles: map[string]string{"ru": "Задачи очереди"},
			}),
			panelweb.WithContextPolicy(panelweb.Route{
				Method: http.MethodPost, Path: queueJobsPath + "/{id}/remove", Permission: QueuesView,
				Handler: func(r *web.Request) *web.Response { return removeQueueJob(r, targets) },
			}, accesscheck.IndependentOwner),
		)
		hasQueueJobsPage = true
	}
	if slices.ContainsFunc(adapters, func(a ExternalQueueAdapter) bool { return a.Jobs != nil }) {
		module.Routes = append(module.Routes,
			panelweb.Route{
				Method: http.MethodGet, Path: externalJobsPath, Permission: QueuesView,
				Page:    QueueJobsPage,
				Handler: func(r *web.Request) *web.Response { return externalQueueJobsPage(r, adapters) },
			}.WithNavigation(panelweb.Navigation{
				ID: queueMonitorID + ".external-jobs", Title: queuedTasksTitle, Parent: queueMonitorID, Hidden: true,
				Titles: map[string]string{"ru": "Задачи очереди"},
			}),
		)
		hasQueueJobsPage = true
	}
	if slices.ContainsFunc(adapters, func(a ExternalQueueAdapter) bool { return a.Retry != nil }) {
		panelweb.MarkPanelJournalWriter(&module)
		module.Routes = append(module.Routes, panelweb.Route{
			Method: http.MethodPost, Path: externalJobRetryPath, Permission: QueuesRetry,
			Handler: func(r *web.Request) *web.Response { return retryExternalQueueJob(r, adapters) },
		})
	}
	if hasQueueJobsPage {
		module.Pages = append(module.Pages, QueueJobsPage)
	}
	return module
}

func validateQueueMonitor(targets []QueueMonitorTarget, sources []QueueSnapshotSource, adapters []ExternalQueueAdapter) error {
	if len(targets) == 0 && len(sources) == 0 && len(adapters) == 0 {
		return errors.New("queue monitoring requires at least one configured target, snapshot source, or external adapter")
	}
	if len(targets) > queueMonitorLimit {
		return errors.New("queue monitoring accepts at most twelve configured targets")
	}
	seen := map[[2]string]bool{}
	for _, target := range targets {
		key := [2]string{target.Connection, target.Queue}
		if strings.TrimSpace(target.Title) == "" || seen[key] {
			return errors.New("queue monitoring requires a title and a unique connection/queue pair for each target")
		}
		seen[key] = true
	}
	return nil
}

func canViewQueues(r *web.Request) error {
	decision := accesscheck.From(r.Context())
	if decision == nil {
		return resource.ErrForbidden
	}
	err := decision.Check(r.Context(), QueuesView)
	if errors.Is(err, rbac.ErrDenied) {
		return resource.ErrForbidden
	}
	return err
}

func queueMonitorPage(
	r *web.Request, targets []QueueMonitorTarget, sources []QueueSnapshotSource, adapters []ExternalQueueAdapter,
) *web.Response {
	if err := canViewQueues(r); err != nil {
		return web.Abort(panelweb.AdmissionStatus(err))
	}
	ctx, cancel := context.WithTimeout(r.Context(), queueMonitorTimeout)
	defer cancel()
	rows := make([]Queue, 0, len(targets))
	for i, target := range targets {
		if target.Policy.check(ctx, QueueViewSummary) != nil {
			continue
		}
		row := queueMonitorDepth(ctx, queue.From(ctx), target)
		if target.DatabaseJobs && target.Policy.check(ctx, QueueInspectJobs) == nil {
			if _, ok := queueJobsSource(ctx, target); ok {
				row.JobsURL = panelURL(r, queueMonitorPath+"/"+strconv.Itoa(i)+"/jobs")
			}
		}
		rows = append(rows, row)
	}
	snapshots := readQueueSnapshots(ctx, sources)
	snapshots = append(snapshots, readExternalSnapshots(ctx, adapters)...)
	return RenderQueues(ctx, rows, snapshots)
}

func queueMonitorDepth(ctx context.Context, native *queue.Queue, target QueueMonitorTarget) Queue {
	row := Queue{Title: target.Title, Status: Unavailable}
	if ctx.Err() != nil {
		return row
	}
	connection := target.Connection
	if connection == "" {
		connection = native.DefaultConnection()
	}
	if err := native.CheckConnection(connection); err != nil {
		return row
	}
	counts, supported, err := native.Sizes(ctx, connection, target.Queue)
	switch {
	case err != nil:
		return row
	case !supported:
		row.Status = Unsupported
	default:
		row.Status = Available
		row.Pending, row.Delayed, row.Reserved = counts.Pending, counts.Delayed, counts.Reserved
		if counts.Pending != 0 && !counts.OldestPending.IsZero() {
			row.Oldest = counts.OldestPending.UTC().Format(time.RFC3339)
		}
	}
	return row
}

func panelURL(r *web.Request, path string) string {
	return panelweb.URL(panelweb.BasePath(r.Context()), path)
}
