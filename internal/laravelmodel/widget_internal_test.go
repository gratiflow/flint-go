package laravelmodel

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"sync/atomic"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/resource"
)

func cityWidget() WidgetConfig {
	return WidgetConfig{
		PageID: "desk", WidgetKey: "samara", Resource: "orders",
		Required: []crud.Argument{crud.Key[string]("city").Set("Samara")},
		Initial:  []crud.Argument{crud.Key[string](resource.Search).Set("Yes")},
	}
}

func testWidget(t *testing.T, s *store[selectionOrder], cfg WidgetConfig) *store[selectionOrder] {
	t.Helper()
	local, _, err := BindWidget(s, cfg)
	if err != nil {
		t.Fatal(err)
	}
	out, ok := local.(*store[selectionOrder])
	if !ok {
		t.Fatal("different model")
	}
	return out
}

func TestWidgetMembership(t *testing.T) {
	t.Parallel()
	ctx, s := selectionFixture(t, 953, new(atomic.Int64))
	if _, err := db.Exec(ctx, "UPDATE selection_orders SET city='Kazan' WHERE id BETWEEN 601 AND 941"); err != nil {
		t.Fatal(err)
	}
	s.options.Export = Export[selectionOrder]().Fields("city", "name").Formats(excel.CSV).
		Authorize(func(context.Context) error { return nil }).AllowQueue()
	if err := s.bindExport(); err != nil {
		t.Fatal(err)
	}
	local := testWidget(t, s, cityWidget())
	scope := local.widget
	initial, err := scope.Query(nil, true, local.Definition().Filters)
	if err != nil || !maps.Equal(initial, map[string]string{"search": "Yes"}) {
		t.Fatalf("first query: %v %v", initial, err)
	}
	q := resource.Query{Filters: initial}
	requireSelection(t, ctx, local, SelectedRows, q, orderRefs(951, 952), orderRefs(951, 952))
	requireSelection(t, ctx, local, FilteredRows, q, nil, orderRefs(951, 953))
	requireSelection(t, ctx, local, AllAccessibleRows, q, nil, orderRefs(942, 953))
	reset, err := scope.Query(nil, false, local.Definition().Filters)
	if err != nil || len(reset) != 0 {
		t.Fatalf("reset: %v %v", reset, err)
	}
	requireSelection(t, ctx, local, FilteredRows, resource.Query{Filters: reset}, nil, orderRefs(942, 953))
	page, err := local.List(ctx, resource.Query{Page: 1, PageSize: local.pagination.DefaultSize})
	if err != nil || page.Total != 12 || len(page.Records) == 0 {
		t.Fatalf("page: %d %v", page.Total, err)
	}
	for _, row := range page.Records {
		if row.Values["city"] != "Samara" {
			t.Fatalf("wrong row: %v", row)
		}
	}
	_, err = local.List(ctx, resource.Query{Filters: map[string]string{"city": "Kazan"}})
	if !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("conflicting query: %v", err)
	}
	if _, err = local.FocusedRecord(ctx, "1"); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("foreign detail: %v", err)
	}
	var ids []string
	var file bytes.Buffer
	n, err := local.Export(ctx, resource.Query{}, ExportSelection{
		Observe: func(id string, _ excel.Row) { ids = append(ids, id) },
	}, excel.CSV, "", &file, 50)
	slices.Sort(ids)
	want := []string{"942", "943", "944", "945", "946", "947", "948", "949", "950", "951", "952", "953"}
	if err != nil || n != 12 || !slices.Equal(ids, want) {
		t.Fatalf("export: %v %d %v", ids, n, err)
	}
	local.options.SelectionSource = func(_ context.Context, query SelectionQuery, yield func([]string) error) error {
		if !maps.Equal(query.Filters, map[string]string{"city": "Samara"}) {
			t.Fatalf("source filters: %v", query.Filters)
		}
		return yield([]string{"1"})
	}
	_, err = local.prepareSelection(ctx, SelectionStorage{}, AllAccessibleRows, testList(t, ctx, local, q), nil)
	if !errors.Is(err, ErrPlanChanged) {
		t.Fatalf("foreign source: %v", err)
	}
	requireSelection(t, ctx, s, FilteredRows, resource.Query{}, nil, orderRefs(1, 941))
}

