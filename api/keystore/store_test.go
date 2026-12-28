package keystore_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assurrussa/api"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/api/keystore"
)

type fixture struct {
	*keystore.Store
	now    time.Time
	client api.Client
	cred   api.Credential
	old    api.SecretVersion
}

func setup(t *testing.T) (context.Context, *fixture) {
	t.Helper()
	ctx := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"})).Context()
	f := &fixture{now: time.Now().UTC()}
	var err error
	f.Store, err = keystore.New(keystore.Config{Prefix: "local_", Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	f.client = api.Client{ID: "Client", Scopes: []string{"read"}, CreatedAt: f.now}
	f.cred = api.Credential{ID: "Key", ClientID: f.client.ID, Generation: 1, Scopes: []string{"read"}, CreatedAt: f.now}
	f.old = api.SecretVersion{
		ID: "Version1", CredentialID: f.cred.ID, Generation: 1,
		CreatedAt: f.now, ExpiresAt: f.now.Add(time.Hour),
	}
	if err = f.CreateClient(ctx, f.client); err != nil {
		t.Fatal(err)
	}
	if err = f.Issue(ctx, f.cred, f.old); err != nil {
		t.Fatal(err)
	}
	return ctx, f
}

type migrationIndex struct {
	table, name string
	columns     []string
	unique      bool
}

func (idx migrationIndex) drop(t *testing.T, ctx context.Context) {
	t.Helper()
	if err := schema.Alter(ctx, idx.table, func(b *schema.Blueprint) {
		if idx.unique {
			b.DropUnique(idx.name)
		} else {
			b.DropIndex(idx.name)
		}
	}); err != nil {
		t.Fatalf("drop %s: %v", idx.name, err)
	}
	if exists, err := schema.HasIndex(ctx, idx.table, idx.name); err != nil || exists {
		t.Fatalf("index %s still present: %v", idx.name, err)
	}
}

func TestMigrationRestoresMissingIndexes(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	receipt, ok, err := f.rotate(ctx, keystore.Policy{Timeout: time.Minute}, "before-interruption")
	if err != nil || !ok {
		t.Fatalf("prepare operation: %v", err)
	}
	indexes := []migrationIndex{
		{"local_service_credentials", "local_svc_creds_idx", []string{"client_id", "id"}, false},
		{"local_service_operations", "local_svc_version_uq", []string{"version_id"}, true},
		{"local_service_operations", "local_svc_pending_idx", []string{"state", "version_id"}, false},
		{"local_service_operations", "local_svc_by_cred_idx", []string{"credential_id", "state"}, false},
	}
	for _, idx := range indexes {
		idx.drop(t, ctx)
	}
	for range 2 {
		if err := f.Migration().Run(ctx); err != nil {
			t.Fatal(err)
		}
		for _, idx := range indexes {
			check := schema.HasIndex
			if idx.unique {
				check = schema.HasUnique
			}
			if ok, err := check(ctx, idx.table, idx.name); err != nil || !ok {
				t.Errorf("missing %s: %v", idx.name, err)
			}
			if ok, err := check(ctx, idx.table, idx.columns...); err != nil || !ok {
				t.Errorf("wrong %s columns: %v", idx.name, err)
			}
		}
	}
	r, err := f.PendingForCredential(ctx, f.cred.ID)
	if err != nil || r.OperationID != receipt.ID || r.VersionID != receipt.Version.ID {
		t.Fatalf("lost pending rotation: %v", err)
	}
	if _, err := f.Confirm(ctx, r.OperationID, r.VersionID, keystore.Host); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Lookup(ctx, r.VersionID); err != nil {
		t.Fatalf("lost key: %v", err)
	}
}

func TestGrantReadAndIsolation(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	if err := f.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.CreateClient(ctx, api.Client{ID: "client"}); err != nil {
		t.Fatal(err)
	}
	clients, err := f.Clients(ctx, "", 1)
	if err != nil || len(clients) != 1 || clients[0].ID != "Client" {
		t.Fatalf("clients: %v, %v", clients, err)
	}
	clients[0].Scopes[0] = "changed"
	clients, err = f.Clients(ctx, "Client", 10)
	if err != nil || len(clients) != 1 || clients[0].ID != "client" {
		t.Fatalf("cursor: %v, %v", clients, err)
	}
	grants, err := f.Credentials(ctx, "Client", "", 10)
	if err != nil || len(grants) != 1 || grants[0].ID != f.cred.ID {
		t.Fatalf("grants: %v, %v", grants, err)
	}
	grants[0].Scopes[0] = "changed"
	rec, err := f.Lookup(ctx, f.old.ID)
	if err != nil || rec.Credential.Scopes[0] != "read" || rec.Client.Scopes[0] != "read" {
		t.Fatalf("shared result: %v", err)
	}
	all, err := f.Snapshot(ctx)
	if err != nil || len(all) != 1 || all[f.old.ID].Credential.ID != f.cred.ID {
		t.Fatalf("snapshot: %d, %v", len(all), err)
	}
	if err := f.RevokeAll(ctx, "client", f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Lookup(ctx, f.old.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.RevokeAll(ctx, "Client", f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Lookup(ctx, f.old.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("revocation: %v", err)
	}
}

func (f *fixture) rotate(ctx context.Context, p keystore.Policy, op string) (api.OperationReceipt, bool, error) {
	spec := api.OperationSpec{ID: op, Fingerprint: [32]byte{1, 2, 3}}
	v := api.SecretVersion{
		ID: "Version2", CredentialID: f.cred.ID, Generation: 2,
		CreatedAt: f.now, ExpiresAt: f.now.Add(2 * time.Hour),
	}
	return f.RotateOnce(keystore.WithRotation(ctx, p), spec, f.cred.ID, 1, v, time.Hour, 30*time.Minute)
}

func TestCredentialPagesRespectSelectionAndTransaction(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	clients := []string{f.client.ID, "client"}
	if _, err := f.CredentialsForClients(ctx, clients, "", 501); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("unbounded credential pages: %v", err)
	}
	if _, err := f.PendingForCredentials(ctx, slices.Repeat([]string{f.cred.ID}, 1001)); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("unbounded pending lookup: %v", err)
	}
	rollback := errors.New("rollback")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if _, _, err := f.rotate(tx, keystore.Policy{}, "inside"); err != nil {
			return err
		}
		pages, err := f.CredentialsForClients(tx, clients, "", 10)
		if err != nil || len(pages[f.client.ID]) != 1 || pages[f.client.ID][0].Generation != 2 || len(pages["client"]) != 0 {
			t.Errorf("transactional credentials: %v, %v", pages, err)
		}
		pending, err := f.PendingForCredentials(tx, []string{f.cred.ID})
		if err != nil || pending[f.cred.ID].OperationID != "inside" {
			t.Errorf("transactional rotations: %v, %v", pending, err)
		}
		other, err := f.PendingForCredentials(tx, []string{"key"})
		if err != nil || len(other) != 0 {
			t.Errorf("rotation of an unselected credential: %v, %v", other, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	pending, err := f.PendingForCredentials(ctx, []string{f.cred.ID})
	if err != nil || len(pending) != 0 {
		t.Fatalf("rotation survived rollback: %v, %v", pending, err)
	}
}

func TestPolicyValidation(t *testing.T) {
	t.Parallel()
	for _, p := range []keystore.Policy{
		{Strategy: "other"},
		{Confirmation: "none"},
		{Fallback: "other"},
		{Strategy: keystore.OnConfirmation},
		{Timeout: -1},
		{Strategy: keystore.OnIssue, Confirmation: keystore.Explicit},
		{Strategy: keystore.OnIssue, Confirmation: keystore.Immediate, Timeout: time.Minute},
		{Strategy: keystore.OnConfirmation, Confirmation: keystore.Immediate},
		{Timeout: time.Hour},
		{Timeout: time.Minute, Extension: time.Minute},
		{Timeout: time.Minute, Fallback: keystore.Grace},
		{Timeout: time.Minute, Fallback: keystore.Custom, Extension: -1},
		{Timeout: math.MaxInt64, Fallback: keystore.Grace, Extension: 1},
		{Confirmation: keystore.Host},
	} {
		if err := p.Validate(time.Minute); !errors.Is(err, api.ErrInvalid) {
			t.Errorf("accepted %+v: %v", p, err)
		}
	}
	for _, prefix := range []string{"a-b", "1", "db.table", strings.Repeat("a", 40)} {
		if _, err := keystore.New(keystore.Config{Prefix: prefix}); !errors.Is(err, api.ErrInvalid) {
			t.Errorf("prefix %q: %v", prefix, err)
		}
	}
}

func TestWaitingVersionAndReplay(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	p := keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: time.Minute}
	op := strings.Repeat("x", 127) + "!"
	receipt, applied, err := f.rotate(ctx, p, op)
	if err != nil || !applied {
		t.Fatalf("rotate: %v %v", applied, err)
	}
	next := receipt.Version.ID
	pending, err := f.Pending(ctx, "", 1)
	if err != nil || len(pending) != 1 || pending[0].VersionID != next {
		t.Fatalf("pending: %+v, %v", pending, err)
	}
	if rest, err := f.Pending(ctx, next, 1); err != nil || len(rest) != 0 {
		t.Fatalf("cursor: %v, %v", rest, err)
	}
	if r, err := f.PendingForCredential(ctx, f.cred.ID); err != nil || r != pending[0] {
		t.Fatalf("pending: %+v, %v", r, err)
	}
	if r, err := f.RotationForVersion(ctx, next); err != nil || r != pending[0] {
		t.Fatalf("version: %+v, %v", r, err)
	}
	if _, err := f.RotationForVersion(ctx, f.old.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("initial: %v", err)
	}
	if _, _, err := f.rotate(ctx, keystore.Policy{}, op); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("changed policy: %v", err)
	}
	f.now = pending[0].HardDeadline
	if _, err := f.Lookup(ctx, next); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unconfirmed: %v", err)
	}
	if all, err := f.Snapshot(ctx); err != nil || len(all) != 1 || all[f.old.ID].Secret.ID != f.old.ID {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := f.PendingForCredential(ctx, f.cred.ID); err != nil {
		t.Fatalf("worker lost timeout: %v", err)
	}
	final, err := f.Confirm(ctx, op, next, keystore.Operator)
	if !errors.Is(err, api.ErrConflict) || final.State != keystore.RolledBack {
		t.Fatalf("late ack: %+v, %v", final, err)
	}
	if err := f.Revoke(ctx, f.cred.ID, f.now); err != nil {
		t.Fatal(err)
	}
	replay, applied, err := f.rotate(ctx, p, op)
	if err != nil || applied || replay.Fingerprint != receipt.Fingerprint || replay.Version.ID != next {
		t.Fatalf("receipt changed: %v %v", applied, err)
	}
}

func TestRotationIsAtomicWithHostAndDuplicateVersions(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	p := keystore.Policy{Timeout: time.Minute}
	hostErr := errors.New("host canceled")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if _, _, err := f.rotate(tx, p, "op"); err != nil {
			return err
		}
		if _, err := f.PendingForCredential(tx, f.cred.ID); err != nil {
			return err
		}
		return hostErr
	})
	if !errors.Is(err, hostErr) {
		t.Fatalf("unexpected host transaction failure: %v", err)
	}
	if _, err = f.Operation(ctx, "op"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("orphan receipt: %v", err)
	}
	if _, err = f.Lookup(ctx, "Version2"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("orphan version: %v", err)
	}
	duplicate := f.old
	duplicate.Generation = 2
	if _, err = f.Rotate(ctx, f.cred.ID, 1, duplicate, 0, f.now); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	original, err := f.Lookup(ctx, f.old.ID)
	if err != nil || original.Credential.Generation != 1 || original.Secret != f.old {
		t.Fatalf("failed write changed grant: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err = f.rotate(canceled, p, "op"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write: %v", err)
	}
	if _, applied, err := f.rotate(ctx, p, "op"); err != nil || !applied {
		t.Fatalf("retry: %v, %v", applied, err)
	}
}

func TestUnconfirmedVersionCannotOutliveOriginalTTL(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	p := keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: 2 * time.Hour}
	receipt, _, err := f.rotate(ctx, p, "op")
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.Rotation(ctx, "op")
	if err != nil || !r.Deadline.Equal(receipt.Version.ExpiresAt) || !r.HardDeadline.Equal(r.Deadline) {
		t.Fatalf("uncapped deadline: %+v, %v", r, err)
	}
	f.now = receipt.Version.ExpiresAt
	if _, err := f.Lookup(ctx, receipt.Version.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := f.Resolve(ctx, "op", receipt.Version.ID, keystore.Automatic); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Lookup(ctx, f.old.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("revived expired grant: %v", err)
	}
}

func TestOrdinaryAndPermanentRotations(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	cred := f.cred
	cred.ID = "permanent"
	v := api.SecretVersion{ID: "perm1", CredentialID: cred.ID, Generation: 1, NonExpiring: true}
	cred, v, err := f.IssueWithLifetime(ctx, cred, v, 0)
	if err != nil || !v.NonExpiring || !v.CreatedAt.Equal(f.now) {
		t.Fatalf("permanent issue: %v", err)
	}
	f.now = f.now.Add(time.Minute)
	next := v
	next.ID, next.Generation = "perm2", 2
	p := keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: time.Minute}
	spec := api.OperationSpec{ID: "perm-op"}
	receipt, applied, err := f.RotateOnce(keystore.WithRotation(ctx, p), spec, cred.ID, 1, next, 0, time.Minute)
	if err != nil || !applied || !receipt.Version.NonExpiring {
		t.Fatalf("rotate: %v", err)
	}
	if r, err := f.Lookup(ctx, next.ID); err != nil || r.Secret.NonExpiring {
		t.Fatalf("uncapped permanent candidate: %v", err)
	}
	if _, err = f.Confirm(ctx, spec.ID, next.ID, keystore.Host); err != nil {
		t.Fatal(err)
	}
	if r, err := f.Lookup(ctx, next.ID); err != nil || !r.Secret.NonExpiring {
		t.Fatalf("confirmed permanent: %v", err)
	}
	newest := v
	newest.ID, newest.Generation = "perm3", 3
	if _, _, err := f.RotateWithLifetime(ctx, cred.ID, 2, newest, 0, 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	if _, err = f.Lookup(ctx, v.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("extended older overlap: %v", err)
	}
	if _, err = f.Lookup(ctx, next.ID); err != nil {
		t.Fatalf("retired too soon: %v", err)
	}
	if _, err = f.Lookup(ctx, newest.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDeclinedIssueAndScopeReduction(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	c, v := f.cred, f.old
	c.Scopes = []string{"write"}
	c.ID, v.CredentialID, v.ID = "broader", "broader", "denied"
	spec := api.OperationSpec{ID: "issue", Fingerprint: [32]byte{2}}
	if _, _, err := f.IssueOnce(ctx, spec, c, v, time.Hour); !errors.Is(err, api.ErrForbidden) {
		t.Fatalf("exceeded scopes: %v", err)
	}
	if _, err := f.Operation(ctx, spec.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("failed operation receipt: %v", err)
	}
	if err := f.SetClientScopes(ctx, f.client.ID, []string{"write"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := f.IssueOnce(ctx, spec, c, v, time.Hour); err != nil || !ok {
		t.Fatalf("issue: %v, %v", ok, err)
	}
	if _, err := f.Rotation(ctx, spec.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("issue became rotation: %v", err)
	}
	spec.Fingerprint[0]++
	if _, _, err := f.IssueOnce(ctx, spec, c, v, time.Hour); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("changed replay: %v", err)
	}
	if err := f.SetClientBanned(ctx, f.client.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.rotate(ctx, keystore.Policy{}, "op"); !errors.Is(err, api.ErrForbidden) {
		t.Fatalf("banned: %v", err)
	}
}

func TestRotationReplayUsesEffectivePolicy(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	policy := keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: time.Minute}
	receipt, applied, err := f.rotate(ctx, policy, "waiting")
	if err != nil || !applied {
		t.Fatalf("initial rotation: %v %v", applied, err)
	}
	spec := api.OperationSpec{ID: receipt.ID, Fingerprint: receipt.Fingerprint}
	_, applied, err = f.RotateOnce(ctx, spec, f.cred.ID, 1, api.SecretVersion{}, time.Hour, 30*time.Minute)
	if !errors.Is(err, api.ErrConflict) || applied {
		t.Fatalf("omitted policy under write lock: %v %v", applied, err)
	}
	policy.Confirmation, policy.Fallback = keystore.Explicit, keystore.Rollback
	replay, err := f.Operation(keystore.WithRotation(ctx, policy), receipt.ID)
	if err != nil || replay.Version.ID != receipt.Version.ID {
		t.Fatalf("normalized policy: %v", err)
	}
}

func TestImmediateRotationAcceptsOmittedPolicy(t *testing.T) {
	t.Parallel()
	ctx, f := setup(t)
	receipt, applied, err := f.rotate(ctx, keystore.Policy{Confirmation: keystore.Immediate}, "immediate")
	if err != nil || !applied {
		t.Fatalf("initial rotation: %v %v", applied, err)
	}
	if replay, err := f.Operation(ctx, receipt.ID); err != nil || replay.Version.ID != receipt.Version.ID {
		t.Fatalf("ordinary rotation: %v", err)
	}
}
