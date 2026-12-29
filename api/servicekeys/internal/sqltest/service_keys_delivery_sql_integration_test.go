//go:build !flintfast

package sqltest_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/assurrussa/api"

	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/api/servicekeys"
)

// Exercise the optional dispatcher separately from the SQL adapter.
func TestServiceKeysDeliverySQLDialects(t *testing.T) {
	withKeyDatabases(t, func(t *testing.T, d keyDatabase) {
		t.Helper()
		for _, strategy := range []keystore.Strategy{keystore.OnIssue, keystore.OnConfirmation} {
			t.Run(string(strategy), func(t *testing.T) {
				t.Run("failed", func(t *testing.T) { d.testFailedDelivery(t, strategy, false) })
				t.Run("delayed", func(t *testing.T) { d.testFailedDelivery(t, strategy, true) })
				t.Run("revoked", func(t *testing.T) { d.testRevokedDelivery(t, strategy) })
			})
		}
	})
}

func (h *keyHost) dispatcher(t *testing.T, cfg servicekeys.Config) *servicekeys.Service {
	t.Helper()
	cfg.Keys = api.Config{Scopes: []string{keyRead, keyWrite}, DefaultTTL: time.Hour, MaxTTL: 2 * time.Hour}
	s, err := servicekeys.New(h.store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func deliveryJob(old api.OperationResult) servicekeys.Job {
	return servicekeys.Job{
		OperationID:  "delivery-" + old.Receipt.Version.ID,
		CredentialID: old.Receipt.Credential.ID, Generation: old.Receipt.Credential.Generation,
	}
}

func (d keyDatabase) testFailedDelivery(t *testing.T, strategy keystore.Strategy, delayed bool) {
	t.Helper()
	h := d.open(t)
	ctx := h.app.Context()
	old := h.issue(t, time.Hour)
	job := deliveryJob(old)
	var events []servicekeys.Event
	var attempts int
	var token string
	s := h.dispatcher(t, servicekeys.Config{
		Plan: func(context.Context, api.Credential) (servicekeys.Plan, error) {
			policy := keystore.Policy{Strategy: strategy, Timeout: keyTimeout}
			return servicekeys.Plan{Policy: policy, Overlap: keyOverlap}, nil
		},
		Notify: func(_ context.Context, event servicekeys.Event) { events = append(events, event) },
		Deliver: func(ctx context.Context, receipt api.OperationReceipt, secret string) error {
			attempts++
			token = secret
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > keyTimeout || receipt.ID != job.OperationID || token == "" {
				t.Error("delivery is missing its deadline, receipt or secret")
			}
			if delayed {
				h.now = h.now.Add(keyTimeout)
				return nil
			}
			// Even a destination echoing its input must not leak it through Dispatch.
			return errors.New("destination rejected " + secret)
		},
	})
	receipt, err := s.Dispatch(ctx, job)
	if !errors.Is(err, servicekeys.ErrDelivery) || err.Error() != servicekeys.ErrDelivery.Error() ||
		receipt.ID != job.OperationID || receipt.Version.ID == "" || attempts != 1 {
		t.Fatal("failed delivery must return only an opaque failure and a committed receipt")
	}
	if len(events) != 2 || events[0].Kind != servicekeys.Rotated || events[1].Kind != servicekeys.DeliveryFailed ||
		events[1].VersionID != receipt.Version.ID {
		t.Fatal("unexpected notification sequence for failed delivery")
	}
	r := h.rotation(t, receipt.ID, keystore.Waiting)
	retry, err := s.Dispatch(ctx, job)
	if err != nil || !reflect.DeepEqual(retry, receipt) || attempts != 1 || len(events) != 2 {
		t.Fatal("retry must return the original receipt without repeating delivery or notifications")
	}
	h.now = r.HardDeadline
	h.denied(t, token)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	h.rotation(t, receipt.ID, keystore.RolledBack)
	h.allowed(t, old, old.Issued.ExpiresAt)
	if len(events) != 3 || events[2].Kind != servicekeys.Settled || events[2].State != keystore.RolledBack {
		t.Fatal("missing rollback notification")
	}
}

func (d keyDatabase) testRevokedDelivery(t *testing.T, strategy keystore.Strategy) {
	t.Helper()
	h := d.open(t)
	ctx := h.app.Context()
	old := h.issue(t, time.Hour)
	job := deliveryJob(old)
	var revoked, delivered bool
	s := h.dispatcher(t, servicekeys.Config{
		Plan: func(context.Context, api.Credential) (servicekeys.Plan, error) {
			// Immediate rotations stay confirmed even if access is revoked
			// between committing a version and contacting its destination.
			policy := keystore.Policy{Strategy: strategy}
			if strategy == keystore.OnConfirmation {
				policy.Timeout = keyTimeout
			} else {
				policy.Confirmation = keystore.Immediate
			}
			return servicekeys.Plan{Policy: policy, Overlap: keyOverlap}, nil
		},
		Notify: func(ctx context.Context, event servicekeys.Event) {
			if event.Kind == servicekeys.Rotated {
				if err := h.Revoke(ctx, event.CredentialID); err != nil {
					t.Error(err)
				}
				revoked = true
			}
		},
		Deliver: func(context.Context, api.OperationReceipt, string) error {
			delivered = true
			return nil
		},
	})
	receipt, err := s.Dispatch(ctx, job)
	if !errors.Is(err, servicekeys.ErrDelivery) || receipt.ID != job.OperationID || !revoked || delivered {
		t.Fatal("delivery must stop when access was revoked after issuance")
	}
	retry, err := s.Dispatch(ctx, job)
	if err != nil || !reflect.DeepEqual(retry, receipt) || delivered {
		t.Fatal("replay must not deliver a revoked version")
	}
	h.denied(t, old.Issued.Token)
}
