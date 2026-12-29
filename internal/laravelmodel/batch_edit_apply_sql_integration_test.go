package laravelmodel_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
)

// Mandatory first test #3 + 100-row single-query preview + unchanged/tamper checks across SQLite/Postgres/MySQL.
func TestBatchEditDatabasesConcurrentOverlapAndSingleQueryPreview(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	resourceDatabases(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		var queries atomic.Int32
		conn, err := db.Open(db.Config{URL: dsn, Listener: func(context.Context, db.ExecutedQuery) { queries.Add(1) }}, driver)
		if err != nil {
			t.Fatalf("db.Open: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}}, laraveltest.Env(map[string]string{
			"DATABASE_URL": "sqlite:" + filepath.Join(t.TempDir(), "crypt-host.sqlite"),
			"APP_KEY":      crypt.GenerateKey(crypt.AES256CBC),
		}))
		ctx := withBatchConfirmCtx(t, conn.Context(app.Context()))
		seed100BatchPrices(t, ctx)

		compiled, err := laravelmodel.Compile(batchPriceDefinition(), batchPriceOptions(nil))
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		batch := asCap[laravelmodel.BatchEditable](t, compiled)

		assertBatchSingleQueryPreview(t, ctx, batch, &queries)
		assertBatchConcurrentOverlap(t, ctx, batch)
	})
}
