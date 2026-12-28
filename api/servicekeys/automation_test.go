package servicekeys_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	keys "github.com/assurrussa/api"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/api/servicekeys"
)

type fixture struct {
	store      *keystore.Store
	now        time.Time
	events     []servicekeys.Event
	job        servicekeys.Job
	deliveries int
	secret     string
	policy     keystore.Policy
	policyErr  error
}

func setup(t *testing.T, f *fixture) (context.Context, *servicekeys.Service, keys.OperationResult) {
	t.Helper()
	ctx := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"})).Context()
	f.now = time.Now().UTC()
	var err error
	f.store, err = keystore.New(keystore.Config{Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := servicekeys.New(f.store, servicekeys.Config{
		Keys: keys.Config{Scopes: []string{"read"}, DefaultTTL: time.Hour, MaxTTL: time.Hour},
		Plan: func(context.Context, keys.Credential) (servicekeys.Plan, error) {
			return servicekeys.Plan{Policy: f.policy}, f.policyErr
		},
		Schedule: func(context.Context) ([]servicekeys.Job, error) { return []servicekeys.Job{f.job}, nil },
		Deliver: func(_ context.Context, _ keys.OperationReceipt, secret string) error {
			f.deliveries++
			f.secret = secret
			if f.policy.Fallback == keystore.Rollback {
				f.now = f.now.Add(2 * time.Minute)
				return nil
			}
			return nil
		},
		Notify: func(_ context.Context, ev servicekeys.Event) { f.events = append(f.events, ev) },
		Decide: func(ctx context.Context, _ keystore.Rotation) (keystore.Decision, error) {
			if _, ok := ctx.Deadline(); !ok {
				return keystore.Cancel, errors.New("no deadline")
			}
			return keystore.Accept, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	client, err := s.Manager().CreateClient(ctx, "CRM", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.Manager().IssueOnce(ctx, "one", keys.IssueRequest{ClientID: client.ID, Name: "CRM", Scopes: client.Scopes})
	if err != nil {
		t.Fatal(err)
	}
	f.job = servicekeys.Job{OperationID: "switch-client", CredentialID: old.Receipt.Credential.ID, Generation: 1}
	return ctx, s, old
}

func TestDeliveryNeverEscapesAnUncommittedTransaction(t *testing.T) {
	t.Parallel()
	f := &fixture{policy: keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: time.Minute}}
	ctx, s, _ := setup(t, f)
	stop := errors.New("rollback")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if _, err := s.Dispatch(tx, f.job); !errors.Is(err, keys.ErrConflict) {
			t.Errorf("dispatch inside transaction: %v", err)
		}
		if err := s.Tick(tx); !errors.Is(err, keys.ErrConflict) {
			t.Errorf("tick inside transaction: %v", err)
		}
		result, err := s.Rotate(tx, f.job)
		if err != nil {
			return err
		}
		if _, err = s.Confirm(tx, f.job.OperationID, result.Receipt.Version.ID); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) || f.deliveries != 0 || len(f.events) != 0 {
		t.Fatalf("rolled-back actions escaped: %v, deliveries=%d, events=%v", err, f.deliveries, f.events)
	}
	if err = s.Tick(ctx); err != nil || f.deliveries != 1 || len(f.events) != 2 {
		t.Fatalf("new attempt: %v %v", err, f.events)
	}
}

func TestConfirmationCannotBeDisabledByAnEmptyPlan(t *testing.T) {
	t.Parallel()
	f := &fixture{}
	ctx, s, old := setup(t, f)
	f.policy = keystore.Policy{Strategy: keystore.OnIssue, Confirmation: keystore.Explicit}
	if _, err := s.Rotate(ctx, f.job); !errors.Is(err, keys.ErrInvalid) {
		t.Errorf("missing explicit confirmation timeout: %v", err)
	}
	f.policy = keystore.Policy{}
	f.job.OperationID = "defaults"
	if _, err := s.Rotate(ctx, f.job); err != nil {
		t.Fatal(err)
	}
	if r, err := f.store.Rotation(ctx, f.job.OperationID); err != nil || r.State != keystore.Waiting ||
		r.Policy.Confirmation != keystore.Explicit || r.Policy.Timeout != 24*time.Hour {
		t.Fatalf("unsafe default: %v %v", r, err)
	}
	if _, err := s.Manager().Authenticate(ctx, old.Issued.Token); err != nil {
		t.Fatal(err)
	}
}

func TestLateDeliveryAndLostReply(t *testing.T) {
	t.Parallel()
	f := &fixture{policy: keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: time.Minute, Fallback: keystore.Rollback}}
	ctx, s, old := setup(t, f)
	if err := s.Tick(ctx); !errors.Is(err, servicekeys.ErrDelivery) {
		t.Fatal("expected late delivery rejection", err)
	}
	if _, err := s.Manager().Authenticate(ctx, f.secret); !errors.Is(err, keys.ErrUnauthorized) {
		t.Fatal("late key authorized", err)
	}
	// Reconcile the old operation even if the policy provider has disappeared.
	f.policyErr = keys.ErrUnavailable
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if f.deliveries != 1 || len(f.events) != 3 || f.events[0].Kind != servicekeys.Rotated ||
		f.events[1].Kind != servicekeys.DeliveryFailed || f.events[2].State != keystore.RolledBack {
		t.Fatalf("unexpected delivery or notification: %d %v", f.deliveries, f.events)
	}
	if _, err := s.Manager().Authenticate(ctx, old.Issued.Token); err != nil {
		t.Fatal("rollback lost old key", err)
	}
	f.job.Generation++
	if _, err := s.Rotate(ctx, f.job); !errors.Is(err, keys.ErrConflict) {
		t.Fatal("different replay accepted", err)
	}
}

func TestCustomDecisionScheduledOnce(t *testing.T) {
	t.Parallel()
	f := &fixture{policy: keystore.Policy{
		Strategy: keystore.OnConfirmation, Timeout: time.Minute, Fallback: keystore.Custom, Extension: time.Minute,
	}}
	ctx, s, old := setup(t, f)
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if f.deliveries != 1 || len(f.events) != 3 || f.events[1].Kind != servicekeys.Delivered ||
		f.events[2].State != keystore.Confirmed {
		t.Fatalf("expected one delivery and custom transition: %d %v", f.deliveries, f.events)
	}
	if _, err := s.Manager().Authenticate(ctx, old.Issued.Token); !errors.Is(err, keys.ErrUnauthorized) {
		t.Fatal("old key accepted", err)
	}
	if _, err := s.Manager().Authenticate(ctx, f.secret); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Tick(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
}

func TestRotationReplayOnlyReturnsReceipt(t *testing.T) {
	t.Parallel()
	f := &fixture{}
	ctx, s, _ := setup(t, f)
	first, err := s.Rotate(ctx, f.job)
	if err != nil || first.Issued == nil {
		t.Fatalf("initial rotation: %v", err)
	}
	req := keys.RotateRequest{CredentialID: f.job.CredentialID, ExpectedGeneration: f.job.Generation}
	conflict, err := s.Manager().RotateOnce(ctx, f.job.OperationID, req)
	if !errors.Is(err, keys.ErrConflict) || conflict.Issued != nil {
		t.Fatalf("omitted confirmation policy: %v", err)
	}
	f.policyErr = keys.ErrUnavailable
	rotation, err := f.store.Rotation(ctx, f.job.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := s.Manager().Operation(keystore.WithRotation(ctx, rotation.Policy), f.job.OperationID)
	if err != nil || !reflect.DeepEqual(receipt, first.Receipt) {
		t.Fatalf("receipt from stored policy: %v", err)
	}
	replay, err := s.Rotate(ctx, f.job)
	if err != nil || replay.Issued != nil || !reflect.DeepEqual(replay.Receipt, first.Receipt) || len(f.events) != 1 {
		t.Fatalf("expected original receipt only: %v", err)
	}
}

func TestStoreClockEnforcesExpiry(t *testing.T) {
	t.Parallel()
	f := &fixture{}
	ctx, s, old := setup(t, f)
	f.now = old.Receipt.Version.ExpiresAt
	if _, err := s.Manager().Authenticate(ctx, old.Issued.Token); !errors.Is(err, keys.ErrUnauthorized) {
		t.Fatalf("expired at store time: %v", err)
	}
}
