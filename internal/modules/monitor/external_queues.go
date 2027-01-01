package monitor

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	// QueuesRetry permits triggering an idempotent retry on an external queue job.
	QueuesRetry           = "queues:retry"
	externalJobsPath      = queueMonitorPath + "/external/{adapter}/jobs"
	externalJobRetryPath  = externalJobsPath + "/{id}/retry"
	externalJobLimit      = 50
	externalJobIDMaxBytes = 128
)

var externalAdapterID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ExternalQueueAttempt records one historical execution attempt of an external job.
type ExternalQueueAttempt struct {
	Attempt  int
	FailedAt time.Time
	Error    string
}

// ExternalQueueJob is a safe, curated projection of a job stored in a host-owned
// external queue (such as a PostgreSQL outbox or NATS stream). Never include
// raw job payloads, tokens, or credentials.
type ExternalQueueJob struct {
	ID          string
	Task        string
	Status      string
	Attempts    int
	AvailableAt time.Time
	LastError   string
	History     []ExternalQueueAttempt
	Retryable   bool
}

// ExternalQueueAdapter connects a host-owned external queue backend to Flint's
// queue monitor with summary metrics, safe job inspection, and optional audited retry.
type ExternalQueueAdapter struct {
	ID      string
	Backend string
	Title   string
	Titles  map[string]string
	Summary func(context.Context) (QueueSnapshot, error)
	Jobs    func(ctx context.Context, limit int) ([]ExternalQueueJob, error)
	Retry   func(ctx context.Context, jobID string) error
	Audit   func(ctx context.Context, actor panel.Principal, jobID string) error
	// Authorize optionally narrows global permissions. Inspection also
	// requires summary access, and retry requires both read operations.
	// Return nil to allow the action, resource.ErrForbidden to deny it.
	Authorize func(context.Context, QueueAction) error
}

func validateExternalAdapters(adapters []ExternalQueueAdapter) error {
	if len(adapters) > queueMonitorLimit {
		return errors.New("queue monitoring accepts at most twelve external queue adapters")
	}
	seen := make(map[string]bool, len(adapters))
	for _, a := range adapters {
		if !externalAdapterID.MatchString(a.ID) || strings.TrimSpace(a.Title) == "" || a.Summary == nil || seen[a.ID] {
			return errors.New("external queue adapters require a unique slug ID, title, and summary callback")
		}
		seen[a.ID] = true
	}
	return nil
}

func readExternalSnapshots(ctx context.Context, adapters []ExternalQueueAdapter) []Snapshot {
	snapshots := make([]Snapshot, 0, len(adapters))
	basePath := panelweb.BasePath(ctx)
	for _, adapter := range adapters {
		if authorizeQueue(ctx, adapter.Authorize, QueueViewSummary) != nil {
			continue
		}
		var metrics QueueSnapshot
		if ctx.Err() == nil {
			if snap, err := adapter.Summary(ctx); err == nil && ctx.Err() == nil {
				metrics = snap
			}
		}
		backend := strings.TrimSpace(adapter.Backend)
		if backend == "" {
			backend = monitorText(ctx, "External")
		}
		var jobsURL string
		if adapter.Jobs != nil && authorizeQueue(ctx, adapter.Authorize, QueueInspectJobs) == nil {
			jobsURL = panelweb.URL(basePath, queueMonitorPath+"/external/"+adapter.ID+"/jobs")
		}
		snapshots = append(snapshots, Snapshot{
			Backend:          backend,
			Title:            adapter.Title,
			JobsURL:          jobsURL,
			Ready:            cloneSnapshotCount(metrics.Ready),
			Active:           cloneSnapshotCount(metrics.Active),
			OldestEligibleAt: metrics.OldestEligibleAt,
		})
	}
	return snapshots
}

func findExternalAdapter(adapters []ExternalQueueAdapter, id string) (ExternalQueueAdapter, bool) {
	for _, a := range adapters {
		if a.ID == id {
			return a, true
		}
	}
	return ExternalQueueAdapter{}, false
}

func canRetryQueues(ctx context.Context) bool {
	if !accesscheck.AllowsMutation(ctx) {
		return false
	}
	decision := accesscheck.From(ctx)
	if decision == nil {
		return false
	}
	return decision.Check(ctx, QueuesRetry) == nil
}

