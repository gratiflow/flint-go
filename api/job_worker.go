package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/queue"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

const (
	jobResultLimit = 1 << 20
	jobTimeout     = 5 * time.Minute
	jobLease       = jobTimeout + time.Minute
)

type (
	jobRunner struct{ server *Server }
	runJob    struct {
		ID      string        `json:"id"`
		Options queue.Options `json:"options,omitzero"`
	}
)

func (runJob) JobName() string { return "flint.resource-api.job" }
func (j runJob) JobOptions() queue.Options {
	if j.Options.Tries == 0 {
		// Older deliveries carried only the ID.
		return queue.Options{Tries: 2, Timeout: jobTimeout, Backoff: []time.Duration{30 * time.Second}}
	}
	return j.Options
}

func (j runJob) Handle(ctx context.Context) error {
	worker := laravel.ServicesOf[*jobRunner](ctx)
	err := worker.server.RunJob(ctx, j.ID)
	if failure, ok := errors.AsType[*jobDeliveryError](err); ok {
		if failure.retry {
			return queue.Release(failure.delay)
		}
		if failure.deferredToScheduler {
			// The durable lease is still active. Only the host scheduler
			// can redeliver this job after it expires.
			return nil
		}
		return queue.Fail(nil)
	}
	if err != nil {
		// Laravel records worker errors in logs and failed_jobs. Keep host
		// details and queue control errors inside the direct RunJob call.
		return errors.New("api: background job delivery failed")
	}
	return nil
}

func (s *Server) registerJobs(app *laravel.Registrar) error {
	if s.jobs == nil || s.jobs.Dispatch != nil || !s.hasJobs() {
		return nil
	}
	cfg := app.Config().Queue
	conn, ok := cfg.Connections[cfg.Default]
	if ok && (conn.Driver == "sync" || conn.Driver == "discard") {
		return errors.New("api: background jobs require a durable Laravel queue or custom dispatch")
	}
	app.Services(&jobRunner{server: s})
	app.Jobs(runJob{})
	return nil
}

func (s *Server) hasJobs() bool {
	return s.jobs != nil && slices.ContainsFunc(s.routes, func(e endpoint) bool { return e.ext.Kind == JobStart })
}

// Keep request metadata and bearer credentials out of Laravel's envelope.
type queueContext struct{ context.Context } //nolint:containedctx // Preserves cancellation only during Dispatch.
func (queueContext) Value(any) any          { return nil }

func queueEnvelope(ctx context.Context) context.Context { return queueContext{ctx} }

// Laravel applies package and Options.QueueConnections overrides after
// registration. Inspect the resolved queue before accepting or retrying work.
func (j *Jobs) checkQueue(ctx context.Context) error {
	if j.Dispatch != nil {
		return nil
	}
	q := queue.From(ctx)
	if err := q.CheckConnection(q.DefaultConnection()); err != nil {
		return err
	}
	if !q.Delays("") {
		return errors.New("api: background jobs cannot run on a synchronous queue")
	}
	return nil
}

func (j *Jobs) dispatch(ctx context.Context, id string, options queue.Options) error {
	if j.Dispatch != nil {
		return j.Dispatch(ctx, id)
	}
	_, err := queue.From(ctx).Dispatch(queueEnvelope(ctx), runJob{ID: id, Options: options})
	return err
}

