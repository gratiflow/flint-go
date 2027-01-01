//go:build !flintfast

package authhub_test

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	browser "github.com/assurrussa/gossoclient"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"

	"github.com/gratiflow/flint-go/integrations/authhub"
)

func TestProviderStoreMigrations(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	for _, tc := range []struct {
		name   string
		env    string
		driver db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_ADMIN_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_ADMIN_MYSQL_URL", mysql.Driver},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dsn := "sqlite:" + filepath.Join(t.TempDir(), "sso.sqlite")
			if tc.env != "" {
				dsn = os.Getenv(tc.env)
				if dsn == "" {
					t.Skip("set " + tc.env + " to a disposable database")
				}
			}
			checkNamedStores(t, dsn, tc.driver, tc.name)
			checkStoreMigrations(t, dsn, tc.driver)
		})
	}
}

func checkStoreMigrations(t *testing.T, dsn string, driver db.Driver) {
	t.Helper()
	database, err := db.Open(db.Config{URL: dsn}, driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	p := authhub.New(authhub.Config{})
	migrations := p.Migrations()
	// Scope the migration-journal entry to the probe. The SDK schema keeps its real names.
	for i := range migrations {
		migrations[i].Name += "_test_" + strings.ToLower(rand.Text()[:12])
	}
	migrator := db.Migrator{DB: database, Migrations: migrations}
	if applied, err := migrator.Migrate(t.Context()); err != nil || applied != len(migrations) {
		t.Fatalf("fresh migration: applied=%d err=%v", applied, err)
	}
	if applied, err := migrator.Migrate(t.Context()); err != nil || applied != 0 {
		t.Fatalf("repeated migration: applied=%d err=%v", applied, err)
	}
	pool := database.Writer().Pool()
	switch database.Dialect() {
	case db.SQLite:
		_, err = browser.NewSQLiteStore(t.Context(), pool)
	case db.Postgres:
		_, err = browser.NewPostgresStore(t.Context(), pool)
	case db.MySQL:
		_, err = browser.NewMySQLStore(t.Context(), pool)
	default:
		t.Fatalf("unexpected dialect %v", database.Dialect())
	}
	if err != nil {
		t.Fatalf("published SDK could not open migrated store: %v", err)
	}
}

func TestProviderPostgresSchema(t *testing.T) {
	for _, scenario := range []string{"isolated", "collision", "rollback", "restore_error"} {
		t.Run(scenario, func(t *testing.T) {
			dsn := os.Getenv("FLINT_TEST_ADMIN_POSTGRES_URL")
			if testing.Short() || dsn == "" {
				t.Skip("requires a disposable PostgreSQL database")
			}
			checkPostgresSchema(t, dsn, scenario)
		})
	}
}

func openPostgresHost(t *testing.T, dsn, host string, listener db.Listener) *db.DB {
	t.Helper()
	// Each connection, including the migrator's lock connection, starts with
	// the same non-default path.
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	params := u.Query()
	params.Set("search_path", host)
	u.RawQuery = params.Encode()
	conn, err := db.Open(db.Config{URL: u.String(), MaxConnections: 2, Listener: listener}, postgres.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func checkPostgresSchema(t *testing.T, dsn, scenario string) {
	t.Helper()
	// Keep both journals private to this test.
	suffix := rand.Text()[:12]
	host := `"App's-` + suffix + `"`
	schema := "SSO_" + suffix
	store := `"` + schema + `"`
	migrations, listener := postgresStoreProbe(t, schema, host, scenario == "restore_error")
	conn := openPostgresHost(t, dsn, host, listener)
	ctx := conn.Context(t.Context())
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + host)
	switch scenario {
	case "collision":
		exec("CREATE SCHEMA " + store)
		exec("CREATE TABLE " + store + ".migrations (migration text, batch integer)")
		exec("INSERT INTO " + store + ".migrations VALUES ('existing_migration', 42)")
	case "rollback":
		// The SDK creates sessions before it indexes logins.expires_at.
		exec("CREATE SCHEMA " + store)
		exec("CREATE TABLE " + store + ".sso_example_logins (dummy integer)")
	}

	migrator := db.Migrator{DB: conn, Migrations: migrations}
	if scenario == "rollback" || scenario == "restore_error" {
		wantErr := "cannot migrate OIDC store"
		if scenario == "restore_error" {
			wantErr = "cannot restore PostgreSQL search path"
		}
		applied, err := migrator.Migrate(ctx)
		if applied != 0 || err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("expected %q: applied=%d err=%v", wantErr, applied, err)
		}
		checkSQLCount(t, ctx, 0, "SELECT count(*) FROM "+host+".migrations")
		if scenario == "restore_error" {
			checkSQLCount(t, ctx, 0, "SELECT count(*) FROM information_schema.schemata WHERE schema_name = ?", schema)
		} else {
			checkSQLCount(t, ctx, 0, `SELECT count(*) FROM information_schema.tables
				WHERE table_schema = ? AND table_name = 'sso_example_sessions'`, schema)
			exec("ALTER TABLE " + store + ".sso_example_logins RENAME TO original_logins")
		}
	}
	for _, want := range []int{1, 0} {
		if applied, err := migrator.Migrate(ctx); err != nil || applied != want {
			t.Fatalf("applied=%d want=%d err=%v", applied, want, err)
		}
		checkSQLCount(t, ctx, 1, "SELECT count(*) FROM "+host+".migrations WHERE migration = ?", migrations[0].Name)
		if scenario == "collision" {
			checkSQLCount(t, ctx, 1, "SELECT count(*) FROM "+store+".migrations")
			checkSQLCount(t, ctx, 1, "SELECT count(*) FROM "+store+".migrations WHERE migration = 'existing_migration' AND batch = 42")
		}
	}
	if _, err := browser.NewPostgresStoreWithSchema(ctx, conn.Writer().Pool(), schema); err != nil {
		t.Fatal(err)
	}
	checkSQLCount(t, ctx, 0, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_name IN ('sso_example_sessions', 'sso_example_logins')`)
	migrator.Migrations = append(migrator.Migrations, db.Migration{Name: "after_authhub", Run: func(tx context.Context) error {
		_, err := db.Exec(tx, "CREATE TABLE after_authhub (id integer)")
		return err
	}})
	if applied, err := migrator.Migrate(ctx); err != nil || applied != 1 {
		t.Fatalf("next migration: applied=%d err=%v", applied, err)
	}
	checkSQLCount(t, ctx, 0, "SELECT count(*) FROM "+host+".after_authhub")
	checkPoolSearchPath(t, conn, host)
}

func postgresStoreProbe(t *testing.T, schema, host string, failRestore bool) ([]db.Migration, db.Listener) {
	t.Helper()
	migrations := authhub.New(authhub.Config{PostgresSchema: schema}).Migrations()
	if len(migrations) != 1 || migrations[0].Name != "2026_12_04_010009_flint_authhub_store" {
		t.Fatal("expected the original AuthHub store migration")
	}
	// Cancel only the nested migration after the SDK's last DDL statement.
	// The outer transaction must still be usable to check the rollback.
	type cancelAfterDDL struct{}
	listener := func(ctx context.Context, q db.ExecutedQuery) {
		cancel, ok := ctx.Value(cancelAfterDDL{}).(context.CancelFunc)
		if ok && strings.Contains(q.SQL, "sso_example_sessions_expiry") {
			cancel()
		}
	}
	run := migrations[0].Run
	migrations[0].Run = func(tx context.Context) error {
		// A caller can override the connection default in this transaction.
		path, err := db.SelectOne[string](tx, "SELECT pg_catalog.set_config('search_path', ?, true)", host+", pg_catalog")
		if err != nil {
			return err
		}
		ctx := tx
		if failRestore {
			failRestore = false
			child, cancel := context.WithCancel(tx)
			defer cancel()
			ctx = context.WithValue(child, cancelAfterDDL{}, cancel)
		}
		runErr := run(ctx)
		// After COMMIT even a leaked SET LOCAL would look correct.
		if got, err := db.SelectOne[string](tx, "SHOW search_path"); err != nil || got != path {
			t.Errorf("before recording migration: search_path=%q want %q err=%v", got, path, err)
		}
		return runErr
	}
	return migrations, listener
}

func checkPoolSearchPath(t *testing.T, conn *db.DB, host string) {
	t.Helper()
	// Hold both sessions until the check finishes. Restoring the path with
	// session scope would leak the caller's transaction-local override.
	pool := conn.Writer().Pool()
	limit := pool.Stats().MaxOpenConnections
	if limit != 2 {
		t.Fatalf("expected a two-connection pool, got MaxOpenConnections=%d", limit)
	}
	for range limit {
		session, err := pool.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		var got string
		if err := session.QueryRowContext(t.Context(), "SHOW search_path").Scan(&got); err != nil || got != host {
			t.Errorf("pooled connection: search_path=%q want %q err=%v", got, host, err)
		}
	}
}

func checkSQLCount(t *testing.T, ctx context.Context, want int, query string, args ...any) {
	t.Helper()
	if got, err := db.SelectOne[int](ctx, query, args...); err != nil || got != want {
		t.Errorf("%s: count=%d want=%d err=%v", query, got, want, err)
	}
}
