package laravelmodel_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type repAggOrder struct {
	ID       int64
	Revision int64
	Title    string
	Lines    []repAggLine `model:"has_many,foreign_key=order_id"`
}

func (repAggOrder) TableName() string { return "rep_agg_orders" }

type repAggLine struct {
	ID        int64
	Revision  int64
	OrderID   int64
	Quantity  int64
	Position  int64
	Tags      []repAggTag `model:"has_many,foreign_key=line_id"`
	TagsCount int64       `model:"count"`
}

func (repAggLine) TableName() string { return "rep_agg_lines" }

type repAggTag struct {
	ID     int64
	LineID int64
	Label  string
}

func (repAggTag) TableName() string { return "rep_agg_tags" }

func TestRepeaterAggregatesAndDisplayUsingParity(t *testing.T) {
	t.Parallel()

	conn, err := db.Open(db.Config{
		URL:            "sqlite:" + filepath.Join(t.TempDir(), "repeater_agg_display.sqlite"),
		MaxConnections: 1,
	}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := accesscheck.Bind(conn.Context(t.Context()), dualAllowAllDecision{})
	for _, stmt := range []string{
		`CREATE TABLE rep_agg_orders (id INTEGER PRIMARY KEY, revision INTEGER NOT NULL DEFAULT 1, title TEXT NOT NULL)`,
		`CREATE TABLE rep_agg_lines (
			id INTEGER PRIMARY KEY, revision INTEGER NOT NULL DEFAULT 1,
			order_id INTEGER NOT NULL, quantity INTEGER NOT NULL, position INTEGER NOT NULL
		)`,
		`CREATE TABLE rep_agg_tags (id INTEGER PRIMARY KEY, line_id INTEGER NOT NULL, label TEXT NOT NULL)`,
		`INSERT INTO rep_agg_orders (id, revision, title) VALUES (1, 1, 'Order A')`,
		`INSERT INTO rep_agg_lines (id, revision, order_id, quantity, position) VALUES (10, 1, 1, 7, 1), (11, 1, 1, 3, 2)`,
		`INSERT INTO rep_agg_tags (id, line_id, label) VALUES (1, 10, 'fragile'), (2, 10, 'rush')`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	childFields := []resource.Field{
		fields.Integer("quantity", "Quantity", fields.Editable(), fields.Required(),
			fields.DisplayUsing(func(r repAggLine) string {
				return fmt.Sprintf("formatted:%d", r.Quantity)
			})),
		fields.Integer("tags_count", "Tags Count"),
	}

	rootLines, err := laravelmodel.Compile(resource.Definition[repAggLine]{
		Key:         "rep-agg-lines",
		Title:       "Lines",
		Pagination:  datagrid.Pagination{DefaultSize: 10},
		Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields:      childFields,
	}, laravelmodel.Options[repAggLine]{
		Scope:     func(_ context.Context, q *model.Builder[repAggLine]) *model.Builder[repAggLine] { return q },
		Authorize: func(context.Context, resource.Operation, *repAggLine) error { return nil },
	})
	if err != nil {
		t.Fatalf("compile root line resource: %v", err)
	}

	orders, err := laravelmodel.Compile(resource.Definition[repAggOrder]{
		Key:         "rep-agg-orders",
		Title:       "Orders",
		Pagination:  datagrid.Pagination{DefaultSize: 10},
		Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields:      []resource.Field{fields.Text("title", "Title", fields.Editable(), fields.Required())},
	}, laravelmodel.Options[repAggOrder]{
		Scope:     func(_ context.Context, q *model.Builder[repAggOrder]) *model.Builder[repAggOrder] { return q },
		Authorize: func(context.Context, resource.Operation, *repAggOrder) error { return nil },
		Repeaters: []laravelmodel.Group[repAggOrder]{
			laravelmodel.Repeater[repAggOrder, repAggLine]("lines", "Lines").
				Revision("revision").Reorderable("position").
				Fields(childFields...).
				Authorize(func(context.Context, resource.Operation, repAggOrder, *repAggLine) error { return nil }),
		},
	})
	if err != nil {
		t.Fatalf("compile orders with repeater: %v", err)
	}

	// 1. Compare root ReadRecord against Repeater DetailGroups for both 2-tag and 0-tag rows.
	rootRow10, err := rootLines.ReadRecord(ctx, "10")
	if err != nil {
		t.Fatalf("root ReadRecord(10): %v", err)
	}
	rootRow11, err := rootLines.ReadRecord(ctx, "11")
	if err != nil {
		t.Fatalf("root ReadRecord(11): %v", err)
	}
	react := asCap[laravelmodel.ReactiveResource](t, orders)
	detail, err := react.DetailGroups(ctx, "1")
	if err != nil {
		t.Fatalf("DetailGroups(1): %v", err)
	}
	rows := detail.Initial.Rows["lines"]
	if len(rows) != 2 {
		t.Fatalf("expected 2 detail repeater rows, got %d", len(rows))
	}
	if fmt.Sprint(rows[0].Values["tags_count"]) != "2" || rows[0].Values["tags_count"] != rootRow10.Values["tags_count"] {
		t.Fatalf("row 0 tags_count mismatch: repeater=%#v root=%#v", rows[0].Values["tags_count"], rootRow10.Values["tags_count"])
	}
	if rows[0].Values["quantity"] != "formatted:7" || rows[0].Values["quantity"] != rootRow10.Values["quantity"] {
		t.Fatalf("row 0 quantity mismatch: repeater=%#v root=%#v", rows[0].Values["quantity"], rootRow10.Values["quantity"])
	}
	if fmt.Sprint(rows[1].Values["tags_count"]) != "0" || rows[1].Values["tags_count"] != rootRow11.Values["tags_count"] {
		t.Fatalf("row 1 tags_count mismatch: repeater=%#v root=%#v", rows[1].Values["tags_count"], rootRow11.Values["tags_count"])
	}
	if rows[1].Values["quantity"] != "formatted:3" || rows[1].Values["quantity"] != rootRow11.Values["quantity"] {
		t.Fatalf("row 1 quantity mismatch: repeater=%#v root=%#v", rows[1].Values["quantity"], rootRow11.Values["quantity"])
	}

	// 2. Edit form preview MUST keep raw numeric quantity (not DisplayUsing string).
	orderRec, err := orders.Form(ctx, "1", resource.Update)
	if err != nil {
		t.Fatalf("orders Form(1): %v", err)
	}
	form, err := react.ReactiveForm(ctx, "1", orderRec)
	if err != nil {
		t.Fatalf("ReactiveForm(1): %v", err)
	}
	editRows := form.Initial.Rows["lines"]
	if len(editRows) != 2 || fmt.Sprint(editRows[0].Values["quantity"]) != "7" || fmt.Sprint(editRows[1].Values["quantity"]) != "3" {
		t.Fatalf("edit form must preserve raw numeric values, got %+v", editRows)
	}

	// 3. Save an update through the parent and re-open DetailGroups to verify updated display and intact aggregates.
	if _, err := orders.Update(ctx, "1", resource.Mutation{
		Revision: "1",
		Values:   map[string]json.RawMessage{"title": json.RawMessage(`"Order A Updated"`)},
		Repeaters: map[string][]resource.RowInput{
			"lines": {
				{ID: "10", Revision: "1", Values: map[string]json.RawMessage{"quantity": json.RawMessage(`9`)}},
				{ID: "11", Revision: "1", Values: map[string]json.RawMessage{"quantity": json.RawMessage(`3`)}},
			},
		},
	}); err != nil {
		t.Fatalf("orders Update failed: %v", err)
	}
	reopened, err := react.DetailGroups(ctx, "1")
	if err != nil {
		t.Fatalf("DetailGroups after Update: %v", err)
	}
	afterRows := reopened.Initial.Rows["lines"]
	if fmt.Sprint(afterRows[0].Values["tags_count"]) != "2" || afterRows[0].Values["quantity"] != "formatted:9" {
		t.Fatalf("unexpected reopened row 0 after Update: %+v", afterRows[0].Values)
	}
}

type repChoiceOrder struct {
	ID       int64
	Revision int64
	Title    string
	Lines    []repChoiceLine `model:"has_many,foreign_key=order_id"`
}

func (repChoiceOrder) TableName() string { return "rep_choice_orders" }

type repChoiceCategory struct {
	ID   int64
	Name string
}

func (repChoiceCategory) TableName() string { return "rep_choice_categories" }

type repChoiceTarget struct {
	ID    int64
	Title string
}

func (repChoiceTarget) TableName() string { return "rep_choice_targets" }

type repChoiceLine struct {
	ID           int64
	Revision     int64
	OrderID      int64
	Label        string
	ROCatID      int64
	ROCat        *repChoiceCategory `model:"belongs_to,foreign_key=ro_cat_id"`
	RWCatID      int64
	RWCat        *repChoiceCategory `model:"belongs_to,foreign_key=rw_cat_id"`
	ROTargetType string
	ROTargetID   int64
	ROTarget     any `model:"morph_to"`
	RWTargetType string
	RWTargetID   int64
	RWTarget     any `model:"morph_to"`
}

func (repChoiceLine) TableName() string { return "rep_choice_lines" }

func TestRepeaterReadOnlyBelongsToAndMorphToSkipChoiceQueries(t *testing.T) {
	t.Parallel()

	conn, err := db.Open(db.Config{
		URL:            "sqlite:" + filepath.Join(t.TempDir(), "repeater_ro_choices.sqlite"),
		MaxConnections: 1,
	}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := accesscheck.Bind(conn.Context(t.Context()), dualAllowAllDecision{})
	for _, stmt := range []string{
		`CREATE TABLE rep_choice_orders (id INTEGER PRIMARY KEY, revision INTEGER NOT NULL DEFAULT 1, title TEXT NOT NULL)`,
		`CREATE TABLE rep_choice_categories (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE rep_choice_targets (id INTEGER PRIMARY KEY, title TEXT NOT NULL)`,
		`CREATE TABLE rep_choice_lines (
			id INTEGER PRIMARY KEY,
			revision INTEGER NOT NULL DEFAULT 1,
			order_id INTEGER NOT NULL,
			label TEXT NOT NULL,
			ro_cat_id INTEGER NOT NULL DEFAULT 0,
			rw_cat_id INTEGER NOT NULL DEFAULT 0,
			ro_target_type TEXT NOT NULL DEFAULT '',
			ro_target_id INTEGER NOT NULL DEFAULT 0,
			rw_target_type TEXT NOT NULL DEFAULT '',
			rw_target_id INTEGER NOT NULL DEFAULT 0
		)`,
		`INSERT INTO rep_choice_orders (id, revision, title) VALUES (1, 1, 'Order 1')`,
		`INSERT INTO rep_choice_categories (id, name) VALUES (1, 'Cat 1'), (2, 'Cat 2')`,
		`INSERT INTO rep_choice_targets (id, title) VALUES (1, 'Target 1')`,
		`INSERT INTO rep_choice_lines (
			id, revision, order_id, label, ro_cat_id, rw_cat_id,
			ro_target_type, ro_target_id, rw_target_type, rw_target_id
		) VALUES (10, 1, 1, 'Row 1', 1, 2, 'target', 1, 'target', 1)`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	var roCatCalls, rwCatCalls, roMorphCalls, rwMorphCalls atomic.Int32

	orders, err := laravelmodel.Compile(resource.Definition[repChoiceOrder]{
		Key:         "rep-choice-orders",
		Title:       "Choice Orders",
		Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields:      []resource.Field{fields.Text("title", "Title", fields.Editable(), fields.Required())},
	}, laravelmodel.Options[repChoiceOrder]{
		Scope:     func(_ context.Context, q *model.Builder[repChoiceOrder]) *model.Builder[repChoiceOrder] { return q },
		Authorize: func(context.Context, resource.Operation, *repChoiceOrder) error { return nil },
		Repeaters: []laravelmodel.Group[repChoiceOrder]{
			laravelmodel.Repeater[repChoiceOrder, repChoiceLine]("lines", "Lines").
				Revision("revision").
				Fields(fields.Text("label", "Label", fields.Editable(), fields.Required())).
				Relations(
					laravelmodel.BelongsTo[repChoiceLine, repChoiceCategory](
						"ro_cat_id", "Read-only Category", "ro_cat",
						func(_ context.Context, q *model.Builder[repChoiceCategory]) *model.Builder[repChoiceCategory] {
							roCatCalls.Add(1)
							return q.Where("id", ">", 0)
						},
						func(c repChoiceCategory) string { return c.Name },
					),
					laravelmodel.BelongsTo[repChoiceLine, repChoiceCategory](
						"rw_cat_id", "Editable Category", "rw_cat",
						func(_ context.Context, q *model.Builder[repChoiceCategory]) *model.Builder[repChoiceCategory] {
							rwCatCalls.Add(1)
							return q.Where("id", ">", 0)
						},
						func(c repChoiceCategory) string { return c.Name },
						fields.Editable(),
					),
					laravelmodel.MorphToSelect[repChoiceLine]("ro_target", "Read-only Target", "ro_target", []laravelmodel.MorphTarget{
						laravelmodel.MorphOption[repChoiceTarget]("target", "Target",
							func(_ context.Context, q *model.Builder[repChoiceTarget]) *model.Builder[repChoiceTarget] {
								roMorphCalls.Add(1)
								return q.Where("id", ">", 0)
							},
							func(v repChoiceTarget) string { return v.Title }),
					}),
					laravelmodel.MorphToSelect[repChoiceLine]("rw_target", "Editable Target", "rw_target", []laravelmodel.MorphTarget{
						laravelmodel.MorphOption[repChoiceTarget]("target", "Target",
							func(_ context.Context, q *model.Builder[repChoiceTarget]) *model.Builder[repChoiceTarget] {
								rwMorphCalls.Add(1)
								return q.Where("id", ">", 0)
							},
							func(v repChoiceTarget) string { return v.Title }),
					}, fields.Editable()),
				).
				Authorize(func(context.Context, resource.Operation, repChoiceOrder, *repChoiceLine) error { return nil }),
		},
	})
	if err != nil {
		t.Fatalf("compile orders with ro/rw repeater relations: %v", err)
	}

	react := asCap[laravelmodel.ReactiveResource](t, orders)

	// 1. PreviewForm for Create (brand new child row): read-only BelongsTo & MorphTo must issue 0 queries & 0 choices.
	createPrev, err := react.PreviewForm(ctx, "", resource.Mutation{
		Repeaters: map[string][]resource.RowInput{
			"lines": {{Values: map[string]json.RawMessage{"label": json.RawMessage(`"New Row"`)}}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("PreviewForm(create): %v", err)
	}
	createRow := createPrev.Rows["lines"][0]
	if roCatCalls.Load() != 0 || roMorphCalls.Load() != 0 {
		t.Fatalf("create preview queried read-only choice sources: roCat=%d roMorph=%d", roCatCalls.Load(), roMorphCalls.Load())
	}
	if _, has := createRow.Choices["ro_cat_id"]; has {
		t.Fatalf("create preview unexpectedly returned choices for read-only BelongsTo: %+v", createRow.Choices["ro_cat_id"])
	}
	if _, has := createRow.Choices["ro_target"]; has {
		t.Fatalf("create preview unexpectedly returned choices for read-only MorphTo: %+v", createRow.Choices["ro_target"])
	}
	if rwCatCalls.Load() == 0 || rwMorphCalls.Load() == 0 ||
		len(createRow.Choices["rw_cat_id"]) != 2 || len(createRow.Choices["rw_target"]) != 1 {
		t.Fatalf("create preview missing writable choices: rwCat=%d rwMorph=%d choices=%+v",
			rwCatCalls.Load(), rwMorphCalls.Load(), createRow.Choices)
	}

	// 2. PreviewForm for Update (existing child row): read-only BelongsTo & MorphTo still issue 0 queries & 0 choices.
	rwCatCalls.Store(0)
	rwMorphCalls.Store(0)
	updatePrev, err := react.PreviewForm(ctx, "1", resource.Mutation{
		Revision: "1",
		Repeaters: map[string][]resource.RowInput{
			"lines": {{ID: "10", Revision: "1", Values: map[string]json.RawMessage{"label": json.RawMessage(`"Row 1"`)}}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("PreviewForm(update): %v", err)
	}
	updateRow := updatePrev.Rows["lines"][0]
	if roCatCalls.Load() != 0 || roMorphCalls.Load() != 0 {
		t.Fatalf("update preview queried read-only choice sources: roCat=%d roMorph=%d", roCatCalls.Load(), roMorphCalls.Load())
	}
	if _, has := updateRow.Choices["ro_cat_id"]; has {
		t.Fatalf("update preview unexpectedly returned choices for read-only BelongsTo: %+v", updateRow.Choices["ro_cat_id"])
	}
	if _, has := updateRow.Choices["ro_target"]; has {
		t.Fatalf("update preview unexpectedly returned choices for read-only MorphTo: %+v", updateRow.Choices["ro_target"])
	}
	if rwCatCalls.Load() == 0 || rwMorphCalls.Load() == 0 ||
		len(updateRow.Choices["rw_cat_id"]) != 2 || len(updateRow.Choices["rw_target"]) != 1 {
		t.Fatalf("update preview missing writable choices: rwCat=%d rwMorph=%d choices=%+v",
			rwCatCalls.Load(), rwMorphCalls.Load(), updateRow.Choices)
	}
}
