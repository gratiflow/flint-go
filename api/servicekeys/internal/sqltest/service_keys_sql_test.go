//go:build !flintfast

package sqltest_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/assurrussa/api"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/api/keystore"
)

const (
	keyRead    = "orders:read"
	keyWrite   = "orders:write"
	keyOverlap = 10 * time.Minute
	keyTimeout = 4 * time.Minute
)

type keyDatabase struct {
	driver  db.Driver
	dialect db.Dialect
	url     string
}

type keyHost struct {
	*api.Service
	store *keystore.Store
	app   *laraveltest.Client
	now   time.Time
}

func TestServiceKeysSQLDialects(t *testing.T) {
	withKeyDatabases(t, func(t *testing.T, database keyDatabase) {
		t.Helper()
		for _, strategy := range []keystore.Strategy{keystore.OnIssue, keystore.OnConfirmation} {
			t.Run(string(strategy), func(t *testing.T) {
				database.testConfirmations(t, strategy)
				database.testFallbacks(t, strategy)
				t.Run("restart", func(t *testing.T) { database.testRestart(t, strategy) })
				t.Run("revoke", func(t *testing.T) { database.testRevoke(t, strategy) })
			})
		}
		t.Run("scopes-and-expiry", database.testGrant)
		t.Run("immediate", database.testImmediate)
		t.Run("concurrent-rotations", func(t *testing.T) { database.testConcurrentRotations(t, false) })
		t.Run("concurrent-replay", func(t *testing.T) { database.testConcurrentRotations(t, true) })
		t.Run("confirmation-and-timeout", database.testConcurrentDecision)
		if database.dialect != db.SQLite {
			t.Run("older-snapshot", database.testOlderSnapshot)
		}
		if database.dialect == db.MySQL {
			t.Run("partial-ddl", database.testPartialDDL)
		}
	})
}

// Use a file for SQLite too: the two hosts must have separate connections
// and the same committed state after the first application has closed.
func withKeyDatabases(t *testing.T, run func(*testing.T, keyDatabase)) {
	t.Helper()
	for _, tc := range []struct {
		name, variable string
		driver         db.Driver
		dialect        db.Dialect
	}{
		{"sqlite", "", sqlite.Driver, db.SQLite},
		{"postgres", "FLINT_TEST_RESOURCE_POSTGRES_URL", postgres.Driver, db.Postgres},
		{"mysql", "FLINT_TEST_RESOURCE_MYSQL_URL", mysql.Driver, db.MySQL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := os.Getenv(tc.variable)
			if tc.dialect == db.SQLite {
				url = "sqlite://" + filepath.Join(t.TempDir(), "keys.sqlite")
			} else if url == "" {
				t.Skip("set " + tc.variable + " to a disposable database")
			}
			run(t, keyDatabase{tc.driver, tc.dialect, url})
		})
	}
}

