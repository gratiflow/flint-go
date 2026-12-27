package laravelmodel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type dualCategory struct {
	ID           int64
	Revision     int64
	Name         string
	Code         string
	Priority     int64
	InternalNote string
	Archived     bool
}

func (dualCategory) TableName() string { return "dual_categories" }

type renameActiveInput struct {
	Title string
}

type reopenArchivedInput struct {
	Reason string
}

type dualAllowAllDecision struct{}

func (dualAllowAllDecision) Check(context.Context, string, ...rbac.ScopeRef) error { return nil }
func (dualAllowAllDecision) Grants(context.Context, string) ([]rbac.ScopeRef, error) {
	return []rbac.ScopeRef{{}}, nil
}
func (dualAllowAllDecision) AllowsMutation() bool { return true }

func dualCategoryBaseDef(key, title string) resource.Definition[dualCategory] {
	return resource.Definition[dualCategory]{
		Key:         key,
		Title:       title,
		Pagination:  datagrid.Pagination{DefaultSize: 10},
		Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{
			fields.Integer("id", "ID"),
			fields.Text("name", "Name", fields.Editable(), fields.Required(), fields.Sortable(), fields.Searchable()),
			fields.Text("code", "Code", fields.Editable(), fields.Required(), fields.Filterable()),
			fields.Integer("priority", "Priority", fields.Editable(), fields.Sortable()),
			fields.Text("internal_note", "Internal Note", fields.Editable()),
			fields.Boolean("archived", "Archived", fields.Editable()),
		},
	}
}

func TestOptionConstructorsFailClosed(t *testing.T) {
	t.Parallel()

	allow := func(context.Context, resource.Operation, *dualCategory) error { return nil }
	scope := func(_ context.Context, q *model.Builder[dualCategory]) *model.Builder[dualCategory] { return q }

	cases := []struct {
		name string
		opts laravelmodel.Options[dualCategory]
		want string
	}{
		{
			name: "zero ExportOptions",
			opts: laravelmodel.Options[dualCategory]{
				Scope:     scope,
				Authorize: allow,
				Export:    &laravelmodel.ExportOptions[dualCategory]{},
			},
			want: "operations.Export",
		},
		{
			name: "zero ImportOptions",
			opts: laravelmodel.Options[dualCategory]{
				Scope:     scope,
				Authorize: allow,
				Import:    &laravelmodel.ImportOptions[dualCategory]{},
			},
			want: "operations.Import",
		},
		{
			name: "zero HistoryOptions",
			opts: laravelmodel.Options[dualCategory]{
				Scope:     scope,
				Authorize: allow,
				History:   &laravelmodel.HistoryOptions[dualCategory]{},
			},
			want: "history.For",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			def := dualCategoryBaseDef("dual-check", "Dual Check")
			_, err := laravelmodel.Compile(def, tc.opts)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error mentioning %q, got %v", tc.want, err)
			}
		})
	}
}

