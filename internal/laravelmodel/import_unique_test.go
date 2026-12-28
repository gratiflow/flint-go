package laravelmodel_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func bulkUniqueFixture(
	tb testing.TB, stored int, queries *int, authorize func(context.Context, resource.Operation, *importProduct) error,
) (context.Context, laravelmodel.Importable) {
	tb.Helper()
	conn, err := db.Open(db.Config{
		URL:      "sqlite:" + filepath.Join(tb.TempDir(), "unique.sqlite"),
		Listener: func(context.Context, db.ExecutedQuery) { *queries++ },
	}, sqlite.Driver)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = conn.Close() })
	ctx := conn.Context(tb.Context())
	if _, err := db.Exec(ctx, `CREATE TABLE import_products (
		id INTEGER PRIMARY KEY, name TEXT COLLATE NOCASE, code TEXT UNIQUE, price INTEGER
	)`); err != nil {
		tb.Fatal(err)
	}
	if _, err := db.Exec(ctx, `WITH RECURSIVE ids(n) AS (
		SELECT 1 UNION ALL SELECT n + 1 FROM ids WHERE n < ?
	) INSERT INTO import_products SELECT n, 'stored-' || n, 'key-' || n, n FROM ids`, stored); err != nil {
		tb.Fatal(err)
	}
	compiled, err := laravelmodel.Compile(resource.Definition[importProduct]{
		Key: "products", Title: "Products", Concurrency: resource.Concurrency{LastWriteWins: true},
		Fields: []resource.Field{
			fields.Text("name", "Name", fields.Editable()),
			fields.Text("code", "Code", fields.Editable()),
			fields.Integer("price", "Price", fields.Editable()),
		},
	}, laravelmodel.Options[importProduct]{
		Scope:     func(_ context.Context, q *model.Builder[importProduct]) *model.Builder[importProduct] { return q },
		Authorize: authorize,
		Import: laravelmodel.Import[importProduct]().Fields("name", "code", "price").
			MatchBy("code").Unique("name", "price").AllowCreate().AllowUpdate().
			Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		tb.Fatal(err)
	}
	return ctx, asCap[laravelmodel.Importable](tb, compiled)
}

func bulkUniqueCSV(n int) string {
	var csv strings.Builder
	_, _ = csv.WriteString("name,code,price\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&csv, "incoming-%d,new-%d,%d\n", i, i, 100000+i)
	}
	return csv.String()
}

func TestImportUniqueSharesTheScopeAcrossBatchesAndFields(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	t.Parallel()
	const stored = 2049
	visits := make(map[int64]int)
	var queries int
	ctx, c := bulkUniqueFixture(t, stored, &queries, func(_ context.Context, op resource.Operation, p *importProduct) error {
		if op == resource.List && p != nil && p.ID > 0 {
			visits[p.ID]++
		}
		return nil
	})
	preview, err := c.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A late file row conflicts with the last stored page by name (NOCASE)
	// and with the first by price. Report the fields in declaration order.
	queries = 0
	csv := bulkUniqueCSV(129) + "STORED-1,last,2049\n"
	p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
	if err != nil || p.Create != 129 || p.Conflicts != 1 || len(p.Errors) != 2 {
		t.Fatalf("got %d created, %d conflicts, %d errors, %v", p.Create, p.Conflicts, len(p.Errors), err)
	}
	for i, field := range []string{"name", "price"} {
		if e := p.Errors[i]; e.Number != 131 || e.Field != field || e.Code != "unique_conflict" {
			t.Fatalf("unexpected conflict: %+v", e)
		}
	}
	// Three match queries, five model pages, five text comparisons and
	// one file collation check. The integer field needs no comparison SQL.
	if queries < 1 || queries > 14 {
		t.Fatalf("got %d queries for a multi-page preview", queries)
	}
	for id := int64(1); id <= stored; id++ {
		if visits[id] != 1 {
			t.Fatalf("listed row %d %d times, want one visit across all batches and fields", id, visits[id])
		}
	}
}