func externalQueueJobsPage(r *web.Request, adapters []ExternalQueueAdapter) *web.Response {
	if err := canViewQueues(r); err != nil {
		return web.Abort(panelweb.AdmissionStatus(err))
	}
	adapter, ok := findExternalAdapter(adapters, r.PathValue("adapter"))
	if !ok || adapter.Jobs == nil {
		return web.Abort(http.StatusNotFound)
	}
	ctx, cancel := context.WithTimeout(r.Context(), queueMonitorTimeout)
	defer cancel()
	if err := authorizeQueue(ctx, adapter.Authorize, QueueViewSummary, QueueInspectJobs); err != nil {
		return web.Abort(panelweb.AdmissionStatus(err))
	}
	jobs, err := adapter.Jobs(ctx, externalJobLimit)
	if err != nil {
		return web.Abort(http.StatusServiceUnavailable)
	}
	allowRetry := adapter.Retry != nil && canRetryQueues(ctx) && authorizeQueue(ctx, adapter.Authorize, QueueRetryJob) == nil
	s := screen{
		Title:       cell{Text: adapter.Title},
		Description: queuedTasksTitle,
		Columns:     []string{"Job ID", "Task", statusKey, "Eligible from", attemptsColumn, "Error", "Actions"},
		Empty:       "No queued tasks",
		Rows:        make([][]cell, 0, len(jobs)),
		Links:       []cell{{Key: QueuesTitle, URL: panelURL(r, queueMonitorPath)}},
	}
	for _, job := range jobs {
		var available cell
		if !job.AvailableAt.IsZero() {
			available = cell{Time: job.AvailableAt.UTC().Format(time.RFC3339), LocalTime: true}
		}
		var errCell cell
		if msg := strings.TrimSpace(job.LastError); msg != "" {
			errCell = cell{Text: msg}
		}
		if len(job.History) > 0 {
			errCell.Note = &cell{Text: monitorText(ctx, "{count} recorded attempts", "{count}", strconv.Itoa(len(job.History)))}
			history := make([]AttemptNote, 0, len(job.History))
			for _, item := range job.History {
				note := AttemptNote{
					Attempt: item.Attempt,
					Error:   strings.TrimSpace(item.Error),
				}
				if !item.FailedAt.IsZero() {
					note.FailedAt = item.FailedAt.UTC().Format(time.RFC3339)
				}
				history = append(history, note)
			}
			errCell.History = history
		}
		var action cell
		if allowRetry && job.Retryable && validExternalJobID(job.ID) {
			retryURL := panelURL(r, queueMonitorPath+"/external/"+adapter.ID+"/jobs/"+url.PathEscape(job.ID)+"/retry")
			action = cell{
				Key: "Retry",
				Action: &Action{
					URL:            retryURL,
					ConfirmTitle:   "Retry queued task",
					ConfirmMessage: "Schedule another attempt for this task?",
					ConfirmLabel:   "Retry",
				},
			}
		}
		status := statusCell(strings.ToLower(strings.TrimSpace(job.Status)))
		if status.Key == unknownStatus && strings.TrimSpace(job.Status) != "" {
			status = cell{Text: job.Status}
		}
		s.Rows = append(s.Rows, []cell{
			{Text: job.ID},
			{Text: job.Task},
			status,
			available,
			number(int64(job.Attempts)),
			errCell,
			action,
		})
	}
	return render(QueueJobsPage, s)
}

func retryExternalQueueJob(r *web.Request, adapters []ExternalQueueAdapter) *web.Response {
	if !canRetryQueues(r.Context()) {
		return web.Abort(http.StatusForbidden)
	}
	adapter, ok := findExternalAdapter(adapters, r.PathValue("adapter"))
	if !ok || adapter.Retry == nil {
		return web.Abort(http.StatusNotFound)
	}
	ctx, cancel := context.WithTimeout(r.Context(), queueMonitorTimeout)
	defer cancel()
	if err := authorizeQueue(ctx, adapter.Authorize, QueueViewSummary, QueueInspectJobs, QueueRetryJob); err != nil {
		return web.Abort(panelweb.AdmissionStatus(err))
	}
	jobID := strings.TrimSpace(r.PathValue("id"))
	if !validExternalJobID(jobID) {
		return web.Abort(http.StatusUnprocessableEntity)
	}
	if err := adapter.Retry(ctx, jobID); err != nil {
		if errors.Is(err, resource.ErrForbidden) || errors.Is(err, rbac.ErrDenied) {
			return web.Abort(http.StatusForbidden)
		}
		if errors.Is(err, resource.ErrNotFound) {
			return web.Abort(http.StatusNotFound)
		}
		if errors.Is(err, rbac.ErrConflict) {
			return web.Abort(http.StatusConflict)
		}
		return web.Abort(http.StatusServiceUnavailable)
	}
	auditOutcome := audit.Success
	if actor, ok := panel.PrincipalFrom(r); ok && adapter.Audit != nil {
		if auditErr := adapter.Audit(ctx, actor, jobID); auditErr != nil {
			slog.WarnContext(ctx, "Flint external queue retry host audit callback failed",
				"adapter", adapter.ID, "job_id", jobID, "error", auditErr)
			auditOutcome = audit.Failure
		}
	}
	if journal, actor, source := laravelmodel.ExportJournal(ctx); journal != nil && actor.Namespace != "" && actor.Subject != "" {
		ev := audit.Event("queue.external.retry").
			Subject("external_queue:"+adapter.ID, jobID).
			Actor(actor).
			Source(source).
			Action("retry").
			Outcome(auditOutcome)
		if err := journal.Log(ctx, ev); err != nil {
			slog.WarnContext(ctx, "Flint external queue retry journal write failed",
				"adapter", adapter.ID, "job_id", jobID, "error", err)
		}
	}
	if r.Header.Get("Accept") == "application/json" {
		return web.NoContent()
	}
	return web.Redirect(panelURL(r, queueMonitorPath+"/external/"+adapter.ID+"/jobs")).WithStatus(http.StatusSeeOther)
}

func validExternalJobID(id string) bool {
	if id == "" || len(id) > externalJobIDMaxBytes {
		return false
	}
	for _, r := range id {
		if r <= 0x20 || r == '/' || r == '\\' || r == '?' || r == '#' {
			return false
		}
	}
	return true
}