func (d keyDatabase) open(t *testing.T) *keyHost {
	t.Helper()
	h := &keyHost{now: time.Now().UTC().Truncate(time.Second)}
	store, err := keystore.New(keystore.Config{Prefix: "keytest_", Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	h.store = store
	h.app = laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "DATABASE_URL": d.url,
		}),
		Drivers: []db.Driver{d.driver}, Migrations: []db.Migration{store.Migration()},
	})
	if got := db.From(h.app.Context()).Dialect(); got != d.dialect {
		t.Fatalf("connected to %v, want %v", got, d.dialect)
	}
	h.app.Command("migrate --force").AssertSuccessful()
	h.Service, err = api.New(store, api.Config{
		Scopes: []string{keyRead, keyWrite}, DefaultTTL: time.Hour, MaxTTL: 2 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := h.Start(h.app.Context()); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *keyHost) issue(t *testing.T, ttl time.Duration) api.OperationResult {
	t.Helper()
	ctx := h.app.Context()
	client, err := h.CreateClient(ctx, "warehouse", []string{keyRead, keyWrite})
	if err != nil {
		t.Fatal(err)
	}
	result, err := h.IssueOnce(ctx, "issue-"+client.ID, keyIssue(client.ID, ttl))
	if err != nil || result.Issued == nil || result.Issued.Token == "" {
		t.Fatalf("initial issue failed: %v", err)
	}
	return result
}

func keyIssue(client string, ttl time.Duration) api.IssueRequest {
	return api.IssueRequest{ClientID: client, Name: "sync", Scopes: []string{keyRead}, TTL: ttl}
}

func keyRotation(old api.OperationResult) api.RotateRequest {
	return api.RotateRequest{
		CredentialID: old.Receipt.Credential.ID, ExpectedGeneration: old.Receipt.Credential.Generation,
		GracePeriod: keyOverlap, TTL: time.Hour,
	}
}

func (h *keyHost) rotate(t *testing.T, old api.OperationResult, policy keystore.Policy) api.OperationResult {
	t.Helper()
	ctx := keystore.WithRotation(h.app.Context(), policy)
	op := "rotate-" + old.Receipt.Version.ID
	next, err := h.RotateOnce(ctx, op, keyRotation(old))
	if err != nil || next.Issued == nil || next.Issued.Token == "" || next.Issued.Token == old.Issued.Token {
		t.Fatalf("rotation failed to issue a new secret: %v", err)
	}
	r := h.rotation(t, op, keystore.Waiting)
	if r.VersionID != next.Receipt.Version.ID || r.PreviousID != old.Receipt.Version.ID ||
		r.CredentialID != old.Receipt.Credential.ID || r.ClientID != old.Receipt.Credential.ClientID ||
		!r.StartedAt.Equal(h.now) || r.Overlap != keyOverlap {
		t.Fatalf("wrong pending rotation: %+v", r)
	}
	return next
}

func (h *keyHost) rotation(t *testing.T, operation string, state keystore.State) keystore.Rotation {
	t.Helper()
	r, err := h.store.Rotation(h.app.Context(), operation)
	if err != nil || r.OperationID != operation || r.State != state {
		t.Fatalf("operation %s: got %s, want %s: %v", operation, r.State, state, err)
	}
	return r
}

func (h *keyHost) allowed(t *testing.T, result api.OperationResult, expiry time.Time) {
	t.Helper()
	details, err := h.AuthenticateDetails(h.app.Context(), result.Issued.Token, keyRead)
	if err != nil || details.Principal.ClientID != result.Receipt.Credential.ClientID ||
		details.Principal.CredentialID != result.Receipt.Credential.ID || !slices.Equal(details.Principal.Scopes, []string{keyRead}) ||
		details.SecretVersionID != result.Receipt.Version.ID || details.Generation != result.Receipt.Version.Generation ||
		!details.ExpiresAt.Equal(expiry) || details.NonExpiring {
		t.Fatalf("want active generation %d until %v, got %+v: %v", result.Receipt.Version.Generation, expiry, details, err)
	}
}

func (h *keyHost) denied(t *testing.T, token string) {
	t.Helper()
	if _, err := h.Authenticate(h.app.Context(), token); !errors.Is(err, api.ErrUnauthorized) {
		t.Fatalf("expected invalid credential, got %v", err)
	}
}

func (d keyDatabase) testGrant(t *testing.T) {
	h := d.open(t)
	ctx := h.app.Context()
	old := h.issue(t, 7*time.Minute)
	expiry := h.now.Add(7 * time.Minute)
	h.allowed(t, old, expiry)
	if _, err := h.Authenticate(ctx, old.Issued.Token, keyWrite); !errors.Is(err, api.ErrForbidden) {
		t.Fatalf("credential inherited a client-only scope: %v", err)
	}
	client := old.Receipt.Credential.ClientID
	if err := h.SetClientScopes(ctx, client, []string{keyWrite}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Authenticate(ctx, old.Issued.Token, keyRead); !errors.Is(err, api.ErrForbidden) {
		t.Fatalf("credential kept a removed scope: %v", err)
	}
	if err := h.SetClientScopes(ctx, client, []string{keyRead}); err != nil {
		t.Fatal(err)
	}
	next := h.rotate(t, old, keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: keyTimeout})
	if _, err := h.store.Confirm(ctx, next.Receipt.ID, next.Receipt.Version.ID, keystore.Host); err != nil {
		t.Fatal(err)
	}
	h.allowed(t, old, expiry)
	h.now = expiry
	h.denied(t, old.Issued.Token)
	h.allowed(t, next, next.Issued.ExpiresAt)
	h.now = next.Issued.ExpiresAt
	h.denied(t, next.Issued.Token)
}

func (d keyDatabase) testImmediate(t *testing.T) {
	h := d.open(t)
	old := h.issue(t, time.Hour)
	next, err := h.Rotate(h.app.Context(), keyRotation(old))
	if err != nil || next.Credential.Generation != old.Receipt.Credential.Generation+1 {
		t.Fatalf("ordinary rotation: %v", err)
	}
	h.allowed(t, old, h.now.Add(keyOverlap))
	h.now = h.now.Add(keyOverlap)
	h.denied(t, old.Issued.Token)
	if _, err := h.Authenticate(h.app.Context(), next.Token, keyRead); err != nil {
		t.Fatal(err)
	}
}

func (d keyDatabase) testOlderSnapshot(t *testing.T) {
	// PostgreSQL aborts a REPEATABLE READ transaction on a conflicting
	// locking read. Test each path in its own transaction.
	for _, check := range []struct {
		name string
		read func(context.Context, *keyHost, api.OperationResult) error
	}{
		{"lookup", func(tx context.Context, h *keyHost, old api.OperationResult) error {
			_, err := h.store.Lookup(tx, old.Receipt.Version.ID)
			if err == nil {
				return errors.New("lookup retained a disabled client")
			}
			if errors.Is(err, api.ErrNotFound) {
				return nil
			}
			return err
		}},
		{"snapshot", func(tx context.Context, h *keyHost, old api.OperationResult) error {
			snapshot, err := h.store.Snapshot(tx)
			if _, present := snapshot[old.Receipt.Version.ID]; present {
				return errors.New("snapshot retained a disabled client")
			}
			return err
		}},
		{"authenticate", func(tx context.Context, h *keyHost, old api.OperationResult) error {
			_, err := h.Authenticate(tx, old.Issued.Token, keyRead)
			if err == nil {
				return errors.New("authentication succeeded after client ban")
			}
			if errors.Is(err, api.ErrUnauthorized) {
				return nil
			}
			return err
		}},
	} {
		t.Run(check.name, func(t *testing.T) { d.checkAfterBan(t, check.read) })
	}
}

func (d keyDatabase) checkAfterBan(t *testing.T, read func(context.Context, *keyHost, api.OperationResult) error) {
	t.Helper()
	reader, writer := d.open(t), d.open(t)
	writerCtx := writer.app.Context()
	old := reader.issue(t, time.Hour)
	reader.allowed(t, old, old.Issued.ExpiresAt)
	// Establish the snapshot before another connection commits the ban.
	var serializationFailure bool
	err := db.Transaction(reader.app.Context(), func(tx context.Context) error {
		if d.dialect == db.Postgres {
			if _, err := db.Exec(tx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
				return err
			}
		}
		exists, err := db.Table("migrations").Exists(tx)
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("missing migration marker for the initial read")
		}
		if err := writer.SetClientBanned(writerCtx, old.Receipt.Credential.ClientID, true); err != nil {
			return err
		}
		err = read(tx, reader, old)
		if query, ok := errors.AsType[*db.QueryError](err); ok && d.dialect == db.Postgres {
			serializationFailure = query.Code == "40001"
		}
		return err
	})
	if err != nil && !serializationFailure {
		t.Fatal(err)
	}
	reader.denied(t, old.Issued.Token)
}

