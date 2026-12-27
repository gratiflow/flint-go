package laravelmodel_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type encryptedSecretModel struct {
	ID         int64
	Title      string
	APISecret  *crypt.Encrypted[string]
	WebhookKey crypt.Encrypted[string]
}

func (encryptedSecretModel) TableName() string { return "encrypted_secret_models" }

func TestEncryptedColumnRejectedFailClosed(t *testing.T) {
	t.Parallel()
	allow := func(context.Context, resource.Operation, *encryptedSecretModel) error { return nil }
	scope := func(_ context.Context, q *model.Builder[encryptedSecretModel]) *model.Builder[encryptedSecretModel] {
		return q
	}

	// Omitting encrypted columns compiles cleanly.
	if _, err := laravelmodel.Compile(resource.Definition[encryptedSecretModel]{
		Key:    "secrets",
		Title:  "Secrets",
		Fields: []resource.Field{fields.Text("title", "Title")},
	}, laravelmodel.Options[encryptedSecretModel]{Scope: scope, Authorize: allow}); err != nil {
		t.Fatalf("expected model with omitted encrypted columns to compile: %v", err)
	}

	// Exposing either pointer or value crypt.Encrypted[T] fails closed at compile time.
	for _, col := range []string{"api_secret", "webhook_key"} {
		_, err := laravelmodel.Compile(resource.Definition[encryptedSecretModel]{
			Key:    "secrets",
			Title:  "Secrets",
			Fields: []resource.Field{fields.Text(col, "Secret")},
		}, laravelmodel.Options[encryptedSecretModel]{Scope: scope, Authorize: allow})
		if err == nil || !strings.Contains(err.Error(), "encrypted") {
			t.Fatalf("column %q: expected encrypted column error, got %v", col, err)
		}
	}
}

type aggSortItem struct {
	ID       int64
	ParentID int64
	Amount   int64
}

func (aggSortItem) TableName() string { return "agg_sort_items" }

type aggSortParent struct {
	ID         int64
	Name       string
	Items      []aggSortItem `model:"has_many,foreign_key=parent_id"`
	ItemsCount int64         `model:"count"`
	ItemsSum   int64         `model:"sum=items.amount"`
	ItemsAvg   *float64      `model:"avg=items.amount"`
	ItemsMin   *int64        `model:"min=items.amount"`
	ItemsMax   *int64        `model:"max=items.amount"`
	HasItems   bool          `model:"exists=items"`
}

func (aggSortParent) TableName() string { return "agg_sort_parents" }

func TestAggregateSortingValidation(t *testing.T) {
	t.Parallel()
	allow := func(context.Context, resource.Operation, *aggSortParent) error { return nil }
	scope := func(_ context.Context, q *model.Builder[aggSortParent]) *model.Builder[aggSortParent] { return q }

	// exists aggregate still cannot be sorted.
	if _, err := laravelmodel.Compile(resource.Definition[aggSortParent]{
		Key:    "agg-exists",
		Title:  "Agg Exists",
		Fields: []resource.Field{fields.Boolean("has_items", "Has Items", fields.Sortable())},
	}, laravelmodel.Options[aggSortParent]{Scope: scope, Authorize: allow}); err == nil ||
		!strings.Contains(err.Error(), "exists aggregate") {
		t.Fatalf("expected exists aggregate sort rejection, got %v", err)
	}

	// Cursor pagination rejects sortable aggregates.
	if _, err := laravelmodel.Compile(resource.Definition[aggSortParent]{
		Key:        "agg-cursor",
		Title:      "Agg Cursor",
		Pagination: datagrid.Pagination{Strategy: datagrid.Cursor, DefaultSize: 10},
		Fields:     []resource.Field{fields.Integer("items_count", "Items Count", fields.Sortable())},
	}, laravelmodel.Options[aggSortParent]{Scope: scope, Authorize: allow}); err == nil ||
		!strings.Contains(err.Error(), "cursor pagination") {
		t.Fatalf("expected cursor aggregate sort rejection, got %v", err)
	}
}