func compileDualCategoryPair(t *testing.T) (active, archived laravelmodel.Compiled) {
	t.Helper()
	allow := func(context.Context, resource.Operation, *dualCategory) error { return nil }

	activeDef := dualCategoryBaseDef("active-categories", "Active Categories")
	activeDef.BatchEdit = []string{"priority"}
	activeOpts := laravelmodel.Options[dualCategory]{
		Scope: func(_ context.Context, q *model.Builder[dualCategory]) *model.Builder[dualCategory] {
			return q.WhereEq("archived", false)
		},
		Authorize: allow,
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			return resource.AllFields().Hide("internal_note"), nil
		},
		AuthorizeRecordFields: func(_ context.Context, row dualCategory) (resource.FieldPolicy, error) {
			if row.Code == "locked" {
				return resource.AllFields().ReadOnly("priority"), nil
			}
			return resource.AllFields(), nil
		},
		Export: laravelmodel.Export[dualCategory]().
			Fields("id", "name", "priority").
			Formats(excel.CSV).
			Limits(20, 4096).
			Authorize(func(context.Context) error { return nil }),
		Import: laravelmodel.Import[dualCategory]().
			Fields("code", "name", "priority").
			MatchBy("code").
			AllowUpdate().
			Formats(excel.CSV).
			Limits(25, 8192).
			Authorize(func(context.Context) error { return nil }),
		History: laravelmodel.History[dualCategory]().
			Fields("name", "priority").
			TrackActions(),
		Actions: []laravelmodel.RecordAction[dualCategory]{
			laravelmodel.FormAction[dualCategory, renameActiveInput]("rename-active", "Rename Active").
				Authorize(func(context.Context, dualCategory) error { return nil }).
				Writes("name").
				Fields(fields.Text("title", "Title", fields.Required())).
				Handle(func(_ context.Context, _ dualCategory, in renameActiveInput) (map[string]any, error) {
					return map[string]any{"name": in.Title}, nil
				}),
		},
		CollectionActions: []laravelmodel.CollectionAction{
			{
				Key:   "ping_active",
				Label: "Ping Active",
				Run: func(context.Context, map[string]any) (resource.ActionEffect, error) {
					return resource.ActionEffect{Notice: "active-ok"}, nil
				},
			},
		},
	}

	archivedDef := dualCategoryBaseDef("archived-categories", "Archived Categories")
	archivedDef.BatchEdit = []string{"code"}
	archivedOpts := laravelmodel.Options[dualCategory]{
		Scope: func(_ context.Context, q *model.Builder[dualCategory]) *model.Builder[dualCategory] {
			return q.WhereEq("archived", true)
		},
		Authorize: allow,
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			return resource.AllFields().Hide("priority"), nil
		},
		AuthorizeRecordFields: func(_ context.Context, row dualCategory) (resource.FieldPolicy, error) {
			if row.Code == "sealed" {
				return resource.AllFields().ReadOnly("internal_note"), nil
			}
			return resource.AllFields(), nil
		},
		Export: laravelmodel.Export[dualCategory]().
			Fields("id", "code", "internal_note").
			Formats(excel.CSV, excel.XLSX).
			Limits(50, 16384).
			Authorize(func(context.Context) error { return nil }),
		Import: laravelmodel.Import[dualCategory]().
			Fields("code", "internal_note").
			MatchBy("code").
			AllowUpdate().
			Formats(excel.XLSX).
			Limits(10, 2048).
			Authorize(func(context.Context) error { return nil }),
		History: laravelmodel.History[dualCategory]().
			Fields("name", "internal_note").
			Mask("internal_note"),
		Actions: []laravelmodel.RecordAction[dualCategory]{
			laravelmodel.FormAction[dualCategory, reopenArchivedInput]("reopen-archived", "Reopen Archived").
				Authorize(func(context.Context, dualCategory) error { return nil }).
				Writes("name").
				Fields(fields.Text("reason", "Reason", fields.Required())).
				Handle(func(_ context.Context, _ dualCategory, in reopenArchivedInput) (map[string]any, error) {
					return map[string]any{"name": in.Reason}, nil
				}),
		},
		CollectionActions: []laravelmodel.CollectionAction{
			{
				Key:   "ping_archived",
				Label: "Ping Archived",
				Run: func(context.Context, map[string]any) (resource.ActionEffect, error) {
					return resource.ActionEffect{Notice: "archived-ok"}, nil
				},
			},
		},
	}

	var err error
	active, err = laravelmodel.Compile(activeDef, activeOpts)
	if err != nil {
		t.Fatalf("compile active: %v", err)
	}
	archived, err = laravelmodel.Compile(archivedDef, archivedOpts)
	if err != nil {
		t.Fatalf("compile archived: %v", err)
	}
	return active, archived
}

func openDualCategoryDB(tb testing.TB) context.Context {
	tb.Helper()
	conn, err := db.Open(db.Config{
		URL:            "sqlite:" + filepath.Join(tb.TempDir(), "dual.sqlite"),
		MaxConnections: 1,
	}, sqlite.Driver)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = conn.Close() })
	ctx := accesscheck.Bind(conn.Context(tb.Context()), dualAllowAllDecision{})
	if _, err := db.Exec(ctx, `CREATE TABLE dual_categories (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		revision INTEGER NOT NULL DEFAULT 1,
		name TEXT NOT NULL,
		code TEXT NOT NULL,
		priority INTEGER NOT NULL DEFAULT 0,
		internal_note TEXT NOT NULL DEFAULT '',
		archived BOOLEAN NOT NULL DEFAULT 0
	)`); err != nil {
		tb.Fatal(err)
	}
	return ctx
}

