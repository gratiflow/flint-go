package laravelmodel

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/resource"
)

type selectionOrder struct {
	ID        int64
	Team      int64
	City      string
	Name      string
	Revision  int64
	DeletedAt *time.Time
}

func (selectionOrder) TableName() string { return "selection_orders" }

func selectionFixture(tb testing.TB, count int, queries *atomic.Int64) (context.Context, *store[selectionOrder]) {
	tb.Helper()
	conn, err := db.Open(db.Config{URL: "sqlite::memory:", MaxConnections: 1, Listener: func(context.Context, db.ExecutedQuery) {
		queries.Add(1)
	}}, sqlite.Driver)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = conn.Close() })
	ctx := conn.Context(tb.Context())
	for _, stmt := range []string{
		"CREATE TABLE selection_orders (id INTEGER PRIMARY KEY, team INTEGER, city TEXT, " +
			"name TEXT, revision INTEGER, deleted_at DATETIME)",
		"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < " + strconv.Itoa(count) + ") " +
			"INSERT INTO selection_orders SELECT i, 1, CASE WHEN i<=600 THEN 'Kazan' ELSE 'Samara' END, " +
			"CASE WHEN i>950 THEN 'Yes' ELSE 'No' END, 7, NULL FROM n",
		"INSERT INTO selection_orders VALUES (200001, 2, 'Samara','Yes',7,NULL),(200002,1,'Kazan','No',7,CURRENT_TIMESTAMP)",
	} {
		if _, err = db.Exec(ctx, stmt); err != nil {
			tb.Fatal(err)
		}
	}
	s, err := compileModel(resource.Definition[selectionOrder]{
		Key: "orders", Title: "Orders", SoftDelete: true, Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{
			{Key: "city", Kind: resource.Text, Read: true, Filter: true},
			{Key: "name", Kind: resource.Text, Read: true, Searchable: true},
		},
	}, Options[selectionOrder]{
		Scope: func(_ context.Context, b *model.Builder[selectionOrder]) *model.Builder[selectionOrder] {
			return b.WhereEq("team", 1)
		},
		Authorize:      func(context.Context, resource.Operation, *selectionOrder) error { return nil },
		DefaultFilters: map[string]string{"city": "Kazan"},
	})
	if err != nil {
		tb.Fatal(err)
	}
	queries.Store(0)
	return ctx, s
}

func testList(t *testing.T, ctx context.Context, s *store[selectionOrder], q resource.Query) collectionList {
	t.Helper()
	list, err := s.collectionListFor(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func requireSelection(
	t *testing.T, ctx context.Context, s *store[selectionOrder], mode SelectionMode,
	q resource.Query, refs, want []resource.RevisionedID,
) {
	t.Helper()
	set, err := s.prepareSelection(ctx, SelectionStorage{}, mode, testList(t, ctx, s, q), refs)
	if err != nil {
		t.Fatal(err)
	}
	defer set.close()
	if set.Count() != len(want) || set.Mode() != mode {
		t.Fatalf("%s count=%d, want %d", mode, set.Count(), len(want))
	}
	for _, size := range []int{1, 499, 500, 501} {
		n := 0
		err = set.ForEachBatch(ctx, size, func(rows []resource.RevisionedID) error {
			if len(rows) != min(size, len(want)-n) || !slices.Equal(rows, want[n:n+len(rows)]) {
				t.Fatalf("%s wrong rows at %d: %+v", mode, n, rows[0])
			}
			n += len(rows)
			rows[0].ID = "changed"
			return nil
		})
		if err != nil || n != len(want) {
			t.Fatalf("read %d: %v", n, err)
		}
	}
}

func TestCollectionSelectionFilters(t *testing.T) {
	t.Parallel()
	ctx, s := selectionFixture(t, 1000, new(atomic.Int64))
	q := resource.Query{Filters: map[string]string{"city": "Samara", "search": "Yes"}, Page: 3, PageSize: s.pagination.DefaultSize}
	invalid := q
	invalid.Cursor = "invalid"
	if _, err := s.collectionListFor(ctx, invalid); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("invalid list cursor accepted: %v", err)
	}
	picked := orderRefs(951, 960)
	slices.Reverse(picked)
	requireSelection(t, ctx, s, SelectedRows, q, picked, orderRefs(951, 960))
	requireSelection(t, ctx, s, FilteredRows, q, nil, orderRefs(951, 1000))
	requireSelection(t, ctx, s, AllAccessibleRows, q, nil, orderRefs(1, 1000))
	requireSelection(t, ctx, s, FilteredRows, resource.Query{}, nil, orderRefs(1, 600))
	q.Filters[trashKey] = string(resource.TrashedOnly)
	requireSelection(t, ctx, s, AllAccessibleRows, q, nil, orderRefs(200002, 200002))
	for _, refs := range [][]resource.RevisionedID{
		nil, orderRefs(601, 601), orderRefs(200001, 200001),
		{{ID: "1"}},
		{{ID: "1", Revision: "6"}},
		{{ID: "1", Revision: "7"}, {ID: "1", Revision: "7"}},
	} {
		list := testList(t, ctx, s, resource.Query{})
		if set, err := s.prepareSelection(ctx, SelectionStorage{}, SelectedRows, list, refs); err == nil || set != nil {
			t.Fatalf("accepted %v", refs)
		}
	}
}

func TestCollectionSelectionCustomSource(t *testing.T) {
	t.Parallel()
	ctx, s := selectionFixture(t, 400, new(atomic.Int64))
	s.options.SelectionSource = func(_ context.Context, q SelectionQuery, yield func([]string) error) error {
		if (q.Mode == AllAccessibleRows && q.Filters != nil) || (q.Mode != AllAccessibleRows && q.Filters["city"] != "Kazan") {
			t.Fatalf("filters: %+v", q)
		}
		if q.Mode == SelectedRows {
			return yield(q.IDs)
		}
		if q.Filters["search"] == "No" {
			return yield([]string{"1", "2", "3", "4", "5"})
		}
		for _, batch := range [][]string{{"1", "2", "3", "4", "5"}, {"6", "7", "8", "9", "10"}, {"11", "12"}} {
			if err := yield(batch); err != nil {
				return err
			}
		}
		return nil
	}
	q := resource.Query{Filters: map[string]string{"search": "No"}}
	requireSelection(t, ctx, s, AllAccessibleRows, q, nil, orderRefs(1, 12))
	requireSelection(t, ctx, s, FilteredRows, q, nil, orderRefs(1, 5))
	requireSelection(t, ctx, s, SelectedRows, q, orderRefs(2, 3), orderRefs(2, 3))
	s.options.Authorize = func(_ context.Context, _ resource.Operation, row *selectionOrder) error {
		if row != nil && row.ID == 12 {
			return resource.ErrForbidden
		}
		return nil
	}
	set, err := s.prepareSelection(ctx, SelectionStorage{}, FilteredRows, testList(t, ctx, s, resource.Query{}), nil)
	if set != nil || !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("last row: %v", err)
	}
}

