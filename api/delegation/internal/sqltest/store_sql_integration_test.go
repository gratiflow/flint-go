//go:build !flintfast

package sqltest_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/api/delegation"
	"github.com/gratiflow/flint-go/internal/panel"
)

type database struct {
	driver  db.Driver
	dialect db.Dialect
	url     string
}

func TestDelegationSQLDialects(t *testing.T) {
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
				url = "sqlite://" + filepath.Join(t.TempDir(), "oauth.sqlite")
			} else if url == "" {
				t.Skip("set " + tc.variable + " to a disposable database")
			}
			d := database{tc.driver, tc.dialect, url}
			t.Run("concurrent-exchange", d.concurrentExchange)
			t.Run("cross-host-revocation", d.revocation)
			t.Run("code-deadline", d.codeDeadline)
			if d.dialect == db.MySQL {
				t.Run("partial-ddl", d.partialDDL)
			}
		})
	}
}

type host struct {
	*delegation.Store
	app    *laraveltest.Client
	prefix string
}

func (d database) open(t *testing.T, prefix string) *host {
	t.Helper()
	if prefix == "" {
		prefix = fmt.Sprintf("ledger_%d_", time.Now().UnixNano())
	}
	s, err := delegation.NewStore(prefix)
	if err != nil {
		t.Fatal(err)
	}
	app := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "DATABASE_URL": d.url,
		}),
		Drivers: []db.Driver{d.driver}, Migrations: []db.Migration{s.Migration()},
	})
	if got := db.From(app.Context()).Dialect(); got != d.dialect {
		t.Fatalf("connected to %v, want %v", got, d.dialect)
	}
	app.Command("migrate --force").AssertSuccessful()
	return &host{s, app, prefix}
}

func hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (h *host) approve(t *testing.T, id string, now time.Time) delegation.Grant {
	t.Helper()
	g := delegation.Grant{
		Issuer: "https://issuer.test", Audience: "calendar", ClientID: id, CredentialID: "id-" + id,
		Owner: panel.Principal{Namespace: "sso", Subject: "User"}, Epoch: "current", Scopes: []string{"read"},
		ExpiresAt: now.Add(time.Minute),
	}
	in := delegation.Intent{
		Grant: g, RedirectURI: "https://client.test/callback", State: "state", Challenge: "challenge", Registration: "current",
	}
	ctx := h.app.Context()
	if err := h.Begin(ctx, hash("request-"+id), in); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Decide(ctx, hash("request-"+id), g.Owner, hash("code-"+id), now, g.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	return g
}

func (d database) concurrentExchange(t *testing.T) {
	one := d.open(t, "")
	two := d.open(t, one.prefix)
	now := time.Now().UTC()
	one.approve(t, "client", now)
	start := make(chan struct{})
	results := make(chan error, 2)
	tokens := []string{hash("first-token"), hash("other-token")}
	for i, h := range []*host{one, two} {
		go func() {
			<-start
			_, err := h.Exchange(h.app.Context(), hash("code-client"), tokens[i], now, now.Add(time.Hour))
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, delegation.ErrInvalidGrant) {
		t.Fatalf("expected exactly one exchange and one replay: %v, %v", first, second)
	}
	for _, token := range tokens {
		if _, err := two.Token(two.app.Context(), token, now); !errors.Is(err, delegation.ErrInvalidGrant) {
			t.Fatalf("replayed token remained usable: %v", err)
		}
	}
	if n, err := one.Prune(one.app.Context(), now.Add(time.Hour), 1); n != 1 || err != nil {
		t.Fatalf("prune got %d: %v", n, err)
	}
}

func (d database) revocation(t *testing.T) {
	writer := d.open(t, "")
	now := time.Now().UTC()
	var grant delegation.Grant
	for _, id := range []string{"app", "App"} {
		grant = writer.approve(t, id, now)
		if _, err := writer.Exchange(writer.app.Context(), hash("code-"+id), hash("token-"+id), now, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	reader := d.open(t, writer.prefix)
	ctx := reader.app.Context()
	revoke := func() error {
		return writer.Revoke(writer.app.Context(), grant.Issuer, grant.Audience, grant.Owner, grant.ClientID)
	}
	if _, err := reader.Token(ctx, hash("token-App"), now); err != nil {
		t.Fatal(err)
	}
	if d.dialect == db.SQLite {
		if err := revoke(); err != nil {
			t.Fatal(err)
		}
	} else {
		d.olderSnapshot(t, reader, revoke, now)
	}
	if _, err := reader.Token(ctx, hash("token-App"), now); !errors.Is(err, delegation.ErrInvalidGrant) {
		t.Fatalf("revoked token remained active: %v", err)
	}
	grants, err := reader.Grants(ctx, grant.Issuer, grant.Audience, grant.Owner, now)
	if err != nil || len(grants) != 1 || grants[0].ClientID != "app" {
		t.Fatalf("revocation did not preserve the case-distinct client: %v", err)
	}
}

// Establish an older repeatable-read snapshot before the other host revokes.
// MySQL must see current data. PostgreSQL may reject the locking read instead.
func (d database) olderSnapshot(t *testing.T, h *host, revoke func() error, now time.Time) {
	t.Helper()
	var serializationFailure bool
	err := db.Transaction(h.app.Context(), func(tx context.Context) error {
		if d.dialect == db.Postgres {
			if _, err := db.Exec(tx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
				return err
			}
		}
		exists, err := db.Table(h.prefix + "oauth_intents").Exists(tx)
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("missing committed authorization")
		}
		if err := revoke(); err != nil {
			return err
		}
		_, err = h.Token(tx, hash("token-App"), now)
		if err == nil {
			return errors.New("stale snapshot accepted a revoked token")
		}
		if errors.Is(err, delegation.ErrInvalidGrant) {
			return nil
		}
		if query, ok := errors.AsType[*db.QueryError](err); ok {
			serializationFailure = d.dialect == db.Postgres && query.Code == "40001"
		}
		return err
	})
	if err != nil && !serializationFailure {
		t.Fatal(err)
	}
}

func (d database) partialDDL(t *testing.T) {
	h := d.open(t, "")
	ctx := h.app.Context()
	table, index := h.prefix+"oauth_intents", h.prefix+"oauth_code_uq"
	if err := schema.Alter(ctx, table, func(b *schema.Blueprint) { b.DropUnique(index) }); err != nil {
		t.Fatal(err)
	}
	if ok, err := schema.HasUnique(ctx, table, index); err != nil || ok {
		t.Fatalf("could not simulate partial DDL: %v", err)
	}
	if err := h.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := schema.HasUnique(ctx, table, "code_digest"); err != nil || !ok {
		t.Fatalf("code uniqueness was not restored: %v", err)
	}
}

func (d database) codeDeadline(t *testing.T) {
	h := d.open(t, "")
	ctx := h.app.Context()
	now := time.Now().UTC().Truncate(time.Second)
	g := h.approve(t, "issued", now)
	h.approve(t, "pending", now)
	code, token := hash("code-issued"), hash("issued")
	until := now.Add(time.Hour)
	if _, err := h.Exchange(ctx, code, token, now, until); err != nil {
		t.Fatal(err)
	}
	_, err := h.Exchange(ctx, hash("code-pending"), hash("other"), g.ExpiresAt, until)
	if !errors.Is(err, delegation.ErrInvalidGrant) {
		t.Fatalf("late first exchange: %v", err)
	}
	if _, err := h.Token(ctx, token, g.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Exchange(ctx, code, hash("again"), g.ExpiresAt, until); !errors.Is(err, delegation.ErrInvalidGrant) {
		t.Fatalf("repeated exchange: %v", err)
	}
	if _, err := h.Token(ctx, token, g.ExpiresAt); !errors.Is(err, delegation.ErrInvalidGrant) {
		t.Fatalf("expected revocation: %v", err)
	}
}