func TestSameTypeDualRegistrationIsolation(t *testing.T) {
	t.Parallel()
	ctx := openDualCategoryDB(t)
	if _, err := db.Exec(ctx, `INSERT INTO dual_categories
		(id, revision, name, code, priority, internal_note, archived) VALUES
		(1, 1, 'Electronics', 'elec', 10, 'secret-active', 0),
		(2, 1, 'Locked Cat', 'locked', 20, 'secret-locked', 0),
		(3, 1, 'Old Toys', 'toys', 30, 'arch-note', 1),
		(4, 1, 'Sealed Cat', 'sealed', 40, 'sealed-note', 1)`); err != nil {
		t.Fatal(err)
	}

	active, archived := compileDualCategoryPair(t)

	// Static metadata, Export, Import, BatchEdit, and ReadPlan isolation.
	if active.Definition().Key != "active-categories" || archived.Definition().Key != "archived-categories" {
		t.Fatalf("unexpected keys: %q vs %q", active.Definition().Key, archived.Definition().Key)
	}
	if !slices.Equal(active.Definition().BatchEdit, []string{"priority"}) ||
		!slices.Equal(archived.Definition().BatchEdit, []string{"code"}) {
		t.Fatalf("batch edit leaked across same-type stores: %v vs %v",
			active.Definition().BatchEdit, archived.Definition().BatchEdit)
	}

	activeExp := asCap[laravelmodel.Exportable](t, active)
	archivedExp := asCap[laravelmodel.Exportable](t, archived)
	if !slices.Equal(activeExp.ExportFields(), []string{"id", "name", "priority"}) ||
		!slices.Equal(archivedExp.ExportFields(), []string{"id", "code", "internal_note"}) {
		t.Fatalf("export fields leaked: %v vs %v", activeExp.ExportFields(), archivedExp.ExportFields())
	}
	if !slices.Equal(activeExp.ExportFormats(), []excel.Format{excel.CSV}) ||
		!slices.Equal(archivedExp.ExportFormats(), []excel.Format{excel.CSV, excel.XLSX}) {
		t.Fatalf("export formats leaked: %v vs %v", activeExp.ExportFormats(), archivedExp.ExportFormats())
	}

	activeImp := asCap[laravelmodel.Importable](t, active)
	archivedImp := asCap[laravelmodel.Importable](t, archived)
	if !slices.Equal(activeImp.ImportFormats(), []excel.Format{excel.CSV}) ||
		!slices.Equal(archivedImp.ImportFormats(), []excel.Format{excel.XLSX}) {
		t.Fatalf("import formats leaked: %v vs %v", activeImp.ImportFormats(), archivedImp.ImportFormats())
	}
	if activeImp.ImportMaxBytes() != 8192 || archivedImp.ImportMaxBytes() != 2048 {
		t.Fatalf("import max bytes leaked: %d vs %d", activeImp.ImportMaxBytes(), archivedImp.ImportMaxBytes())
	}

	activePlan, err := laravelmodel.CompileRead(active, laravelmodel.ReadSpec{
		Key:    "active-categories",
		List:   []string{"id", "name", "priority", "internal_note"},
		Detail: []string{"id", "name", "priority", "internal_note"},
	})
	if err != nil {
		t.Fatalf("compile active read plan: %v", err)
	}
	archivedPlan, err := laravelmodel.CompileRead(archived, laravelmodel.ReadSpec{
		Key:    "archived-categories",
		List:   []string{"id", "code", "priority", "internal_note"},
		Detail: []string{"id", "code", "priority", "internal_note"},
	})
	if err != nil {
		t.Fatalf("compile archived read plan: %v", err)
	}

	// Concurrent reads, exports, collection actions, and MCP ReadPlans across both same-type stores.
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			page, err := active.List(ctx, resource.Query{})
			if err != nil {
				errCh <- fmt.Errorf("active list: %w", err)
				return
			}
			if len(page.Records) != 2 {
				errCh <- fmt.Errorf("active list count = %d, want 2", len(page.Records))
				return
			}
			for _, rec := range page.Records {
				if _, leaked := rec.Values["internal_note"]; leaked {
					errCh <- fmt.Errorf("active list leaked hidden internal_note: %+v", rec.Values)
					return
				}
				if _, hasPriority := rec.Values["priority"]; !hasPriority {
					errCh <- fmt.Errorf("active list missing priority: %+v", rec.Values)
					return
				}
			}
			var csvBuf bytes.Buffer
			if _, err := activeExp.Export(ctx, resource.Query{}, laravelmodel.ExportSelection{}, excel.CSV, "", &csvBuf, 20); err != nil {
				errCh <- fmt.Errorf("active export: %w", err)
				return
			}
			if strings.Contains(csvBuf.String(), "Old Toys") || !strings.Contains(csvBuf.String(), "Electronics") {
				errCh <- fmt.Errorf("active export leaked rows: %q", csvBuf.String())
				return
			}
			readPage, err := activePlan.List(ctx, resource.Query{})
			if err != nil {
				errCh <- fmt.Errorf("active read plan: %w", err)
				return
			}
			if len(readPage.Items) != 2 {
				errCh <- fmt.Errorf("active read plan count = %d, want 2", len(readPage.Items))
				return
			}
			if _, leaked := readPage.Items[0]["internal_note"]; leaked {
				errCh <- fmt.Errorf("active read plan leaked hidden internal_note")
				return
			}
			cacts, err := asCap[laravelmodel.CollectionActionExecutable](t, active).AuthorizedCollectionActions(ctx)
			if err != nil || len(cacts) != 1 || cacts[0].Key != "ping_active" {
				errCh <- fmt.Errorf("active collection actions = %+v, %v", cacts, err)
				return
			}
		}()

		go func() {
			defer wg.Done()
			page, err := archived.List(ctx, resource.Query{})
			if err != nil {
				errCh <- fmt.Errorf("archived list: %w", err)
				return
			}
			if len(page.Records) != 2 {
				errCh <- fmt.Errorf("archived list count = %d, want 2", len(page.Records))
				return
			}
			for _, rec := range page.Records {
				if _, leaked := rec.Values["priority"]; leaked {
					errCh <- fmt.Errorf("archived list leaked hidden priority: %+v", rec.Values)
					return
				}
				if _, hasNote := rec.Values["internal_note"]; !hasNote {
					errCh <- fmt.Errorf("archived list missing internal_note: %+v", rec.Values)
					return
				}
			}
			var csvBuf bytes.Buffer
			if _, err := archivedExp.Export(ctx, resource.Query{}, laravelmodel.ExportSelection{}, excel.CSV, "", &csvBuf, 50); err != nil {
				errCh <- fmt.Errorf("archived export: %w", err)
				return
			}
			if strings.Contains(csvBuf.String(), "Electronics") || !strings.Contains(csvBuf.String(), "arch-note") {
				errCh <- fmt.Errorf("archived export leaked rows: %q", csvBuf.String())
				return
			}
			readPage, err := archivedPlan.List(ctx, resource.Query{})
			if err != nil {
				errCh <- fmt.Errorf("archived read plan: %w", err)
				return
			}
			if len(readPage.Items) != 2 {
				errCh <- fmt.Errorf("archived read plan count = %d, want 2", len(readPage.Items))
				return
			}
			if _, leaked := readPage.Items[0]["priority"]; leaked {
				errCh <- fmt.Errorf("archived read plan leaked hidden priority")
				return
			}
			cacts, err := asCap[laravelmodel.CollectionActionExecutable](t, archived).AuthorizedCollectionActions(ctx)
			if err != nil || len(cacts) != 1 || cacts[0].Key != "ping_archived" {
				errCh <- fmt.Errorf("archived collection actions = %+v, %v", cacts, err)
				return
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Record-level field policy + Action isolation across same-type stores.
	activeAct := asCap[laravelmodel.ActionExecutable](t, active)
	archivedAct := asCap[laravelmodel.ActionExecutable](t, archived)

	// Cross-resource action keys must fail with ErrNotFound.
	if _, err := activeAct.ExecuteAction(ctx, laravelmodel.ActionRequest{
		Key:     "reopen-archived",
		Records: []resource.RevisionedID{{ID: "1", Revision: "1"}},
		Raw:     map[string]json.RawMessage{"reason": json.RawMessage(`"nope"`)},
	}); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("active accepted archived action: %v", err)
	}
	if _, err := archivedAct.ExecuteAction(ctx, laravelmodel.ActionRequest{
		Key:     "rename-active",
		Records: []resource.RevisionedID{{ID: "3", Revision: "1"}},
		Raw:     map[string]json.RawMessage{"title": json.RawMessage(`"nope"`)},
	}); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("archived accepted active action: %v", err)
	}

	// Valid actions execute strictly against their own scoped rows and form inputs.
	if res, err := activeAct.ExecuteAction(ctx, laravelmodel.ActionRequest{
		Key:     "rename-active",
		Records: []resource.RevisionedID{{ID: "1", Revision: "1"}},
		Raw:     map[string]json.RawMessage{"title": json.RawMessage(`"Renamed Elec"`)},
	}); err != nil || res.Changed != 1 {
		t.Fatalf("active form action failed: %+v, %v", res, err)
	}
	if res, err := archivedAct.ExecuteAction(ctx, laravelmodel.ActionRequest{
		Key:     "reopen-archived",
		Records: []resource.RevisionedID{{ID: "3", Revision: "1"}},
		Raw:     map[string]json.RawMessage{"reason": json.RawMessage(`"restored note"`)},
	}); err != nil || res.Changed != 1 {
		t.Fatalf("archived form action failed: %+v, %v", res, err)
	}

	// Record-specific field policy isolation: locked active row blocks priority edit,
	// while sealed archived row blocks internal_note edit (both fail with field_readonly).
	_, err = active.Update(ctx, "2", resource.Mutation{
		Revision: "1",
		Values:   map[string]json.RawMessage{"priority": json.RawMessage(`99`)},
	})
	assertValidationCode(t, err, "priority", "field_readonly")
	_, err = archived.Update(ctx, "4", resource.Mutation{
		Revision: "1",
		Values:   map[string]json.RawMessage{"internal_note": json.RawMessage(`"tamper"`)},
	})
	assertValidationCode(t, err, "internal_note", "field_readonly")

	// Unlocked rows succeed independently on their respective allowed fields.
	if _, err := active.Update(ctx, "1", resource.Mutation{
		Revision: "2",
		Values:   map[string]json.RawMessage{"priority": json.RawMessage(`77`)},
	}); err != nil {
		t.Fatalf("active unlocked update failed: %v", err)
	}
	if _, err := archived.Update(ctx, "3", resource.Mutation{
		Revision: "2",
		Values:   map[string]json.RawMessage{"internal_note": json.RawMessage(`"updated-archived"`)},
	}); err != nil {
		t.Fatalf("archived unlocked update failed: %v", err)
	}

	// Collection actions execute independently.
	activeCA := asCap[laravelmodel.CollectionActionExecutable](t, active)
	archivedCA := asCap[laravelmodel.CollectionActionExecutable](t, archived)
	if eff, err := activeCA.ExecuteCollectionAction(ctx, "ping_active", nil, false); err != nil || eff.Notice != "active-ok" {
		t.Fatalf("active collection action: %+v, %v", eff, err)
	}
	if eff, err := archivedCA.ExecuteCollectionAction(ctx, "ping_archived", nil, false); err != nil || eff.Notice != "archived-ok" {
		t.Fatalf("archived collection action: %+v, %v", eff, err)
	}
}