func TestWidgetDeclaration(t *testing.T) {
	t.Parallel()
	_, s := selectionFixture(t, 2, new(atomic.Int64))
	local := testWidget(t, s, cityWidget())
	for _, change := range []func(*WidgetConfig){
		func(c *WidgetConfig) { c.Required = append(c.Required, c.Required...) },
		func(c *WidgetConfig) { c.Required = []crud.Argument{crud.Key[bool]("city").Set(false)} },
		func(c *WidgetConfig) { c.Initial = c.Required },
		func(c *WidgetConfig) { c.Rows = []WidgetRow{{Key: "missing"}} },
		func(c *WidgetConfig) { c.Rows = []WidgetRow{{Local: Action[int]("bad", "Bad")}} },
		func(c *WidgetConfig) { c.Bulk = []WidgetBulk{{Key: "missing", Modes: []SelectionMode{FilteredRows}}} },
		func(c *WidgetConfig) { c.Command = "missing" },
	} {
		cfg := cityWidget()
		change(&cfg)
		if _, _, err := BindWidget(s, cfg); err == nil {
			t.Fatalf("accepted invalid configuration: %+v", cfg)
		}
	}
	for _, change := range []func(*WidgetConfig){
		func(c *WidgetConfig) { c.PageID = "other" },
		func(c *WidgetConfig) { c.WidgetKey = "other" },
		func(c *WidgetConfig) { c.Required = []crud.Argument{crud.Key[string]("city").Set("Kazan")} },
	} {
		cfg := cityWidget()
		change(&cfg)
		if other := testWidget(t, s, cfg); other.widget.Identity() == local.widget.Identity() {
			t.Fatalf("binding reused: %+v", cfg)
		}
	}
	s.options.Targets.CustomList = true
	if _, _, err := BindWidget(s, cityWidget()); err == nil {
		t.Fatal("accepted custom list with required conditions")
	}
}

func TestWidgetBulkModes(t *testing.T) {
	t.Parallel()
	_, s := selectionFixture(t, 2, new(atomic.Int64))
	const key = "dispatch"
	s.options.CollectionActions = []CollectionAction{{
		Key: key, Label: "Dispatch",
		Selection: []SelectionMode{SelectedRows, FilteredRows},
		Apply: func(context.Context, CollectionInput) (resource.ActionEffect, error) {
			return resource.ActionEffect{}, nil
		},
	}}
	if err := s.bindCollectionActions(); err != nil {
		t.Fatal(err)
	}
	cfg := cityWidget()
	for _, modes := range [][]SelectionMode{{}, {AllAccessibleRows}, {SelectedRows, SelectedRows}} {
		cfg.Bulk = []WidgetBulk{{Key: key, Modes: modes}}
		if _, _, err := BindWidget(s, cfg); err == nil {
			t.Fatalf("invalid modes %v", modes)
		}
	}
	cfg.Bulk = []WidgetBulk{{Key: key, Modes: []SelectionMode{SelectedRows}}}
	local := testWidget(t, s, cfg)
	cfg.Bulk[0].Modes[0] = FilteredRows
	if len(local.collectionActions) != 1 ||
		!slices.Equal(local.collectionActions[0].spec.Selection, []SelectionMode{SelectedRows}) ||
		!slices.Equal(local.collectionActions[0].info.Selection, []SelectionMode{SelectedRows}) {
		t.Fatalf("unexpected actions: %v", local.collectionActions)
	}
	cfg.Bulk = []WidgetBulk{}
	if testWidget(t, s, cfg).HasCollectionActions() {
		t.Fatal("bulk commands still enabled")
	}
	cfg.Bulk = nil
	if inherited := testWidget(t, s, cfg); len(inherited.collectionActions) != 1 ||
		len(inherited.collectionActions[0].spec.Selection) != 2 {
		t.Fatal("inherited selection mutated")
	}
}
