package settings_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/settings"
	"github.com/gratiflow/flint-go/resource"
)

type customPrefix struct{}

func (customPrefix) TablePrefix() string { return "office_" }

func declarations() settings.Config {
	return settings.Config{
		Publications: []api.Publication{
			{
				Name: "catalog", Resource: "articles", Path: "/catalog", List: []string{"id", "name"}, Detail: []string{"name"},
				Guest: []api.Operation{api.List, api.Detail}, Filters: []string{"name"}, Sorts: []string{"name"}, PageSize: 10,
			},
			{Name: "other.feed", Resource: "articles", Path: "/other", List: []string{"note"}, Guest: []api.Operation{api.List}},
			{Name: "static", Resource: "articles", Path: "/static", List: []string{"name"}, Guest: []api.Operation{api.List}},
		},
		Editable: map[string][]string{
			"catalog": {
				settings.Disabled, settings.Operations, settings.Guest, settings.List,
				settings.PageSize, settings.Filters, settings.Sorts,
			},
			"other.feed": {settings.Disabled, settings.List},
		},
		Authorize: func(ctx context.Context, _ resource.Operation) error {
			if actor, ok := flint.PrincipalFrom(ctx); ok && actor.Namespace == "staff" && actor.Subject == "owner" {
				return nil
			}
			return resource.ErrForbidden
		},
	}
}

