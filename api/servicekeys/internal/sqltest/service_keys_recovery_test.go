//go:build !flintfast

package sqltest_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/assurrussa/api"

	"github.com/gratiflow/flint-go/api/keystore"
)

func (d keyDatabase) testRestart(t *testing.T, strategy keystore.Strategy) {
	t.Helper()
	policy := keystore.Policy{Strategy: strategy, Timeout: keyTimeout, Confirmation: keystore.Host}
	var old, next api.OperationResult
	// The subtest cleanup closes the service and the Laravel application.
	if !t.Run("before-restart", func(t *testing.T) {
		h := d.open(t)
		old = h.issue(t, time.Hour)
		next = h.rotate(t, old, policy)
		h.checkReplay(t, old, next, policy)
	}) || next.Issued == nil {
		t.Fatal("a committed rotation is required before restarting the application")
	}
	h := d.open(t)
	ctx := h.app.Context()
	r := h.rotation(t, next.Receipt.ID, keystore.Waiting)
	h.now = r.StartedAt.Add(time.Minute)
	h.checkReplay(t, old, next, policy)
	h.allowed(t, next, r.HardDeadline)
	h.allowed(t, old, old.Issued.ExpiresAt)
	if _, err := h.store.Confirm(ctx, r.OperationID, r.VersionID, keystore.Host); err != nil {
		t.Fatal(err)
	}
	h.rotation(t, r.OperationID, keystore.Confirmed)
	h.checkDecision(t, old, next, keystore.Confirmed)
	h.checkReplay(t, old, next, policy)
}

func (h *keyHost) checkReplay(t *testing.T, old, next api.OperationResult, policy keystore.Policy) {
	t.Helper()
	ctx := h.app.Context()
	issue, err := h.IssueOnce(ctx, old.Receipt.ID, keyIssue(old.Receipt.Credential.ClientID, time.Hour))
	if err != nil || issue.Issued != nil || !reflect.DeepEqual(issue.Receipt, old.Receipt) {
		t.Fatalf("issue replay did not return only the original receipt: %v", err)
	}
	req := keyRotation(old)
	rotation, err := h.RotateOnce(keystore.WithRotation(ctx, policy), next.Receipt.ID, req)
	if err != nil || rotation.Issued != nil || !reflect.DeepEqual(rotation.Receipt, next.Receipt) {
		t.Fatalf("rotation replay did not return only the original receipt: %v", err)
	}
	changed := policy
	changed.Timeout += time.Minute
	if _, err := h.RotateOnce(keystore.WithRotation(ctx, changed), next.Receipt.ID, req); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("operation ID reused with a different confirmation timeout: %v", err)
	}
	req.TTL += time.Minute
	if _, err := h.RotateOnce(keystore.WithRotation(ctx, policy), next.Receipt.ID, req); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("operation ID reused with a different lifetime: %v", err)
	}
}

func (d keyDatabase) testRevoke(t *testing.T, strategy keystore.Strategy) {
	t.Helper()
	h := d.open(t)
	ctx := h.app.Context()
	policy := keystore.Policy{Strategy: strategy, Timeout: keyTimeout}
	old := h.issue(t, time.Hour)
	client := old.Receipt.Credential.ClientID
	other, err := h.IssueOnce(ctx, "other-"+client, keyIssue(client, time.Hour))
	if err != nil || other.Issued == nil {
		t.Fatalf("second credential: %v", err)
	}
	next := h.rotate(t, old, policy)
	if err := h.Revoke(ctx, old.Receipt.Credential.ID); err != nil {
		t.Fatal(err)
	}
	h.checkRevoked(t, old, next)
	h.checkReplay(t, old, next, policy)
	h.allowed(t, other, other.Issued.ExpiresAt)
	pending := h.rotate(t, other, policy)
	if err := h.SetClientBanned(ctx, client, true); err != nil {
		t.Fatal(err)
	}
	h.checkRevoked(t, other, pending)
	if err := h.SetClientBanned(ctx, client, false); err != nil {
		t.Fatal(err)
	}
	h.checkRevoked(t, old, next)
	h.denied(t, pending.Issued.Token)
	h.allowed(t, other, other.Issued.ExpiresAt)
	if err := h.RevokeAll(ctx, client); err != nil {
		t.Fatal(err)
	}
	h.denied(t, other.Issued.Token)
}

