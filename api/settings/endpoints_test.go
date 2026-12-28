package settings_test

import (
	"errors"
	"slices"
	"testing"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/settings"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
)

const (
	price api.Operation = "custom-read.price"
	stock api.Operation = "custom-read.stock"
)

func endpointDeclarations() settings.Config {
	cfg := declarations()
	cfg.Publications[0] = api.Publication{
		Name: "catalog", Resource: "articles", Path: "/catalog", Guest: []api.Operation{price, stock},
		Endpoints: []api.Endpoint{
			{Kind: api.CustomRead, Key: "price", Fields: []string{"id", "name"}},
			{Kind: api.CustomRead, Key: "stock", Fields: []string{"id", "name"}},
			{Kind: api.Trash, Fields: []string{"id"}},
			{Kind: api.Restore},
		},
	}
	cfg.Publications[1].Endpoints = []api.Endpoint{{Kind: api.CustomRead, Key: "price", Fields: []string{"note"}}}
	cfg.Editable["other.feed"] = []string{settings.Operations}
	cfg.Editable["catalog"] = []string{settings.Operations, settings.Guest, settings.PageSize}
	return cfg
}

func TestEndpointSettingsKeepSelectionsAndGrantsSeparate(t *testing.T) {
	t.Parallel()
	cfg := endpointDeclarations()
	m := manager(t, cfg)
	// Changing a declaration after construction cannot change an active manager.
	cfg.Publications[0].Endpoints[0].Fields[0] = "note"
	ctx := setup(t, m)
	got, err := m.Settings(ctx, "catalog")
	if err != nil || got.PageSize != datagrid.DefaultPageSize ||
		!slices.Equal(got.Operations, []api.Operation{price, stock, api.Trash, api.Restore}) ||
		!slices.Equal(got.Fields[price], []string{"id", "name"}) || !slices.Equal(got.Fields[api.Restore], []string{"$operation"}) {
		t.Fatalf("seeded endpoints: %+v, %v", got, err)
	}
	for key, value := range map[string]any{
		settings.Operations: []string{"custom-read.price:note"}, settings.Guest: []string{"restore"},
		settings.PageSize: datagrid.DefaultPageSize + 1,
	} {
		_, err := m.Update(ctx, "catalog", resource.UpdateCommand{Revision: "1", Values: map[string]any{key: value}})
		if !errors.As(err, new(*resource.ValidationError)) {
			t.Fatalf("accepted %q outside publication: %v", key, err)
		}
	}
	_, err = m.Update(ctx, "catalog", resource.UpdateCommand{Revision: "1", Values: map[string]any{
		settings.Operations: []string{"custom-read.price:id", "custom-read.stock:name", "trash:id", "restore"},
		settings.Guest:      []string{"custom-read.stock"}, settings.PageSize: 7,
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err = m.Settings(ctx, "catalog")
	if err != nil || !slices.Equal(got.Fields[price], []string{"id"}) || !slices.Equal(got.Fields[stock], []string{"name"}) ||
		!slices.Equal(got.Guest, []api.Operation{stock}) || got.PageSize != 7 {
		t.Fatalf("edited endpoints: %+v, %v", got, err)
	}
	id := api.Identity{
		Principal: flint.Principal{Namespace: "clients", Subject: "1"}, CredentialID: "issued",
		Restrictions: &api.Restrictions{
			PageSize: 3, Fields: map[api.Operation][]string{stock: {"id"}},
		},
	}
	if err := m.Enroll(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	_, err = m.Update(ctx, "catalog", resource.UpdateCommand{Revision: "2", Values: map[string]any{
		settings.Operations: []string{"custom-read.price:name", "custom-read.stock:id", "trash:id"},
		settings.PageSize:   12,
	}})
	if err != nil {
		t.Fatal(err)
	}
	grant, err := m.Grant(ctx, "catalog", id)
	if err != nil || grant.PageSize != 3 || !slices.Equal(grant.Operations, []api.Operation{price, api.Trash, api.Restore}) ||
		!slices.Equal(grant.Fields[price], []string{"id"}) || !slices.Equal(grant.Fields[api.Restore], []string{"$operation"}) {
		t.Fatalf("grant changed with live selection: %+v, %v", grant, err)
	}
}

func TestEndpointSettingsNarrowAcrossDeclarationChanges(t *testing.T) {
	t.Parallel()
	cfg := endpointDeclarations()
	p := &cfg.Publications[0]
	p.Endpoints = append(p.Endpoints, api.Endpoint{Kind: api.Action, Key: "first"},
		api.Endpoint{Kind: api.Action, Key: "second", Fields: []string{"name"}})
	ctx := setup(t, manager(t, cfg))
	p.Endpoints[0].Fields = []string{"name", "note"}
	p.Endpoints[1].Fields = []string{"note"}
	p.Endpoints[4].Fields = []string{"name"}
	p.Endpoints[5].Fields = nil
	p.Endpoints = append(p.Endpoints, api.Endpoint{Kind: api.ForceDelete})
	m := manager(t, cfg)
	if err := m.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := m.Settings(ctx, "catalog")
	if err != nil || !slices.Equal(got.Operations, []api.Operation{price, api.Trash, api.Restore}) ||
		!slices.Equal(got.Guest, []api.Operation{price}) || !slices.Equal(got.Fields[price], []string{"name"}) {
		t.Fatalf("opened an endpoint or field: %+v, %v", got, err)
	}
	for _, op := range []api.Operation{stock, "action.first", "action.second", api.ForceDelete} {
		if got.Fields[op] == nil || len(got.Fields[op]) != 0 {
			t.Errorf("expected explicit denial for %s, got %#v", op, got.Fields[op])
		}
	}
	if _, err := db.Exec(ctx, "UPDATE office_api_settings SET page_size = 0 WHERE id = 'catalog'"); err != nil {
		t.Fatal(err)
	}
	got, err = m.Settings(ctx, "catalog")
	if err != nil || !slices.Equal(got.Operations, []api.Operation{price, api.Restore}) {
		t.Fatalf("missing size did not disable only paged endpoints: %+v, %v", got, err)
	}
}

func TestInvalidEndpointSettingsDeclaration(t *testing.T) {
	t.Parallel()
	for _, ep := range []api.Endpoint{
		{Kind: api.Restore},
		{Kind: api.List},
		{Kind: "action.bad"},
		{Kind: api.Action, Key: "bad:key"},
		{Kind: api.Action, Key: "a", Fields: []string{"$operation"}},
		{Kind: api.Action, Key: "a", Fields: []string{"name", "name"}},
	} {
		cfg := endpointDeclarations()
		cfg.Publications[0].Endpoints = append(cfg.Publications[0].Endpoints, ep)
		if _, err := settings.New(cfg); err == nil {
			t.Errorf("accepted invalid or duplicate endpoint %+v", ep)
		}
	}
}