// MySQL can commit a table creation even when a later DDL statement fails.
// Remove the index only from a fresh installation owned by this subtest.
func (d keyDatabase) testPartialDDL(t *testing.T) {
	ctx := d.open(t).app.Context()
	prefix := fmt.Sprintf("repair_%d_", time.Now().UnixNano())
	store, err := keystore.New(keystore.Config{Prefix: prefix})
	if err != nil {
		t.Fatal(err)
	}
	migration := store.Migration()
	if err := migration.Run(ctx); err != nil {
		t.Fatal(err)
	}
	table := prefix + "service_operations"
	if err := schema.Alter(ctx, table, func(b *schema.Blueprint) {
		b.DropUnique(prefix + "svc_version_uq")
	}); err != nil {
		t.Fatal(err)
	}
	if ok, err := schema.HasUnique(ctx, table, "version_id"); err != nil || ok {
		t.Fatalf("failed to simulate partially committed DDL: %v", err)
	}
	if err := migration.Run(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"version_id", prefix + "svc_version_uq"} {
		if ok, err := schema.HasUnique(ctx, table, name); err != nil || !ok {
			t.Fatalf("migration failed to restore version uniqueness (%s): %v", name, err)
		}
	}
}

func (d keyDatabase) testConfirmations(t *testing.T, strategy keystore.Strategy) {
	t.Helper()
	for _, method := range []keystore.Method{keystore.Operator, keystore.Host, keystore.FirstSuccess} {
		t.Run(string(method), func(t *testing.T) {
			h := d.open(t)
			ctx := h.app.Context()
			old := h.issue(t, time.Hour)
			next := h.rotate(t, old, keystore.Policy{Strategy: strategy, Timeout: keyTimeout, Confirmation: method})
			op, version := next.Receipt.ID, next.Receipt.Version.ID
			if _, err := h.store.Confirm(ctx, op, old.Receipt.Version.ID, method); !errors.Is(err, api.ErrConflict) {
				t.Fatalf("wrong version: %v", err)
			}
			other := keystore.Host
			if method == other {
				other = keystore.Operator
			}
			if _, err := h.store.Confirm(ctx, op, version, other); !errors.Is(err, api.ErrForbidden) {
				t.Fatalf("wrong confirmation source: %v", err)
			}
			r := h.rotation(t, op, keystore.Waiting)
			h.allowed(t, next, r.HardDeadline)
			h.allowed(t, old, old.Issued.ExpiresAt)
			h.now = r.StartedAt.Add(time.Minute)
			confirmed, err := h.store.Confirm(ctx, op, version, method)
			if err != nil || confirmed.State != keystore.Confirmed || confirmed.ConfirmedBy != method ||
				!confirmed.FinishedAt.Equal(h.now) {
				t.Fatalf("confirmation: %+v, %v", confirmed, err)
			}
			expiry := r.StartedAt.Add(keyOverlap)
			if strategy == keystore.OnConfirmation {
				expiry = h.now.Add(keyOverlap)
			}
			h.now = h.now.Add(time.Minute)
			replay, err := h.store.Confirm(ctx, op, version, method)
			if err != nil || !replay.FinishedAt.Equal(confirmed.FinishedAt) {
				t.Fatalf("confirmation replay changed the transition: %+v, %v", replay, err)
			}
			h.now = expiry.Add(-time.Second)
			h.allowed(t, old, expiry)
			h.now = expiry
			h.denied(t, old.Issued.Token)
			h.allowed(t, next, next.Issued.ExpiresAt)
		})
	}
}