func TestAggregateSortingCountSumAvgMinMax(t *testing.T) {
	t.Parallel()
	conn, err := db.Open(db.Config{
		URL:            "sqlite:" + filepath.Join(t.TempDir(), "agg_sort.sqlite"),
		MaxConnections: 1,
	}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := accesscheck.Bind(conn.Context(t.Context()), dualAllowAllDecision{})
	for _, stmt := range []string{
		`CREATE TABLE agg_sort_parents (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE agg_sort_items (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL, amount INTEGER NOT NULL)`,
		// Parent 1 (Alpha): 3 items (10, 20, 30) -> count=3, sum=60, avg=20, min=10, max=30
		// Parent 2 (Beta):  1 item  (50)         -> count=1, sum=50, avg=50, min=50, max=50
		// Parent 3 (Gamma): 2 items (5, 95)      -> count=2, sum=100, avg=50, min=5, max=95
		`INSERT INTO agg_sort_parents (id, name) VALUES (1, 'Alpha'), (2, 'Beta'), (3, 'Gamma')`,
		`INSERT INTO agg_sort_items (id, parent_id, amount) VALUES
			(1, 1, 10), (2, 1, 20), (3, 1, 30),
			(4, 2, 50),
			(5, 3, 5), (6, 3, 95)`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	hideSum := false
	compiled, err := laravelmodel.Compile(resource.Definition[aggSortParent]{
		Key:        "agg-parents",
		Title:      "Agg Parents",
		Pagination: datagrid.Pagination{DefaultSize: 10},
		Fields: []resource.Field{
			fields.Text("name", "Name"),
			fields.Integer("items_count", "Items Count", fields.Sortable()),
			fields.Integer("items_sum", "Items Sum", fields.Sortable()),
			fields.Float("items_avg", "Items Avg", fields.Sortable()),
			fields.Integer("items_min", "Items Min", fields.Sortable()),
			fields.Integer("items_max", "Items Max", fields.Sortable()),
		},
	}, laravelmodel.Options[aggSortParent]{
		Scope:     func(_ context.Context, q *model.Builder[aggSortParent]) *model.Builder[aggSortParent] { return q },
		Authorize: func(context.Context, resource.Operation, *aggSortParent) error { return nil },
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			if hideSum {
				return resource.AllFields().Hide("items_sum"), nil
			}
			return resource.AllFields(), nil
		},
	})
	if err != nil {
		t.Fatalf("compile agg resource: %v", err)
	}

	cases := []struct {
		key  string
		dir  string
		want []string
	}{
		{key: "items_count", dir: resource.Ascending, want: []string{"2", "3", "1"}},
		{key: "items_count", dir: resource.Descending, want: []string{"1", "3", "2"}},
		{key: "items_sum", dir: resource.Ascending, want: []string{"2", "1", "3"}},
		{key: "items_sum", dir: resource.Descending, want: []string{"3", "1", "2"}},
		{key: "items_avg", dir: resource.Ascending, want: []string{"1", "2", "3"}},
		{key: "items_min", dir: resource.Ascending, want: []string{"3", "1", "2"}},
		{key: "items_max", dir: resource.Descending, want: []string{"3", "2", "1"}},
	}

	for _, tc := range cases {
		page, err := compiled.List(ctx, resource.Query{
			Page: 1,
			Sort: resource.Sort{Key: tc.key, Direction: tc.dir},
		})
		if err != nil {
			t.Fatalf("List sort %s %s failed: %v", tc.key, tc.dir, err)
		}
		got := make([]string, len(page.Records))
		for i, r := range page.Records {
			got[i] = r.ID
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("sort %s %s IDs = %v, want %v", tc.key, tc.dir, got, tc.want)
		}
	}

	// Dynamic field policy hiding an aggregate forbids sorting by it.
	hideSum = true
	if _, err := compiled.List(ctx, resource.Query{
		Page: 1,
		Sort: resource.Sort{Key: "items_sum", Direction: resource.Descending},
	}); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("expected ErrInvalidQuery sorting hidden aggregate, got %v", err)
	}
}

