package api

import (
	"context"
	"time"

	"go.laravel.com/queue"

	"github.com/gratiflow/flint-go/internal/panel"
)

// Job states never carry backend error messages or credential values.
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobSucceeded = "succeeded"
	JobFailed    = "failed"
	JobDenied    = "denied"
)

// JobOwner identifies a previously verified credential or an isolated guest.
// GuestID is a digest of the host's trusted visitor identifier.
type JobOwner struct {
	Principal     panel.Principal `json:"principal"`
	CredentialID  string          `json:"credential"`
	ApplicationID string          `json:"application"`
	GuestID       string          `json:"visitor"`
}

// Job is the durable command. Only ID and delivery options travel through
// the queue. Protect the payload and result at rest.
type Job struct {
	ID          string
	Status      string
	Attempt     int64
	Publication string
	Resource    string
	Key         string
	Version     string
	RecordID    string
	Revision    string
	InputDigest string
	Owner       JobOwner
	Fields      []string
	Result      []byte
	// Options preserves the selected queue and retry budget across restarts.
	Options queue.Options `json:"options,omitzero"`
}

// JobStore persists operations on the host's writer. Claim must be atomic
// and increment Attempt, including when reclaiming an expired lease. Finish
// must reject stale or expired attempts. Pending includes abandoned work.
type JobStore interface {
	Add(ctx context.Context, job Job) error
	Get(ctx context.Context, id string) (Job, error)
	Claim(ctx context.Context, id string, lease time.Duration) (Job, bool, error)
	Finish(ctx context.Context, job Job) error
	Pending(ctx context.Context, limit int) ([]string, error)
}

// JobDeferrer is an optional JobStore capability. Defer must verify the
// running attempt and lease atomically. Both Pending and Claim must respect
// the delay. Stores without it recover via lease expiry and RedispatchJobs.
type JobDeferrer interface {
	Defer(ctx context.Context, job Job, delay time.Duration) error
}

// JobRetry controls failures before the business handler starts.
type JobRetry struct {
	// Tries includes the initial attempt. One disables retries, zero inherits.
	Tries int
	// Backoff repeats its last entry. Nil inherits, an empty slice retries immediately.
	Backoff []time.Duration
	// ShouldRetry replaces transient error classification. Denials never reach it.
	ShouldRetry func(ctx context.Context, attempt int64, err error) bool
	// RetryJitter adds a nonnegative duration to the selected delay once per retry.
	RetryJitter func(attempt int64, backoff time.Duration) time.Duration
}

// Jobs connects a publication to the host's durable store and queue.
// Restore must reverify the exact credential and its current permissions.
// For a guest it validates GuestID and returns an empty Identity.
// Version identifies the deployment's job contract, including guest policy.
// Change it when a handler, audience or credential binding is replaced.
type Jobs struct {
	// Queue defaults to the Laravel connection's queue. A JobStart endpoint can override it.
	Queue string
	// Retry defaults to two attempts, thirty seconds apart, with no jitter.
	Retry JobRetry
	// Queues overrides the default policy by queue name. Unset fields inherit.
	Queues  map[string]JobRetry
	Store   JobStore
	Version string
	Restore func(ctx context.Context, owner JobOwner) (Identity, error)
	// Binding optionally identifies a tenant or record generation when
	// record IDs can be reused. It must remain stable for the life of a job.
	Binding func(ctx context.Context, resource, id string) (string, error)
	// Dispatch hands an ID to a durable queue without running it inline.
	Dispatch func(ctx context.Context, id string) error
}
