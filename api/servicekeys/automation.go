package servicekeys

import (
	"context"
	"errors"
	"time"

	keys "github.com/assurrussa/api"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/api/keystore"
)

// Job is a single logical rotation. Persist its ID and expected generation
// across queue retries. TTL zero uses the host's default.
type Job struct {
	OperationID  string
	CredentialID string
	Generation   int64
	TTL          time.Duration
}

// EventKind distinguishes committing, handing off and settling a rotation.
type EventKind string

const (
	Rotated            EventKind = "rotated"
	Delivered          EventKind = "delivered"
	DeliveryFailed     EventKind = "delivery-failed"
	ConfirmationFailed EventKind = "confirmation-failed"
	Settled            EventKind = "settled"
)

// Event carries no secret, digest, callback error or other free-form payload.
// Consumers should deduplicate by operation, kind and state.
type Event struct {
	Kind         EventKind
	OperationID  string
	CredentialID string
	VersionID    string
	State        keystore.State
}

// ErrDelivery is intentionally opaque. A destination might include the
// submitted secret in its error message.
var ErrDelivery = errors.New("servicekeys: delivery not confirmed")

func (s *Service) emit(ctx context.Context, ev Event) {
	if s.cfg.Notify != nil {
		// A discarded callback on an aborted transaction must stay discarded.
		_ = db.AfterCommit(ctx, func(committed context.Context) error {
			s.cfg.Notify(committed, ev)
			return nil
		})
	}
}

func outcome(r keystore.Rotation) Event {
	return Event{Kind: Settled, OperationID: r.OperationID, CredentialID: r.CredentialID, VersionID: r.VersionID, State: r.State}
}

// Dispatch attempts delivery only on fresh issuance. A replay
// returns only the receipt. Delivery does not imply confirmation. A timeout
// or transport failure can be ambiguous, so keep the bounded policy in force.
func (s *Service) Dispatch(ctx context.Context, job Job) (keys.OperationReceipt, error) {
	if db.InTransaction(ctx) {
		return keys.OperationReceipt{}, keys.ErrConflict
	}
	if s.cfg.Deliver == nil {
		return keys.OperationReceipt{}, keys.ErrUnsupported
	}
	result, err := s.Rotate(ctx, job)
	receipt := result.Receipt
	if err != nil || result.Issued == nil {
		return receipt, err
	}
	ev := Event{Kind: DeliveryFailed, OperationID: receipt.ID, CredentialID: receipt.Credential.ID, VersionID: receipt.Version.ID}
	if !s.deliver(ctx, receipt, result.Issued.Token) {
		s.emit(ctx, ev)
		return receipt, ErrDelivery
	}
	ev.Kind = Delivered
	s.emit(ctx, ev)
	return receipt, nil
}

func (s *Service) deliver(ctx context.Context, receipt keys.OperationReceipt, secret string) bool {
	r, err := s.store.Rotation(ctx, receipt.ID)
	if err != nil || r.VersionID != receipt.Version.ID || (r.State != keystore.Waiting && r.State != keystore.Confirmed) {
		return false
	}
	deadline := receipt.Version.ExpiresAt
	if r.State == keystore.Waiting && r.HardDeadline.Before(deadline) {
		deadline = r.HardDeadline
	}
	delivery, cancel := context.WithTimeout(ctx, deadline.Sub(s.store.Now()))
	defer cancel()
	if _, err = s.manager.Authenticate(delivery, secret); err != nil {
		return false
	}
	if delivery.Err() != nil || s.cfg.Deliver(delivery, receipt, secret) != nil || delivery.Err() != nil {
		return false
	}
	_, err = s.manager.Authenticate(ctx, secret)
	return err == nil && s.store.Now().Before(deadline)
}

// Tick runs expiry handling and optionally dispatches due jobs. The host
// controls cadence, cancellation and retries. One failure does not starve
// other integrations. No worker or scheduler starts on package import.
func (s *Service) Tick(ctx context.Context) error {
	if db.InTransaction(ctx) {
		return keys.ErrConflict
	}
	sweepErr := s.Sweep(ctx)
	if s.cfg.Schedule == nil || ctx.Err() != nil {
		return errors.Join(sweepErr, ctx.Err())
	}
	jobs, err := s.cfg.Schedule(ctx)
	if err != nil {
		return errors.Join(sweepErr, err)
	}
	failures := []error{sweepErr}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		if _, err = s.Dispatch(ctx, job); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Sweep processes pending rotations in bounded pages. Verification enforces
// hard deadlines even before the next sweep or after a scheduler restart.
func (s *Service) Sweep(ctx context.Context) error {
	if db.InTransaction(ctx) {
		return keys.ErrConflict
	}
	const page = 100
	var after string
	var failures []error
	for {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		rows, err := s.store.Pending(ctx, after, page)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		for _, r := range rows {
			if err = s.settle(ctx, r); err != nil {
				failures = append(failures, err)
			}
			after = r.VersionID
		}
		if len(rows) < page {
			return errors.Join(failures...)
		}
	}
}

func (s *Service) settle(ctx context.Context, r keystore.Rotation) error {
	now := s.store.Now()
	if now.Before(r.Deadline) {
		return nil
	}
	decision := keystore.Automatic
	var err error
	if r.Policy.Fallback == keystore.Custom && now.Before(r.HardDeadline) && s.cfg.Decide != nil {
		bounded, cancel := context.WithTimeout(ctx, r.HardDeadline.Sub(now))
		decision, err = s.cfg.Decide(bounded, r)
		cancel()
		if err != nil {
			decision = keystore.Automatic
		}
	}
	result, resolveErr := s.store.Resolve(ctx, r.OperationID, r.VersionID, decision)
	if result.State != keystore.Waiting && result.State != "" {
		s.emit(ctx, outcome(result))
	}
	return errors.Join(err, resolveErr)
}
