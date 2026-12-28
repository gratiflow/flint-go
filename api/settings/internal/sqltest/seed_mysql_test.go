//go:build !flintfast

package sqltest_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/settings"
	"github.com/gratiflow/flint-go/resource"
)

type seedPrefix struct{}

func (seedPrefix) TablePrefix() string { return "seedtest_" }

func seedManager(t *testing.T, prefix, sharedResource string, size int) *settings.Manager {
	t.Helper()
	cfg := settings.Config{
		Editable:  map[string][]string{},
		Authorize: func(context.Context, resource.Operation) error { return nil },
	}
	add := func(name, model string) {
		cfg.Publications = append(cfg.Publications, api.Publication{Name: name, Resource: model, List: []string{"name"}})
		cfg.Editable[name] = []string{settings.Disabled}
	}
	for i := range size {
		add(fmt.Sprintf("%s%02d", prefix, i), "articles")
	}
	if sharedResource != "" {
		add("shared", sharedResource)
		add("tail"+prefix, "articles")
	}
	m, err := settings.NewWithPrefix[seedPrefix](cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSeedConcurrentMySQL(t *testing.T) {
	url := os.Getenv("FLINT_TEST_RESOURCE_MYSQL_URL")
	if url == "" {
		t.Skip("set FLINT_TEST_RESOURCE_MYSQL_URL to a disposable database")
	}
	open := func(listener db.Listener) context.Context {
		return laraveltest.New(t, laravel.Options{
			Drivers: []db.Driver{mysql.Driver}, QueryListener: listener,
		}, laraveltest.Env(map[string]string{"DATABASE_URL": url})).Context()
	}
	const table = "seedtest_api_settings"
	ctx := open(nil)
	if db.From(ctx).Dialect() != db.MySQL {
		t.Fatal("expected MySQL")
	}
	tables := []string{table, "seedtest_api_grants"}
	for _, name := range tables {
		if exists, err := schema.HasTable(ctx, name); err != nil || exists {
			t.Fatalf("need unused table %s: %v", name, err)
		}
	}
	defer dropSeedTables(t, ctx, tables)
	first, second := seedManager(t, "a", "articles", 64), seedManager(t, "b", "articles", 64)
	if err := first.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}

	peer := open(nil)
	parallelSeed(t, ctx, peer, first, second)
	if n, err := db.Table(table).Count(ctx); err != nil || n != 131 {
		t.Fatalf("empty union: %d, %v", n, err)
	}
	if _, err := db.Table(table).WhereEq("publication", "shared").Delete(ctx); err != nil {
		t.Fatal(err)
	}
	// On an empty table InnoDB can choose a locking table scan, blocking
	// the second insert. Unrelated rows keep the lookup on the primary key.
	const existing = 1024
	if err := seedManager(t, "z", "", existing).Seed(ctx); err != nil {
		t.Fatal(err)
	}

	// The listener runs synchronously after the first batch's read. Commit
	// the other connection's overlapping second batch before resuming.
	var ran bool
	var secondErr error
	other := open(func(_ context.Context, q db.ExecutedQuery) {
		if !ran && strings.HasPrefix(strings.ToUpper(q.SQL), "SELECT") && strings.Contains(q.SQL, table) {
			ran = true
			secondErr = second.Seed(ctx)
		}
	})
	isolation, err := db.Select[string](other, "SELECT @@transaction_isolation")
	if err != nil || len(isolation) != 1 || isolation[0] != "REPEATABLE-READ" {
		t.Fatalf("need MySQL REPEATABLE READ for snapshot test, got %v, %v", isolation, err)
	}
	firstErr := first.Seed(other)
	if !ran || secondErr != nil || firstErr != nil {
		t.Fatalf("overlap ran=%t second=%v first=%v", ran, secondErr, firstErr)
	}

	out, err := first.Update(ctx, "shared", resource.UpdateCommand{Revision: "1", Values: map[string]any{settings.Disabled: true}})
	if err != nil || !out.Changed {
		t.Fatalf("edit: %v, %v", out, err)
	}
	parallelSeed(t, ctx, peer, first, first)
	if n, err := db.Table(table).Count(ctx); err != nil || n != existing+131 {
		t.Fatalf("union: %d, %v", n, err)
	}
	edited := db.Table(table).WhereEq("publication", "shared").WhereEq("revision", 2).WhereEq("disabled", true)
	if n, err := edited.Count(ctx); err != nil || n != 1 {
		t.Fatalf("preserved edit: %d, %v", n, err)
	}

	err = seedManager(t, "c", "products", 64).Seed(ctx)
	if err == nil || !strings.Contains(err.Error(), "does not match its declaration") {
		t.Fatalf("mismatch: %v", err)
	}
	if n, err := db.Table(table).Count(ctx); err != nil || n != existing+131 {
		t.Fatalf("partial seed: %d, %v", n, err)
	}
}

func dropSeedTables(t *testing.T, ctx context.Context, tables []string) {
	t.Helper()
	for _, name := range tables {
		if err := schema.DropIfExists(ctx, name); err != nil {
			t.Error(err)
		}
	}
}

func parallelSeed(t *testing.T, ctx, peer context.Context, left, right *settings.Manager) {
	t.Helper()
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		<-start
		done <- left.Seed(ctx)
	}()
	go func() {
		<-start
		done <- right.Seed(peer)
	}()
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Errorf("parallel seed: %v", err)
		}
	}
}