func (d keyDatabase) testFallbacks(t *testing.T, strategy keystore.Strategy) {
	t.Helper()
	for _, tc := range []struct {
		name     string
		fallback keystore.Fallback
		action   keystore.Decision
		want     keystore.State
	}{
		{"rollback", "", keystore.Automatic, keystore.RolledBack},
		{"grace-confirm", keystore.Grace, "", keystore.Confirmed},
		{"grace-expired", keystore.Grace, keystore.Automatic, keystore.RolledBack},
		{"custom-accept", keystore.Custom, keystore.Accept, keystore.Confirmed},
		{"custom-cancel", keystore.Custom, keystore.Cancel, keystore.RolledBack},
		{"custom-expired", keystore.Custom, keystore.Automatic, keystore.RolledBack},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := d.open(t)
			ctx := h.app.Context()
			old := h.issue(t, time.Hour)
			policy := keystore.Policy{Strategy: strategy, Timeout: keyTimeout, Fallback: tc.fallback}
			if tc.fallback != "" {
				policy.Extension = 2 * time.Minute
			}
			next := h.rotate(t, old, policy)
			op, version := next.Receipt.ID, next.Receipt.Version.ID
			r := h.rotation(t, op, keystore.Waiting)
			if !r.Deadline.Equal(h.now.Add(keyTimeout)) || !r.HardDeadline.Equal(r.Deadline.Add(policy.Extension)) {
				t.Fatalf("wrong confirmation window: %+v", r)
			}
			if policy.Extension > 0 {
				h.now = r.Deadline
				waiting, err := h.store.Resolve(ctx, op, version, keystore.Automatic)
				if err != nil || waiting.State != keystore.Waiting {
					t.Fatalf("extension was lost: %+v, %v", waiting, err)
				}
				h.now = h.now.Add(time.Minute)
			}
			if tc.action == keystore.Automatic {
				h.now = r.HardDeadline
				h.denied(t, next.Issued.Token)
			}
			var err error
			if tc.action == "" {
				_, err = h.store.Confirm(ctx, op, version, keystore.Host)
			} else {
				_, err = h.store.Resolve(ctx, op, version, tc.action)
			}
			if err != nil {
				t.Fatal(err)
			}
			h.rotation(t, op, tc.want)
			h.checkDecision(t, old, next, tc.want)
		})
	}
}

func (h *keyHost) checkDecision(t *testing.T, old, next api.OperationResult, want keystore.State) {
	t.Helper()
	if want == keystore.RolledBack {
		_, err := h.store.Confirm(h.app.Context(), next.Receipt.ID, next.Receipt.Version.ID, keystore.Host)
		if !errors.Is(err, api.ErrConflict) {
			t.Fatalf("confirmation after rollback: %v", err)
		}
	}
	h.now = next.Receipt.CommittedAt.Add(2 * keyOverlap)
	if want == keystore.Confirmed {
		h.denied(t, old.Issued.Token)
		h.allowed(t, next, next.Issued.ExpiresAt)
	} else {
		h.denied(t, next.Issued.Token)
		h.allowed(t, old, old.Issued.ExpiresAt)
	}
}
