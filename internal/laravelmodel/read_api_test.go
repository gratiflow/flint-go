package laravelmodel_test

import (
	"context"
	"errors"
	"testing"

	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func apiReadSource(t *testing.T, opts laravelmodel.Options[detailItem]) laravelmodel.Compiled {
	t.Helper()
	opts.Authorize = func(context.Context, resource.Operation, *detailItem) error { return nil }
	opts.Scope = func(_ context.Context, q *model.Builder[detailItem]) *model.Builder[detailItem] {
		return q.WhereNe("id", "hidden")
	}
	source, err := laravelmodel.Compile(resource.Definition[detailItem]{
		Key: "items", Title: "Items",
		Fields: []resource.Field{
			fields.Text("id", "ID"),
			fields.Text("name", "Name", fields.Searchable(), fields.Filterable(), fields.Sortable()),
			fields.Text("status", "Status", fields.Searchable(), fields.Filterable(), fields.Sortable()),
			fields.Text("secret", "Secret", fields.Searchable()),
		},
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func TestAPIReadPaginationIsIndependentOfPanelAndMCP(t *testing.T) {
	t.Parallel()
	ctx := readChoiceContext(t, detailItem{ID: "a"}, detailItem{ID: "b"})
	source := apiReadSource(t, laravelmodel.Options[detailItem]{})
	spec := laravelmodel.ReadSpec{Key: "items", List: []string{"id"}, PageSize: 100}
	plan, err := laravelmodel.CompileAPIRead(source, spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []resource.Query{{PageSize: -1}, {PageSize: 101}, {Page: -1}, {Page: 101}} {
		if _, err := plan.List(ctx, query); !errors.Is(err, resource.ErrInvalidQuery) {
			t.Errorf("query %+v: %v", query, err)
		}
	}
	first, err := plan.List(ctx, resource.Query{PageSize: 1})
	if err != nil || len(first.Items) != 1 || first.Items[0]["id"] != "a" || !first.HasNext || first.PageSize != 1 {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	second, err := plan.List(ctx, resource.Query{PageSize: 1, Page: 2})
	if err != nil || len(second.Items) != 1 || second.Items[0]["id"] != "b" || second.HasNext {
		t.Fatalf("second page = %+v, %v", second, err)
	}
	all, err := plan.List(ctx, resource.Query{})
	if err != nil || len(all.Items) != 2 || all.PageSize != 100 {
		t.Fatalf("default page = %+v, %v", all, err)
	}
	if err := source.ValidateListQuery(resource.Query{PageSize: 1}); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Errorf("changed the panel's page sizes: %v", err)
	}
	spec.PageSize = 0
	mcp, err := laravelmodel.CompileRead(source, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mcp.List(ctx, resource.Query{PageSize: 1}); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("MCP accepted a variable page size: %v", err)
	}
}

func TestAPIReadSearchUsesOnlyPublishedAndAuthorizedListFields(t *testing.T) {
	t.Parallel()
	ctx := readChoiceContext(t,
		detailItem{ID: "a", Name: "match"},
		detailItem{ID: "b", Status: "match"},
		detailItem{ID: "c", Secret: "match"},
		detailItem{ID: "hidden", Name: "match"},
	)
	policy := resource.AllFields().Hide("status")
	source := apiReadSource(t, laravelmodel.Options[detailItem]{
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) { return policy, nil },
	})
	spec := laravelmodel.ReadSpec{
		Key: "items", List: []string{"id", "name", "status"}, Detail: []string{"secret"},
		Filters: []string{resource.Search, "status"}, Sorts: []string{"status"},
	}
	plan, err := laravelmodel.CompileAPIRead(source, spec)
	if err != nil {
		t.Fatal(err)
	}
	search := resource.Query{Filters: map[string]string{resource.Search: "match"}}
	page, err := plan.List(ctx, search)
	if err != nil || len(page.Items) != 1 || page.Items[0]["id"] != "a" || len(page.Items[0]) != 2 {
		t.Fatalf("search = %+v, %v", page, err)
	}
	for _, query := range []resource.Query{
		{Filters: map[string]string{"status": "match"}},
		{Sort: resource.Sort{Key: "status", Direction: resource.Ascending}},
		{Filters: map[string]string{resource.Search: "  "}},
	} {
		if _, err := plan.List(ctx, query); !errors.Is(err, resource.ErrInvalidQuery) {
			t.Errorf("query %+v: %v", query, err)
		}
	}
	policy = resource.NoFields().Read("id")
	catalog, err := laravelmodel.ReadCatalogFor(ctx, plan)
	if err != nil || len(catalog.Filters) != 0 || len(catalog.Sorts) != 0 {
		t.Fatalf("restricted catalog = %+v, %v", catalog, err)
	}
	if _, err := plan.List(ctx, search); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Errorf("allowed search after all searchable fields were hidden: %v", err)
	}
	policy = resource.AllFields()
	page, err = plan.List(ctx, search)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("published search = %+v, %v", page, err)
	}
	panel, err := source.List(ctx, search)
	if err != nil || panel.Total != 3 {
		t.Fatalf("changed the panel's search fields: %+v, %v", panel, err)
	}
	if _, err := laravelmodel.CompileRead(source, spec); err == nil {
		t.Error("MCP accepted API search")
	}
}

func TestAPIReadRejectsUnboundAndRecordDependentPredicates(t *testing.T) {
	t.Parallel()
	source := apiReadSource(t, laravelmodel.Options[detailItem]{
		Filters: []crud.Option[detailItem]{crud.WithFilters(crud.Toggle("id", "Unbound",
			func(q *model.Builder[detailItem], _ bool) *model.Builder[detailItem] {
				return q.WhereEq("secret", "value")
			},
		))},
	})
	for _, spec := range []laravelmodel.ReadSpec{
		{Key: "items", List: []string{"id"}, PageSize: -1},
		{Key: "items", List: []string{"id"}, PageSize: datagrid.MaxPageSize + 1},
		{Key: "items", List: []string{"id"}, Filters: []string{"id"}},
		{Key: "items", List: []string{"id"}, Filters: []string{"name"}, Detail: []string{"name"}},
		{Key: "items", List: []string{"id"}, Filters: []string{resource.Search}},
		{Key: "items", List: []string{"name"}, Filters: []string{resource.Search, resource.Search}},
	} {
		if _, err := laravelmodel.CompileAPIRead(source, spec); err == nil {
			t.Errorf("accepted %+v", spec)
		}
	}
	source = apiReadSource(t, laravelmodel.Options[detailItem]{
		AuthorizeRecordFields: func(context.Context, detailItem) (resource.FieldPolicy, error) {
			return resource.AllFields().Hide("name"), nil
		},
	})
	for _, spec := range []laravelmodel.ReadSpec{
		{Key: "items", List: []string{"name"}, Filters: []string{"name"}},
		{Key: "items", List: []string{"name"}, Filters: []string{resource.Search}},
		{Key: "items", List: []string{"name"}, Sorts: []string{"name"}},
	} {
		if _, err := laravelmodel.CompileAPIRead(source, spec); err == nil {
			t.Errorf("accepted a record-dependent predicate %+v", spec)
		}
	}
}

func TestAPIReadKeepsHostDefaultsSeparateFromClientSearch(t *testing.T) {
	t.Parallel()
	ctx := readChoiceContext(t, detailItem{ID: "a", Secret: "featured"}, detailItem{ID: "b", Name: "other"})
	source := apiReadSource(t, laravelmodel.Options[detailItem]{
		DefaultFilters: map[string]string{resource.Search: "featured"},
	})
	spec := laravelmodel.ReadSpec{Key: "items", List: []string{"id", "name"}, PageSize: 4}
	search := resource.Query{Filters: map[string]string{resource.Search: "featured"}}
	noSearch, err := laravelmodel.CompileAPIRead(source, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noSearch.List(ctx, search); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("accepted undeclared search: %v", err)
	}
	spec.Filters = []string{resource.Search}
	plan, err := laravelmodel.CompileAPIRead(source, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.List(ctx, resource.Query{PageSize: 5}); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("accepted page size above the publication limit: %v", err)
	}
	page, err := plan.List(ctx, search)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("client search matched a private field: %+v, %v", page, err)
	}
	page, err = plan.List(ctx, resource.Query{})
	if err != nil || len(page.Items) != 1 || page.Items[0]["id"] != "a" || page.PageSize != 4 {
		t.Fatalf("changed the default host query: %+v, %v", page, err)
	}
}
