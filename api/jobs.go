package api

import (
	"context"
	"time"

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

// Job is the durable command kept by the application. Only ID travels
// through the queue. Protect the payload and result at rest.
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

// Jobs connects a publication to the host's durable store and queue.
// Restore must reverify the exact credential and its current permissions.
// For a guest it validates GuestID and returns an empty Identity.
// Version identifies the deployment's job contract, including guest policy.
// Change it when a handler, audience or credential binding is replaced.
type Jobs struct {
	Store   JobStore
	Version string
	Restore func(ctx context.Context, owner JobOwner) (Identity, error)
	// Binding optionally identifies a tenant or record generation when
	// record IDs can be reused. It must remain stable for the life of a job.
	Binding func(ctx context.Context, resource, id string) (string, error)
	// Dispatch hands an ID to a durable queue without running it inline.
	Dispatch func(ctx context.Context, id string) error
}