// RedispatchJobs republishes pending and abandoned IDs. Call this from the
// host scheduler to recover after a stopped worker or queue outage.
func (s *Server) RedispatchJobs(ctx context.Context, limit int) error {
	if !s.hasJobs() || db.InTransaction(ctx) {
		return resource.ErrForbidden
	}
	if limit < 1 || limit > 1000 {
		return resource.ErrInvalidQuery
	}
	if err := s.jobs.checkQueue(ctx); err != nil {
		return err
	}
	ids, err := s.jobs.Store.Pending(db.ReadFromWriter(ctx), limit)
	if err != nil {
		return err
	}
	var first error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !validJobID(id) {
			return resource.ErrInvalidQuery
		}
		if err = s.jobs.redispatch(ctx, id); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (j *Jobs) redispatch(ctx context.Context, id string) error {
	if j.Dispatch != nil {
		return j.Dispatch(ctx, id)
	}
	job, err := j.Store.Get(db.ReadFromWriter(ctx), id)
	if err != nil {
		return err
	}
	if job.ID != id {
		return resource.ErrForbidden
	}
	options := job.Options
	if options.Tries == 0 {
		options = j.options("")
	}
	return j.dispatch(ctx, id, options)
}

// RunJob consumes a single ID outside an existing transaction. A stopped
// worker leaves an expiring lease. Callers must make external effects
// idempotent by Record.JobID because retry is at least once.
func (s *Server) RunJob(ctx context.Context, id string) error {
	if !s.hasJobs() || !validJobID(id) || db.InTransaction(ctx) || accesscheck.From(ctx) != nil || auth.ID(ctx) != "" {
		return resource.ErrForbidden
	}
	ctx = withFreshDecision(ctx)
	job, ok, err := s.jobs.Store.Claim(ctx, id, jobLease)
	if err != nil || !ok {
		return err
	}
	if job.ID != id || job.Status != JobRunning || job.Attempt < 1 {
		return resource.ErrForbidden
	}
	work, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()
	status, result, preflightErr := s.executeJob(work, job)
	if err = work.Err(); err != nil {
		return err
	}
	if preflightErr != nil {
		return s.jobs.beforeHandlerFailure(ctx, job, preflightErr)
	}
	job.Status, job.Result = status, result
	return s.jobs.Store.Finish(ctx, job)
}

func (s *Server) executeJob(ctx context.Context, job Job) (string, []byte, error) {
	for _, e := range s.routes {
		if e.ext.Kind == JobStart && e.matchesJob(job) {
			return e.computeJob(ctx, job)
		}
	}
	return JobDenied, nil, nil
}

func (e endpoint) computeJob(ctx context.Context, job Job) (string, []byte, error) {
	ctx, e, err := e.restoreJob(ctx, job.Owner)
	if err != nil {
		return "", nil, err
	}
	row, err := e.savedRecord(ctx, job)
	if err != nil {
		return "", nil, err
	}
	status, result := e.runJobHandler(ctx, row)
	return status, result, nil
}

// Once the handler has started, its errors are terminal. Replaying it may
// repeat a side effect even when encoding the result was the only failure.
func (e endpoint) runJobHandler(ctx context.Context, row Record) (string, []byte) {
	data, err := e.handle(ctx, row)
	if err != nil {
		return JobFailed, nil
	}
	payload, err := json.Marshal(data)
	if err != nil || len(payload) > jobResultLimit {
		return JobFailed, nil
	}
	return JobSucceeded, payload
}

func (e endpoint) restoreJob(ctx context.Context, owner JobOwner) (context.Context, endpoint, error) {
	state := requestState{name: e.publication.Name, visitor: owner.GuestID}
	ctx = context.WithValue(panel.WithPrincipal(ctx, panel.Principal{}), requestKey{}, state)
	grant, err := e.liveSettings(ctx)
	if err != nil {
		return nil, e, err
	}
	identity, err := e.jobs.Restore(ctx, owner)
	if err != nil {
		return nil, e, err
	}
	if owner.GuestID != "" {
		if owner != (JobOwner{GuestID: owner.GuestID}) || identity.Principal != (panel.Principal{}) ||
			identity.CredentialID != "" || identity.ApplicationID != "" || !slices.Contains(e.publication.Guest, e.operation) {
			return nil, e, resource.ErrForbidden
		}
		if err = e.narrow(identity.Restrictions); err != nil || !slices.Contains(e.publication.Guest, e.operation) {
			return nil, e, resource.ErrForbidden
		}
		return e.authorize(ctx)
	}
	if owner.CredentialID == "" || owner != verifiedOwner(identity) ||
		e.publication.Authenticate == nil || e.publication.Authorize == nil {
		return nil, e, resource.ErrForbidden
	}
	return e.admitVerified(ctx, identity, state, grant)
}