func (h *keyHost) checkRevoked(t *testing.T, old, next api.OperationResult) {
	t.Helper()
	_, err := h.store.Confirm(h.app.Context(), next.Receipt.ID, next.Receipt.Version.ID, keystore.Operator)
	if !errors.Is(err, api.ErrConflict) {
		t.Fatalf("confirmation after revocation: %v", err)
	}
	h.rotation(t, next.Receipt.ID, keystore.Revoked)
	h.denied(t, old.Issued.Token)
	h.denied(t, next.Issued.Token)
}

func (d keyDatabase) testConcurrentRotations(t *testing.T, retry bool) {
	t.Helper()
	first, second := d.open(t), d.open(t)
	old := first.issue(t, time.Hour)
	second.now = first.now
	type result struct {
		id        string
		operation api.OperationResult
		err       error
	}
	policy := keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: keyTimeout}
	results := make(chan result, 2)
	start := make(chan struct{})
	ids := []string{"sync-" + old.Receipt.Version.ID, "worker-" + old.Receipt.Version.ID}
	if retry {
		ids[1] = ids[0]
	}
	for i, host := range []*keyHost{first, second} {
		ctx := keystore.WithRotation(host.app.Context(), policy)
		go func() {
			<-start
			id := ids[i]
			op, err := host.RotateOnce(ctx, id, keyRotation(old))
			results <- result{id, op, err}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.operation.Issued == nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || winner.operation.Issued == nil || loser.operation.Issued != nil {
		t.Fatalf("expected exactly one issued secret: %v, %v", winner.err, loser.err)
	}
	if retry {
		if loser.err != nil || !reflect.DeepEqual(loser.operation.Receipt, winner.operation.Receipt) {
			t.Fatalf("unexpected concurrent replay: %v", loser.err)
		}
	} else if !errors.Is(loser.err, api.ErrConflict) {
		t.Fatalf("expected concurrent rotation conflict: %v", loser.err)
	} else if _, err := first.Operation(first.app.Context(), loser.id); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unexpected receipt after rejected rotation: %v", err)
	}
	r := second.rotation(t, winner.id, keystore.Waiting)
	if r.VersionID != winner.operation.Receipt.Version.ID || r.PreviousID != old.Receipt.Version.ID {
		t.Fatalf("winning rotation does not match its receipt: %+v", r)
	}
	second.allowed(t, winner.operation, r.HardDeadline)
	// A failed handoff must leave the original credential usable.
	if _, err := second.store.Resolve(second.app.Context(), winner.id, r.VersionID, keystore.Cancel); err != nil {
		t.Fatal(err)
	}
	first.checkDecision(t, old, winner.operation, keystore.RolledBack)
	if _, err := first.Rotate(first.app.Context(), keyRotation(old)); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("stale generation accepted after rollback: %v", err)
	}
}

func (d keyDatabase) testConcurrentDecision(t *testing.T) {
	host, worker := d.open(t), d.open(t)
	old := host.issue(t, time.Hour)
	next := host.rotate(t, old, keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: keyTimeout})
	r := worker.rotation(t, next.Receipt.ID, keystore.Waiting)
	// Each contender is eligible when it acquires the lock. The winner must
	// determine both the persistent outcome and which version survives.
	host.now = r.Deadline.Add(-time.Second)
	worker.now = r.Deadline
	hostCtx, workerCtx := host.app.Context(), worker.app.Context()
	start := make(chan struct{})
	var confirmed, resolved keystore.Rotation
	var confirmErr, resolveErr error
	done := make(chan struct{})
	go func() {
		<-start
		confirmed, confirmErr = host.store.Confirm(hostCtx, r.OperationID, r.VersionID, keystore.Host)
		close(done)
	}()
	close(start)
	resolved, resolveErr = worker.store.Resolve(workerCtx, r.OperationID, r.VersionID, keystore.Automatic)
	<-done
	want := keystore.Confirmed
	if errors.Is(confirmErr, api.ErrConflict) {
		want = keystore.RolledBack
	} else if confirmErr != nil || confirmed.State != keystore.Confirmed || !confirmed.FinishedAt.Equal(host.now) {
		t.Fatalf("unexpected confirmation result: %+v, %v", confirmed, confirmErr)
	}
	if resolveErr != nil || resolved.State != want {
		t.Fatalf("competing timeout disagrees with confirmation: %+v, %v", resolved, resolveErr)
	}
	persisted := host.rotation(t, r.OperationID, want)
	if !reflect.DeepEqual(persisted, resolved) {
		t.Fatal("the committed decision differs from the observed timeout result")
	}
	worker.checkDecision(t, old, next, want)
}