type decimalUpdateModel struct {
	ID       int64
	Revision int64
	Rate     numeric.Decimal
	Discount *numeric.Decimal
}

func (decimalUpdateModel) TableName() string { return "decimal_update_models" }

func TestDecimalUpdateAndUnchangedNoPanic(t *testing.T) {
	t.Parallel()
	conn, err := db.Open(db.Config{
		URL:            "sqlite:" + filepath.Join(t.TempDir(), "decimal_v070.sqlite"),
		MaxConnections: 1,
	}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := accesscheck.Bind(conn.Context(t.Context()), dualAllowAllDecision{})
	for _, stmt := range []string{
		`CREATE TABLE decimal_update_models (
			id INTEGER PRIMARY KEY,
			revision INTEGER NOT NULL DEFAULT 1,
			rate TEXT NOT NULL DEFAULT '0',
			discount TEXT
		)`,
		`INSERT INTO decimal_update_models (id, revision, rate, discount) VALUES (1, 1, '12.50', '1.25'), (2, 1, '0', NULL)`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	compiled, err := laravelmodel.Compile(resource.Definition[decimalUpdateModel]{
		Key:         "decimal-items",
		Title:       "Decimal Items",
		Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{
			fields.Decimal("rate", "Rate", fields.Editable(), fields.Required()),
			fields.Decimal("discount", "Discount", fields.Editable()),
		},
	}, laravelmodel.Options[decimalUpdateModel]{
		Scope: func(_ context.Context, q *model.Builder[decimalUpdateModel]) *model.Builder[decimalUpdateModel] {
			return q
		},
		Authorize: func(context.Context, resource.Operation, *decimalUpdateModel) error { return nil },
	})
	if err != nil {
		t.Fatalf("compile decimal resource: %v", err)
	}

	// Submitting unchanged decimal values must not panic or bump revision.
	outcome, err := compiled.UpdateWithOutcome(ctx, "1", resource.Mutation{
		Revision: "1",
		Values: map[string]json.RawMessage{
			"rate":     json.RawMessage(`"12.50"`),
			"discount": json.RawMessage(`"1.25"`),
		},
	})
	if err != nil {
		t.Fatalf("unchanged decimal update failed: %v", err)
	}
	if outcome.Changed || outcome.Record.Revision != "1" {
		t.Fatalf("unchanged decimal should not write: changed=%v rev=%s", outcome.Changed, outcome.Record.Revision)
	}

	// Zero value vs parsed "0" must also be treated as unchanged without panicking.
	zeroOutcome, err := compiled.UpdateWithOutcome(ctx, "2", resource.Mutation{
		Revision: "1",
		Values: map[string]json.RawMessage{
			"rate":     json.RawMessage(`"0"`),
			"discount": json.RawMessage(`null`),
		},
	})
	if err != nil {
		t.Fatalf("unchanged zero decimal update failed: %v", err)
	}
	if zeroOutcome.Changed || zeroOutcome.Record.Revision != "1" {
		t.Fatalf("unchanged zero decimal should not write: changed=%v rev=%s", zeroOutcome.Changed, zeroOutcome.Record.Revision)
	}

	// Changing decimal value and clearing nullable decimal succeeds and bumps revision.
	changed, err := compiled.UpdateWithOutcome(ctx, "1", resource.Mutation{
		Revision: "1",
		Values: map[string]json.RawMessage{
			"rate":     json.RawMessage(`"19.75"`),
			"discount": json.RawMessage(`null`),
		},
	})
	if err != nil {
		t.Fatalf("changed decimal update failed: %v", err)
	}
	if !changed.Changed || changed.Record.Revision != "2" || changed.Record.Values["rate"] != "19.75" {
		t.Fatalf("unexpected changed decimal result: %+v", changed)
	}
}