func TestCollectionSelectionSourceFailure(t *testing.T) {
	t.Parallel()
	ctx, s := selectionFixture(t, 400, new(atomic.Int64))
	cfg := SelectionStorage{Mode: MemoryThenTempFile, MemoryBytes: 1, TempDir: t.TempDir()}
	late := errors.New("source failed")
	for _, tc := range []struct {
		last      []string
		sourceErr error
		want      error
		selected  bool
	}{
		{[]string{"3", "4"}, late, late, false},
		{[]string{"3", "1"}, nil, resource.ErrInvalidQuery, false},
		{[]string{"2"}, nil, resource.ErrInvalidQuery, false},
		{[]string{"200001"}, nil, ErrPlanChanged, false},
		{nil, nil, ErrPlanChanged, true},
		{[]string{"4"}, nil, ErrPlanChanged, true},
		{nil, nil, context.Canceled, false},
	} {
		run, cancel := context.WithCancel(ctx)
		s.options.SelectionSource = func(_ context.Context, _ SelectionQuery, yield func([]string) error) error {
			if err := yield([]string{"1", "2"}); err != nil {
				return err
			}
			if errors.Is(tc.want, context.Canceled) {
				cancel()
			}
			_ = yield(tc.last)
			return tc.sourceErr
		}
		mode := FilteredRows
		var refs []resource.RevisionedID
		if tc.selected {
			mode = SelectedRows
			refs = orderRefs(1, 3)
		}
		set, err := s.prepareSelection(run, cfg, mode, testList(t, run, s, resource.Query{}), refs)
		cancel()
		if set != nil || !errors.Is(err, tc.want) {
			t.Fatalf("last %v: got %v want %v", tc.last, err, tc.want)
		}
		if files, e := os.ReadDir(cfg.TempDir); e != nil || len(files) != 0 {
			t.Fatalf("leftover files: %v, %v", files, e)
		}
	}
}

func TestCollectionSelectionLarge(t *testing.T) {
	t.Parallel()
	var queries atomic.Int64
	ctx, s := selectionFixture(t, 100000, &queries)
	set, err := s.prepareSelection(ctx, SelectionStorage{}, AllAccessibleRows, testList(t, ctx, s, resource.Query{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer set.close()
	if set.Count() != 100000 || queries.Load() != 201 {
		t.Fatalf("%d rows, %d queries", set.Count(), queries.Load())
	}
	batches := 0
	err = set.ForEachBatch(ctx, 500, func(rows []resource.RevisionedID) error {
		if len(rows) != 500 || rows[0].ID != strconv.Itoa(1+batches*500) {
			t.Fatalf("batch %d", batches)
		}
		batches++
		_, err := db.Exec(ctx, "SELECT 1")
		return err
	})
	if err != nil || batches != 200 {
		t.Fatalf("batches %d: %v", batches, err)
	}
}

func TestCollectionSelectionExplicitSource(t *testing.T) {
	t.Parallel()
	ctx, s := selectionFixture(t, 12, new(atomic.Int64))
	s.options.SelectionSource = SelectResourceRows
	requireSelection(t, ctx, s, AllAccessibleRows, resource.Query{}, nil, orderRefs(1, 12))
	failed := errors.New("source error")
	s.options.SelectionSource = func(context.Context, SelectionQuery, func([]string) error) error {
		return errors.Join(errResourceSelection, failed)
	}
	set, err := s.prepareSelection(ctx, SelectionStorage{}, AllAccessibleRows, testList(t, ctx, s, resource.Query{}), nil)
	if set != nil || !errors.Is(err, failed) {
		t.Fatalf("unexpected fallback: %v", err)
	}
}