func TestImportUniqueKeepsCheckingAfterAllMatches(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	t.Parallel()
	var queries int
	ctx, c := bulkUniqueFixture(t, 513, &queries, func(_ context.Context, op resource.Operation, row *importProduct) error {
		if op == resource.List && row != nil && row.ID == 1 {
			return resource.ErrForbidden
		}
		return nil
	})
	preview, err := c.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Both matches occur on the first page. A denial on the next page
	// must give the same response as it would for entirely fresh values.
	for _, csv := range []string{"name,code,price\nstored-513,new,513\n", bulkUniqueCSV(1)} {
		p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
		if !errors.Is(err, resource.ErrForbidden) || p.ErrorCount != 0 || p.Conflicts != 0 {
			t.Fatalf("expected only a denial, got %+v, %v", p, err)
		}
	}
}

func TestImportUniqueSeparatesNullFromEmptyText(t *testing.T) {
	t.Parallel()
	ctx := relationDB(t).Context(t.Context())
	setupBatchPriceTable(t, ctx)
	c, err := laravelmodel.Compile(resource.Definition[batchPrice]{
		Key: "prices", Title: "Prices", Concurrency: resource.Concurrency{LastWriteWins: true},
		Fields: []resource.Field{fields.Text("sku", "SKU", fields.Editable()), fields.Text("note", "Note", fields.Editable())},
	}, laravelmodel.Options[batchPrice]{
		Scope:     func(_ context.Context, q *model.Builder[batchPrice]) *model.Builder[batchPrice] { return q },
		Authorize: func(context.Context, resource.Operation, *batchPrice) error { return nil },
		BeforeSave: func(_ context.Context, _ resource.Operation, row *batchPrice) error {
			row.Note = nil
			return nil
		},
		Import: laravelmodel.Import[batchPrice]().Fields("sku", "note").MatchBy("sku").Unique("note").
			AllowCreate().Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := asCap[laravelmodel.Importable](t, c).PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const csv = "sku,note\nnew,clear\n"
	empty := ""
	for want, stored := range []*string{&empty, nil} {
		row := batchPrice{SKU: "old", Note: stored, EffDate: defaultEffDate(), Rate: mustRate("1.00")}
		if err := model.Create(ctx, &row); err != nil {
			t.Fatal(err)
		}
		p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
		if err != nil || p.Conflicts != want || p.Create != 1-want {
			t.Fatalf("stored NULL=%t, expected %d conflicts: %+v, %v", stored == nil, want, p, err)
		}
	}
}

func TestImportUniqueHandlesMultipleTextChunksAndOwners(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	t.Parallel()
	var queries int
	ctx, c := bulkUniqueFixture(t, 3, &queries, func(context.Context, resource.Operation, *importProduct) error { return nil })
	if _, err := db.Exec(ctx, "UPDATE import_products SET name = 'STORED-2' WHERE id = 3"); err != nil {
		t.Fatal(err)
	}
	preview, err := c.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Both updates keep their own names. Only the second has another
	// owner with a different spelling under the column's collation.
	csv := bulkUniqueCSV(2048) + "stored-1,key-1,50001\nstored-2,key-2,50002\n"
	queries = 0
	p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
	if err != nil || p.Create != 2048 || p.Update != 1 || p.Conflicts != 1 || len(p.Errors) != 1 ||
		p.Errors[0].Number != 2051 || p.Errors[0].Field != "name" || p.Errors[0].Code != "unique_conflict" {
		t.Fatalf("got %d creates, %d updates, %d conflicts, errors %v, %v", p.Create, p.Update, p.Conflicts, p.Errors, err)
	}
	// 33 match queries, one model page, two text chunks and one file check.
	if queries != 37 {
		t.Fatalf("got %d queries, want 37", queries)
	}
}

func BenchmarkImportUniquePreview(b *testing.B) {
	var visits, queries int
	ctx, c := bulkUniqueFixture(b, 10000, &queries, func(_ context.Context, op resource.Operation, p *importProduct) error {
		if op == resource.List && p != nil && p.ID > 0 {
			visits++
		}
		return nil
	})
	preview, err := c.PrepareImport(ctx)
	if err != nil {
		b.Fatal(err)
	}
	csv := bulkUniqueCSV(1000)
	queries = 0
	b.ReportAllocs()
	for b.Loop() {
		p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
		if err != nil || p.Create != 1000 || p.ErrorCount != 0 {
			b.Fatalf("got %d created, %d errors, %v", p.Create, p.ErrorCount, err)
		}
	}
	b.ReportMetric(float64(queries)/float64(b.N), "queries/op")
	b.ReportMetric(float64(visits)/float64(b.N), "visits/op")
}
