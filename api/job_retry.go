package api

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/queue"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/resource"
)

func (p JobRetry) resolve(base JobRetry) (JobRetry, error) {
	if p.Tries < 0 || slices.ContainsFunc(p.Backoff, func(d time.Duration) bool { return d < 0 }) {
		return JobRetry{}, errors.New("api: job attempts and delays must be nonnegative")
	}
	if p.Tries == 0 {
		p.Tries = base.Tries
	}
	switch {
	case p.Backoff == nil:
		p.Backoff = base.Backoff
	case len(p.Backoff) == 0:
		p.Backoff = []time.Duration{0}
	default:
		p.Backoff = slices.Clone(p.Backoff)
	}
	if p.ShouldRetry == nil {
		p.ShouldRetry = base.ShouldRetry
	}
	if p.RetryJitter == nil {
		p.RetryJitter = base.RetryJitter
	}
	return p, nil
}

// Laravel's --queue accepts a comma-separated list. Each delivery must
// select exactly one name that fits the native database queue column.
func validJobQueue(name string) bool {
	return validRef(name) && utf8.RuneCountInString(name) <= 255 &&
		!strings.Contains(name, ",") && strings.IndexFunc(name, unicode.IsControl) == -1
}

func (j Jobs) prepare() (*Jobs, error) {
	if j.Queue != "" && !validJobQueue(j.Queue) {
		return nil, errors.New("api: invalid default job queue")
	}
	defaults := JobRetry{Tries: 2, Backoff: []time.Duration{30 * time.Second}, ShouldRetry: temporaryJobError}
	var err error
	j.Retry, err = j.Retry.resolve(defaults)
	if err != nil {
		return nil, err
	}
	overrides := make(map[string]JobRetry, len(j.Queues))
	for name, policy := range j.Queues {
		if !validJobQueue(name) {
			return nil, errors.New("api: invalid job queue override")
		}
		overrides[name], err = policy.resolve(j.Retry)
		if err != nil {
			return nil, err
		}
	}
	j.Queues = overrides
	return &j, nil
}

func (j *Jobs) policy(name string) JobRetry {
	if p, ok := j.Queues[name]; ok {
		return p
	}
	return j.Retry
}

func (j *Jobs) options(name string) queue.Options {
	if name == "" {
		name = j.Queue
	}
	p := j.policy(name)
	return queue.Options{Queue: name, Tries: p.Tries, Backoff: slices.Clone(p.Backoff), Timeout: jobTimeout}
}

func temporaryJobError(_ context.Context, _ int64, err error) bool {
	failure := db.FailureOf(err)
	if failure == db.Deadlock || failure == db.LockTimeout || failure == db.LostConnection {
		return true
	}
	return errors.Is(err, access.ErrUnavailable) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, context.DeadlineExceeded)
}

func jobDenial(err error) bool {
	var conflict *resource.ConflictError
	return accesscheck.IsPolicyDenial(err) || errors.Is(err, ErrUnauthenticated) || errors.Is(err, auth.ErrUnauthenticated) ||
		errors.Is(err, resource.ErrNotFound) || errors.Is(err, resource.ErrInvalidQuery) || errors.As(err, &conflict)
}

// Only the queue adapter interprets the delay. Other callers keep the original
// error and can recover using the same durable schedule via RedispatchJobs.
type jobDeliveryError struct {
	cause               error
	retry               bool
	deferredToScheduler bool
	delay               time.Duration
}

func (f *jobDeliveryError) Error() string { return f.cause.Error() }
func (f *jobDeliveryError) Unwrap() error { return f.cause }

func (j *Jobs) beforeHandlerFailure(ctx context.Context, job Job, cause error) error {
	if jobDenial(cause) {
		job.Status = JobDenied
		return j.Store.Finish(ctx, job)
	}
	opts := job.Options
	if opts.Tries == 0 {
		opts = j.options("")
	}
	p := j.policy(opts.Queue)
	if job.Attempt >= int64(opts.Tries) || !p.ShouldRetry(ctx, job.Attempt, cause) {
		job.Status = JobFailed
		if err := j.Store.Finish(ctx, job); err != nil {
			return errors.Join(cause, err)
		}
		return &jobDeliveryError{cause: cause}
	}
	store, ok := j.Store.(JobDeferrer)
	if !ok {
		// Leave the running attempt for the scheduler after lease expiry.
		return &jobDeliveryError{cause: cause, deferredToScheduler: true}
	}
	delay, err := p.delay(opts.Backoff, job.Attempt)
	if err != nil {
		return errors.Join(cause, err)
	}
	if err = store.Defer(ctx, job, delay); err != nil {
		return errors.Join(cause, err)
	}
	return &jobDeliveryError{cause: cause, retry: true, delay: delay}
}

func (p JobRetry) delay(backoff []time.Duration, attempt int64) (time.Duration, error) {
	var delay time.Duration
	if len(backoff) > 0 {
		delay = backoff[min(attempt, int64(len(backoff)))-1]
	}
	if p.RetryJitter != nil {
		extra := p.RetryJitter(attempt, delay)
		if extra < 0 || delay+extra < delay {
			return 0, errors.New("api: invalid retry jitter")
		}
		delay += extra
	}
	return delay, nil
}
