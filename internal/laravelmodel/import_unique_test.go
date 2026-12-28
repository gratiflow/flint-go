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
	configure ...func(*laravelmodel.ImportOptions[importProduct]),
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
	opts := laravelmodel.Import[importProduct]().Fields("name", "code", "price").
		MatchBy("code").Unique("name", "price").AllowCreate().AllowUpdate().
		Authorize(func(context.Context) error { return nil })
	for _, configureImport := range configure {
		configureImport(opts)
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
		Import:    opts,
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

func TestImportUniqueReadsOnlyMatchingValues(t *testing.T) {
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
	// A late file row conflicts with the first record by name (NOCASE)
	// and with the last by price. Report the fields in declaration order.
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
	// Three match queries, two IN queries, a text comparison and a file check.
	if queries != 7 || len(visits) != 2 || visits[1] != 1 || visits[stored] != 1 {
		t.Fatalf("got %d queries and %d rows, want seven queries and only IDs 1 and %d", queries, len(visits), stored)
	}
	clear(visits)
	queries = 0
	csv = bulkUniqueCSV(129)
	p, err = preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
	if err != nil || p.Create != 129 || p.ErrorCount != 0 || len(visits) != 0 || queries != 6 {
		t.Fatalf("new values: %d queries, %d visits, %d creates, %d errors, %v", queries, len(visits), p.Create, p.ErrorCount, err)
	}
}

func TestImportUniqueAuthorizesOnlyCandidatesIncludingLaterPages(t *testing.T) {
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
	const csv = "name,code,price\nstored-513,new,513\n"
	req := func() importing.Request {
		return importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))}
	}
	if p, err := preview(req()); err != nil || p.Conflicts != 1 || len(p.Errors) != 2 {
		t.Fatalf("unrelated denial affected the two visible matches: %+v, %v", p, err)
	}
	// A non-unique legacy column can return more than a page for one input.
	// A later denial must still prevent a partial conflict report.
	if _, err := db.Exec(ctx, "UPDATE import_products SET name = 'stored-513'"); err != nil {
		t.Fatal(err)
	}
	if p, err := preview(req()); !errors.Is(err, resource.ErrForbidden) || p.ErrorCount != 0 || p.Conflicts != 0 {
		t.Fatalf("expected only a denial, got %+v, %v", p, err)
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
			if row.Note != nil && strings.HasPrefix(*row.Note, "clear") {
				row.Note = nil
			} else {
				note := "normalized"
				row.Note = &note
			}
			return nil
		},
		Import: laravelmodel.Import[batchPrice]().Fields("sku", "note").MatchBy("sku").Unique("note").
			AllowCreate().AllowUpdate().Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := asCap[laravelmodel.Importable](t, c).PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := func(csv string) importing.Request {
		return importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))}
	}
	empty := ""
	for want, stored := range []*string{&empty, nil} {
		row := batchPrice{SKU: fmt.Sprintf("old-%d", want), Note: stored, EffDate: defaultEffDate(), Rate: mustRate("1.00")}
		if err := model.Create(ctx, &row); err != nil {
			t.Fatal(err)
		}
		for _, sku := range []string{"new", "old-0"} {
			p, err := preview(data("sku,note\n" + sku + ",clear\n"))
			if err != nil || p.Conflicts != want || p.Create+p.Update != 1-want {
				t.Fatalf("sku %s, stored NULL=%t, expected %d conflicts: %+v, %v", sku, stored == nil, want, p, err)
			}
		}
	}
	for _, pair := range []string{"one,two", "clear1,clear2"} {
		first, second, _ := strings.Cut(pair, ",")
		p, err := preview(data("sku,note\nold-0," + first + "\nnew," + second + "\n"))
		if err != nil || p.Conflicts != 2 || len(p.Errors) < 2 {
			t.Fatalf("expected two conflicts after BeforeSave for %q: %+v, %v", pair, p, err)
		}
		duplicates := 0
		for _, problem := range p.Errors {
			if problem.Field == "note" && problem.Code == "duplicate_value" {
				duplicates++
			}
		}
		if duplicates != 2 {
			t.Fatalf("missing file duplicates for %q: %+v", pair, p.Errors)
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
	// 33 match queries, five IN chunks per field, one text comparison and one file check.
	if queries != 45 {
		t.Fatalf("got %d queries, want 45", queries)
	}
}

func TestImportUniqueResolverBatchesTypedValues(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	t.Parallel()
	var queries, calls int
	var options *laravelmodel.ImportOptions[importProduct]
	ctx, c := bulkUniqueFixture(t, 3, &queries,
		func(context.Context, resource.Operation, *importProduct) error { return nil },
		func(opts *laravelmodel.ImportOptions[importProduct]) {
			options = opts
			opts.UniqueResolver(func(ctx context.Context, field string, values []any) ([]string, error) {
				calls++
				switch field {
				case "name":
					if len(values) != 2 || values[0] != "STORED-1" || values[1] != "Fresh" {
						t.Fatalf("expected distinct names, got %v", values)
					}
					values[0] = "changed" // The handler cannot mutate Flint's comparisons.
					return []string{"1", "1"}, ctx.Err()
				case "price":
					if len(values) != 3 || values[1] != int64(3) {
						t.Fatalf("expected typed prices, got %v", values)
					}
					return []string{"3"}, ctx.Err()
				default:
					t.Fatalf("unexpected key %q", field)
					return nil, nil
				}
			})
		})
	// Registration freezes both callbacks.
	options.UniqueResolver(nil).UniqueScope(func(context.Context, *model.Builder[importProduct]) *model.Builder[importProduct] {
		return nil
	})
	preview, err := c.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const csv = "name,code,price\nSTORED-1,new,10\nFresh,other,3\nFresh,last,11\n"
	p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
	if err != nil || calls != 2 || p.Conflicts != 3 || len(p.Errors) != 4 ||
		p.Errors[0].Code != "unique_conflict" || p.Errors[0].Field != "name" ||
		p.Errors[1].Code != "unique_conflict" || p.Errors[1].Field != "price" {
		t.Fatalf("unexpected %d calls and errors %+v, %v", calls, p.Errors, err)
	}
}

func TestImportUniqueResolverIsolatesBatches(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	t.Parallel()
	var queries, calls int
	ctx, c := bulkUniqueFixture(t, 1, &queries,
		func(context.Context, resource.Operation, *importProduct) error { return nil },
		func(opts *laravelmodel.ImportOptions[importProduct]) {
			opts.Unique("price").UniqueResolver(func(ctx context.Context, _ string, values []any) ([]string, error) {
				calls++
				if len(values) == 512 {
					// A stale candidate now has the price in the second batch,
					// for which the host explicitly reports no candidates.
					return []string{"1"}, ctx.Err()
				}
				return []string{}, ctx.Err()
			})
		})
	preview, err := c.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	csv := bulkUniqueCSV(512) + "fresh,extra,1\n"
	p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
	if err != nil || calls != 2 || p.Create != 513 || p.Conflicts != 0 {
		t.Fatalf("calls %d, creates %d, conflicts %d, err %v", calls, p.Create, p.Conflicts, err)
	}
}

func TestImportUniqueRejectsFailedLookup(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	t.Parallel()
	unavailable := errors.New("index unavailable")
	for _, want := range []error{unavailable, resource.ErrInvalidQuery, resource.ErrForbidden, context.Canceled} {
		var queries int
		var cancel context.CancelFunc
		ctx, c := bulkUniqueFixture(t, 3, &queries,
			func(context.Context, resource.Operation, *importProduct) error { return nil },
			func(opts *laravelmodel.ImportOptions[importProduct]) {
				if errors.Is(want, resource.ErrForbidden) {
					opts.UniqueScope(func(context.Context, *model.Builder[importProduct]) *model.Builder[importProduct] {
						return nil
					})
					return
				}
				opts.UniqueResolver(func(context.Context, string, []any) ([]string, error) {
					if errors.Is(want, context.Canceled) {
						cancel()
						return []string{}, nil
					}
					if errors.Is(want, resource.ErrInvalidQuery) {
						return []string{"invalid-id"}, nil
					}
					return []string{"1"}, unavailable
				})
			})
		ctx, cancel = context.WithCancel(ctx)
		preview, err := c.PrepareImport(ctx)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		csv := bulkUniqueCSV(1)
		p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
		cancel()
		if !errors.Is(err, want) || p.Confirmation != "" || p.Create != 0 || p.Conflicts != 0 {
			t.Fatalf("expected %v without results, got %+v, %v", want, p, err)
		}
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