func manager(t *testing.T, cfg settings.Config) *settings.Manager {
	t.Helper()
	m, err := settings.NewWithPrefix[customPrefix](cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func setup(t *testing.T, m *settings.Manager) context.Context {
	t.Helper()
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx := app.Context()
	if err := m.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Settings(ctx, "catalog"); err == nil {
		t.Fatal("unseeded publication was accessible")
	}
	if err := m.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	return flint.WithPrincipal(ctx, flint.Principal{Namespace: "staff", Subject: "owner"})
}

func TestSettingsEnforcePolicyDeclarationAndRevision(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	current, err := m.ReadForUpdate(ctx, "catalog")
	if err != nil || current.Revision != "1" {
		t.Fatalf("initial form: %+v, %v", current, err)
	}
	cmd := resource.UpdateCommand{Revision: current.Revision, Values: map[string]any{
		settings.List: []string{"name"}, settings.PageSize: 4, settings.Operations: []string{"list"},
		settings.Guest: []string{}, settings.Filters: []string{}, settings.Sorts: []string{},
	}}
	outsider := flint.WithPrincipal(ctx, flint.Principal{Namespace: "staff", Subject: "guest"})
	if _, err := m.Update(outsider, "catalog", cmd); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("unexpected admission: %v", err)
	}
	for key, value := range map[string]any{
		settings.List: []string{"note"}, settings.Detail: []string{}, settings.PageSize: 11, settings.Guest: []string{"create"},
	} {
		_, err := m.Update(ctx, "catalog", resource.UpdateCommand{Revision: "1", Values: map[string]any{key: value}})
		if !errors.As(err, new(*resource.ValidationError)) {
			t.Fatalf("key %q was not rejected as invalid: %v", key, err)
		}
	}
	out, err := m.Update(ctx, "catalog", cmd)
	if err != nil || !out.Changed || out.Record.Revision != "2" {
		t.Fatalf("save: %+v, %v", out, err)
	}
	if _, err := m.Update(ctx, "catalog", cmd); !errors.As(err, new(*resource.ConflictError)) {
		t.Fatalf("stale form: %v", err)
	}
	if err := m.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	limits, err := m.Settings(ctx, "catalog")
	if err != nil || !slices.Equal(limits.Operations, []api.Operation{api.List}) || limits.PageSize != 4 ||
		!slices.Equal(limits.Fields[api.List], []string{"name"}) || limits.Guest == nil || len(limits.Guest) != 0 ||
		limits.Filters == nil || len(limits.Filters) != 0 || limits.Sorts == nil || len(limits.Sorts) != 0 {
		t.Fatalf("loaded limits: %+v, %v", limits, err)
	}
	disable := resource.UpdateCommand{Revision: "1", Values: map[string]any{settings.Disabled: true}}
	if _, err := m.Update(ctx, "other.feed", disable); err != nil {
		t.Fatal(err)
	}
	other, err := m.Settings(ctx, "other.feed")
	if err != nil || !other.Disabled {
		t.Fatalf("other publication: %+v, %v", other, err)
	}
}

func TestSettingsNarrowAfterUpgradeAndFailure(t *testing.T) {
	t.Parallel()
	cfg := declarations()
	old := manager(t, cfg)
	ctx := setup(t, old)
	if _, err := old.Update(ctx, "catalog", resource.UpdateCommand{Revision: "1", Values: map[string]any{
		settings.List: []string{"id"},
	}}); err != nil {
		t.Fatal(err)
	}
	cfg.Publications[0].List = []string{"name", "new"}
	cfg.Publications[0].PageSize = 3
	cfg.Publications[0].Create = []string{"name"}
	cfg.Publications[0].Guest = append(cfg.Publications[0].Guest, api.Create)
	newer := manager(t, cfg)
	if err := newer.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	limits, err := newer.Settings(ctx, "catalog")
	if err != nil || limits.PageSize != 3 || limits.Fields[api.List] == nil || len(limits.Fields[api.List]) != 0 ||
		!slices.Equal(limits.Operations, []api.Operation{api.Detail}) || !slices.Equal(limits.Guest, []api.Operation{api.Detail}) {
		t.Fatalf("declaration expanded or reopened access: %+v, %v", limits, err)
	}
	if _, err := db.Exec(ctx, "DROP TABLE office_api_settings"); err != nil {
		t.Fatal(err)
	}
	if _, err := newer.Settings(ctx, "catalog"); err == nil {
		t.Fatal("failed open on storage error")
	}
	if limits, err := newer.Settings(ctx, "static"); err != nil || limits.Operations != nil {
		t.Fatalf("code-only: %+v, %v", limits, err)
	}
}

func TestSeedBatchesAndValidatesAllPublications(t *testing.T) {
	t.Parallel()
	cfg := declarations()
	for i := range 63 {
		name := fmt.Sprintf("shop.%02d", i)
		cfg.Publications = append(cfg.Publications, api.Publication{
			Name: name, Resource: "articles", List: []string{"name"},
		})
		cfg.Editable[name] = []string{settings.Disabled}
	}
	m := manager(t, cfg)
	const table = "office_api_settings"
	var queries int
	ctx := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver},
		QueryListener: func(_ context.Context, q db.ExecutedQuery) {
			if strings.Contains(q.SQL, table) {
				queries++
			}
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"})).Context()
	if err := m.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		queries = 0
		if err := m.Seed(ctx); err != nil {
			t.Fatal(err)
		}
		// 65 managed publications, one insert and one read per batch of 64.
		if queries != 4 {
			t.Fatalf("seed used %d queries, want 4", queries)
		}
		if n, err := db.Table(table).Count(ctx); err != nil || n != 65 {
			t.Fatalf("managed rows: %d, %v", n, err)
		}
	}

	// A corrupt row in the final batch must roll back a new row in the first.
	if _, err := db.Table(table).WhereEq("publication", "catalog").Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Table(table).WhereEq("publication", "shop.62").Update(ctx, db.Values{"revision": 0}); err != nil {
		t.Fatal(err)
	}
	if err := m.Seed(ctx); err == nil {
		t.Fatal("accepted an invalid revision")
	}
	if n, err := db.Table(table).WhereEq("publication", "catalog").Count(ctx); err != nil || n != 0 {
		t.Fatalf("partial seed persisted: %d, %v", n, err)
	}
}

func TestSeedRejectsMissingPublication(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	if _, err := db.Exec(ctx, "DELETE FROM office_api_settings"); err != nil {
		t.Fatal(err)
	}
	// Simulate an ignored insert with no existing row.
	if _, err := db.Exec(ctx, `CREATE TRIGGER skip_seed BEFORE INSERT ON office_api_settings
		WHEN NEW.publication = 'other.feed' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if err := m.Seed(ctx); !db.IsNotFound(err) {
		t.Fatalf("expected missing publication, got %v", err)
	}
	if n, err := db.Table("office_api_settings").Count(ctx); err != nil || n != 0 {
		t.Fatalf("partial seed persisted: %d, %v", n, err)
	}
}

func TestInvalidManagementDeclaration(t *testing.T) {
	t.Parallel()
	for _, keys := range [][]string{nil, {"unknown"}, {settings.Create}, {settings.Disabled, settings.Disabled}} {
		cfg := declarations()
		cfg.Editable["catalog"] = keys
		if _, err := settings.New(cfg); err == nil {
			t.Errorf("accepted editable keys %v", keys)
		}
	}
	cfg := declarations()
	cfg.Authorize = nil
	if _, err := settings.New(cfg); err == nil {
		t.Fatal("accepted missing management authorization")
	}
}