func BenchmarkCRUDListReadUpdate(b *testing.B) {
	ctx := openDualCategoryDB(b)
	for i := 1; i <= 50; i++ {
		if _, err := db.Exec(ctx,
			`INSERT INTO dual_categories (id, revision, name, code, priority, internal_note, archived) VALUES (?, 1, ?, ?, ?, ?, 0)`,
			i, fmt.Sprintf("Category %d", i), fmt.Sprintf("cat-%d", i), i*10, "note",
		); err != nil {
			b.Fatal(err)
		}
	}

	def := dualCategoryBaseDef("bench-categories", "Bench Categories")
	def.BatchEdit = []string{"priority"}
	compiled, err := laravelmodel.Compile(def, laravelmodel.Options[dualCategory]{
		Scope: func(_ context.Context, q *model.Builder[dualCategory]) *model.Builder[dualCategory] {
			return q.WhereEq("archived", false)
		},
		Authorize: func(context.Context, resource.Operation, *dualCategory) error { return nil },
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			return resource.AllFields().Hide("internal_note"), nil
		},
		Export: laravelmodel.Export[dualCategory]().
			Fields("id", "name", "priority").
			Formats(excel.CSV).
			Authorize(func(context.Context) error { return nil }),
		Import: laravelmodel.Import[dualCategory]().
			Fields("code", "name", "priority").
			MatchBy("code").
			AllowUpdate().
			Formats(excel.CSV).
			Authorize(func(context.Context) error { return nil }),
		History: laravelmodel.History[dualCategory]().
			Fields("name", "priority"),
	})
	if err != nil {
		b.Fatal(err)
	}

	b.Run("List", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if _, err := compiled.List(ctx, resource.Query{Page: 1, PageSize: 10}); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Read", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if _, err := compiled.ReadRecord(ctx, "1"); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Update", func(b *testing.B) {
		if _, err := db.Exec(ctx, `UPDATE dual_categories SET revision = 1 WHERE id = 1`); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		rev := int64(1)
		b.ResetTimer()
		for b.Loop() {
			rec, err := compiled.Update(ctx, "1", resource.Mutation{
				Revision: fmt.Sprintf("%d", rev),
				Values:   map[string]json.RawMessage{"priority": json.RawMessage(fmt.Sprintf("%d", rev+100))},
			})
			if err != nil {
				b.Fatal(err)
			}
			if rec.ID != "1" {
				b.Fatalf("unexpected record ID %q", rec.ID)
			}
			rev++
		}
	})
}
