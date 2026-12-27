package laravelmodel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	audit "github.com/assurrussa/laravel-go-audit"
	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/importing"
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

func TestOptionStructLiteralsMatchConstructors(t *testing.T) {
	t.Parallel()

	allow := func(context.Context, resource.Operation, *dualCategory) error { return nil }
	scope := func(_ context.Context, q *model.Builder[dualCategory]) *model.Builder[dualCategory] { return q }
	allowOp := func(context.Context) error { return nil }
	allowView := func(context.Context, dualCategory) error { return nil }

	// 1. Bare zero Export/Import literals fail with the exact same validation error as empty constructors.
	for _, tc := range []struct {
		name    string
		factory laravelmodel.Options[dualCategory]
		literal laravelmodel.Options[dualCategory]
	}{
		{
			name: "zero ExportOptions",
			factory: laravelmodel.Options[dualCategory]{
				Scope: scope, Authorize: allow, Export: laravelmodel.Export[dualCategory](),
			},
			literal: laravelmodel.Options[dualCategory]{
				Scope: scope, Authorize: allow, Export: &laravelmodel.ExportOptions[dualCategory]{},
			},
		},
		{
			name: "zero ImportOptions",
			factory: laravelmodel.Options[dualCategory]{
				Scope: scope, Authorize: allow, Import: laravelmodel.Import[dualCategory](),
			},
			literal: laravelmodel.Options[dualCategory]{
				Scope: scope, Authorize: allow, Import: &laravelmodel.ImportOptions[dualCategory]{},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			def := dualCategoryBaseDef("dual-check", "Dual Check")
			_, ferr := laravelmodel.Compile(def, tc.factory)
			_, lerr := laravelmodel.Compile(def, tc.literal)
			if ferr == nil || lerr == nil {
				t.Fatalf("expected both factory and bare literal to fail validation: factory=%v literal=%v", ferr, lerr)
			}
			if ferr.Error() != lerr.Error() {
				t.Fatalf("validation error mismatch: factory=%q literal=%q", ferr.Error(), lerr.Error())
			}
		})
	}

	// 2. Configured struct literals and bare &HistoryOptions{} match constructor execution end-to-end.
	verifyOptionLiteralExecutionParity(t, scope, allow, allowOp, allowView)
}

func verifyOptionLiteralExecutionParity(
	t *testing.T,
	scope func(context.Context, *model.Builder[dualCategory]) *model.Builder[dualCategory],
	allow func(context.Context, resource.Operation, *dualCategory) error,
	allowOp func(context.Context) error,
	allowView func(context.Context, dualCategory) error,
) {
	t.Helper()
	conn, err := db.Open(db.Config{
		URL:            "sqlite:" + filepath.Join(t.TempDir(), "option_literals.sqlite"),
		MaxConnections: 1,
	}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Exec(conn.Context(t.Context()), `CREATE TABLE dual_categories (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		revision INTEGER NOT NULL DEFAULT 1,
		name TEXT NOT NULL,
		code TEXT NOT NULL UNIQUE,
		priority INTEGER NOT NULL DEFAULT 0,
		internal_note TEXT NOT NULL DEFAULT '',
		archived INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatal(err)
	}
	const seedSQL = `INSERT INTO dual_categories
		(id, revision, name, code, priority, internal_note, archived)
		VALUES (1, 1, 'Alpha', 'alpha', 10, '', 0)`
	if _, err := db.Exec(conn.Context(t.Context()), seedSQL); err != nil {
		t.Fatal(err)
	}

	ctx := accesscheck.Bind(conn.Context(t.Context()), dualAllowAllDecision{})
	ctx, journal := journalFixture(t, ctx)

	def := dualCategoryBaseDef("parity-categories", "Parity Categories")

	// 2a. Factory vs fluent struct literal for Export + Import + configured History.
	factoryCompiled, err := laravelmodel.Compile(def, laravelmodel.Options[dualCategory]{
		Scope:     scope,
		Authorize: allow,
		Export:    laravelmodel.Export[dualCategory]().Fields("id", "name").Formats(excel.CSV).Authorize(allowOp),
		Import: laravelmodel.Import[dualCategory]().
			Fields("code", "name").MatchBy("code").
			AllowCreate().AllowUpdate().Formats(excel.CSV).Authorize(allowOp),
		History: laravelmodel.History[dualCategory]().Fields("name").AuthorizeView(allowView),
	})
	if err != nil {
		t.Fatalf("compile factory pair: %v", err)
	}
	literalCompiled, err := laravelmodel.Compile(def, laravelmodel.Options[dualCategory]{
		Scope:     scope,
		Authorize: allow,
		Export:    (&laravelmodel.ExportOptions[dualCategory]{}).Fields("id", "name").Formats(excel.CSV).Authorize(allowOp),
		Import: (&laravelmodel.ImportOptions[dualCategory]{}).
			Fields("code", "name").MatchBy("code").
			AllowCreate().AllowUpdate().Formats(excel.CSV).Authorize(allowOp),
		History: (&laravelmodel.HistoryOptions[dualCategory]{}).Fields("name").AuthorizeView(allowView),
	})
	if err != nil {
		t.Fatalf("compile fluent literal pair: %v", err)
	}

	verifyExportLiteralParity(t, ctx, factoryCompiled, literalCompiled)
	verifyImportLiteralParity(t, ctx, factoryCompiled, literalCompiled)
	verifyHistoryLiteralParity(t, ctx, journal, scope, allow, factoryCompiled, literalCompiled)
}

func verifyExportLiteralParity(t *testing.T, ctx context.Context, factoryCompiled, literalCompiled laravelmodel.Compiled) {
	t.Helper()
	var factoryCSV, literalCSV bytes.Buffer
	fExp := asCap[laravelmodel.Exportable](t, factoryCompiled)
	lExp := asCap[laravelmodel.Exportable](t, literalCompiled)
	fScope, err := fExp.AuthorizeExport(ctx)
	if err != nil {
		t.Fatalf("factory AuthorizeExport: %v", err)
	}
	lScope, err := lExp.AuthorizeExport(ctx)
	if err != nil {
		t.Fatalf("literal AuthorizeExport: %v", err)
	}
	fCount, err := fExp.Export(ctx, resource.Query{Page: 1}, laravelmodel.ExportSelection{}, excel.CSV, fScope, &factoryCSV, 10)
	if err != nil {
		t.Fatalf("factory Export: %v", err)
	}
	lCount, err := lExp.Export(ctx, resource.Query{Page: 1}, laravelmodel.ExportSelection{}, excel.CSV, lScope, &literalCSV, 10)
	if err != nil {
		t.Fatalf("literal Export: %v", err)
	}
	if fCount != 1 || lCount != 1 || factoryCSV.String() != literalCSV.String() {
		t.Fatalf("export mismatch: factory=(%d,%q) literal=(%d,%q)", fCount, factoryCSV.String(), lCount, literalCSV.String())
	}
}

func verifyImportLiteralParity(t *testing.T, ctx context.Context, factoryCompiled, literalCompiled laravelmodel.Compiled) {
	t.Helper()
	csvIn := "code,name\nalpha,Alpha Updated\nbeta,Beta New\n"
	fPrevFn, err := asCap[laravelmodel.Importable](t, factoryCompiled).PrepareImport(ctx)
	if err != nil {
		t.Fatalf("factory PrepareImport: %v", err)
	}
	lPrevFn, err := asCap[laravelmodel.Importable](t, literalCompiled).PrepareImport(ctx)
	if err != nil {
		t.Fatalf("literal PrepareImport: %v", err)
	}
	fPrev, err := fPrevFn(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csvIn), Size: int64(len(csvIn))})
	if err != nil {
		t.Fatalf("factory import preview: %v", err)
	}
	lPrev, err := lPrevFn(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csvIn), Size: int64(len(csvIn))})
	if err != nil {
		t.Fatalf("literal import preview: %v", err)
	}
	if fPrev.Create != 1 || fPrev.Update != 1 ||
		lPrev.Create != fPrev.Create || lPrev.Update != fPrev.Update || lPrev.ErrorCount != 0 {
		t.Fatalf("import preview mismatch: factory=%+v literal=%+v", fPrev, lPrev)
	}
}

func verifyHistoryLiteralParity(
	t *testing.T,
	ctx context.Context,
	journal *audit.Journal,
	scope func(context.Context, *model.Builder[dualCategory]) *model.Builder[dualCategory],
	allow func(context.Context, resource.Operation, *dualCategory) error,
	factoryCompiled, literalCompiled laravelmodel.Compiled,
) {
	t.Helper()
	fHist := asCap[laravelmodel.Auditable](t, factoryCompiled)
	lHist := asCap[laravelmodel.Auditable](t, literalCompiled)
	fAcc, err := fHist.HistoryAccess(ctx, "1")
	if err != nil {
		t.Fatalf("factory HistoryAccess: %v", err)
	}
	lAcc, err := lHist.HistoryAccess(ctx, "1")
	if err != nil {
		t.Fatalf("literal HistoryAccess: %v", err)
	}
	if !slices.Equal(fAcc.Fields, lAcc.Fields) || fAcc.Current["name"] != lAcc.Current["name"] {
		t.Fatalf("configured history access mismatch: factory=%+v literal=%+v", fAcc, lAcc)
	}

	// 2b. Bare zero &HistoryOptions{} vs History[T](): both compile, log metadata-only events, and forbid view.
	bareFactoryDef := dualCategoryBaseDef("bare-hist-factory", "Bare Factory")
	bareFactory, err := laravelmodel.Compile(bareFactoryDef, laravelmodel.Options[dualCategory]{
		Scope: scope, Authorize: allow, History: laravelmodel.History[dualCategory](),
	})
	if err != nil {
		t.Fatalf("compile bare factory history: %v", err)
	}
	bareLiteralDef := dualCategoryBaseDef("bare-hist-literal", "Bare Literal")
	bareLiteral, err := laravelmodel.Compile(bareLiteralDef, laravelmodel.Options[dualCategory]{
		Scope: scope, Authorize: allow, History: &laravelmodel.HistoryOptions[dualCategory]{},
	})
	if err != nil {
		t.Fatalf("compile bare literal history: %v", err)
	}
	if _, err := asCap[laravelmodel.Auditable](t, bareFactory).HistoryAccess(ctx, "1"); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("bare factory HistoryAccess: got %v, want ErrForbidden", err)
	}
	if _, err := asCap[laravelmodel.Auditable](t, bareLiteral).HistoryAccess(ctx, "1"); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("bare literal HistoryAccess: got %v, want ErrForbidden", err)
	}
	if _, err := bareLiteral.Create(ctx, resource.Mutation{Values: map[string]json.RawMessage{
		"name": json.RawMessage(`"Gamma"`),
		"code": json.RawMessage(`"gamma"`),
	}}); err != nil {
		t.Fatalf("bare literal history Create: %v", err)
	}
	page, err := journal.List(ctx, audit.Filter{Resource: "bare-hist-literal", Snapshots: true})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].Kind != audit.Created || len(page.Entries[0].After) != 0 {
		t.Fatalf("bare literal history journal entries = %+v, err = %v", page.Entries, err)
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
	activeExp, archivedExp := assertDualStaticIsolation(t, active, archived)
	activePlan, archivedPlan := compileDualReadPlans(t, active, archived)
	runDualConcurrentReads(t, ctx, active, archived, activeExp, archivedExp, activePlan, archivedPlan)
	assertDualMutationIsolation(t, ctx, active, archived)
}

func assertDualStaticIsolation(
	t *testing.T, active, archived laravelmodel.Compiled,
) (activeExp, archivedExp laravelmodel.Exportable) {
	t.Helper()
	if active.Definition().Key != "active-categories" || archived.Definition().Key != "archived-categories" {
		t.Fatalf("unexpected keys: %q vs %q", active.Definition().Key, archived.Definition().Key)
	}
	if !slices.Equal(active.Definition().BatchEdit, []string{"priority"}) ||
		!slices.Equal(archived.Definition().BatchEdit, []string{"code"}) {
		t.Fatalf("batch edit leaked across same-type stores: %v vs %v",
			active.Definition().BatchEdit, archived.Definition().BatchEdit)
	}

	activeExp = asCap[laravelmodel.Exportable](t, active)
	archivedExp = asCap[laravelmodel.Exportable](t, archived)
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
	return activeExp, archivedExp
}

func compileDualReadPlans(
	t *testing.T, active, archived laravelmodel.Compiled,
) (activePlan, archivedPlan laravelmodel.ReadPlan) {
	t.Helper()
	var err error
	activePlan, err = laravelmodel.CompileRead(active, laravelmodel.ReadSpec{
		Key:    "active-categories",
		List:   []string{"id", "name", "priority", "internal_note"},
		Detail: []string{"id", "name", "priority", "internal_note"},
	})
	if err != nil {
		t.Fatalf("compile active read plan: %v", err)
	}
	archivedPlan, err = laravelmodel.CompileRead(archived, laravelmodel.ReadSpec{
		Key:    "archived-categories",
		List:   []string{"id", "code", "priority", "internal_note"},
		Detail: []string{"id", "code", "priority", "internal_note"},
	})
	if err != nil {
		t.Fatalf("compile archived read plan: %v", err)
	}
	return activePlan, archivedPlan
}

func runDualConcurrentReads(
	t *testing.T,
	ctx context.Context,
	active, archived laravelmodel.Compiled,
	activeExp, archivedExp laravelmodel.Exportable,
	activePlan, archivedPlan laravelmodel.ReadPlan,
) {
	t.Helper()
	activeCA := asCap[laravelmodel.CollectionActionExecutable](t, active)
	archivedCA := asCap[laravelmodel.CollectionActionExecutable](t, archived)

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := checkDualReadSide(
				ctx, active, activeExp, activePlan, activeCA,
				dualReadExpectation{
					hiddenKey: "internal_note", visibleKey: "priority",
					wantCSV: "Electronics", forbidCSV: "Old Toys",
					maxRows: 20, actionKey: "ping_active",
				},
			); err != nil {
				errCh <- err
			}
		}()
		go func() {
			defer wg.Done()
			if err := checkDualReadSide(
				ctx, archived, archivedExp, archivedPlan, archivedCA,
				dualReadExpectation{
					hiddenKey: "priority", visibleKey: "internal_note",
					wantCSV: "arch-note", forbidCSV: "Electronics",
					maxRows: 50, actionKey: "ping_archived",
				},
			); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

type dualReadExpectation struct {
	hiddenKey  string
	visibleKey string
	wantCSV    string
	forbidCSV  string
	maxRows    int
	actionKey  string
}

func checkDualReadSide(
	ctx context.Context,
	compiled laravelmodel.Compiled,
	exp laravelmodel.Exportable,
	plan laravelmodel.ReadPlan,
	coll laravelmodel.CollectionActionExecutable,
	want dualReadExpectation,
) error {
	page, err := compiled.List(ctx, resource.Query{})
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if len(page.Records) != 2 {
		return fmt.Errorf("list count = %d, want 2", len(page.Records))
	}
	for _, rec := range page.Records {
		if _, leaked := rec.Values[want.hiddenKey]; leaked {
			return fmt.Errorf("list leaked hidden %s: %+v", want.hiddenKey, rec.Values)
		}
		if _, ok := rec.Values[want.visibleKey]; !ok {
			return fmt.Errorf("list missing %s: %+v", want.visibleKey, rec.Values)
		}
	}
	var csvBuf bytes.Buffer
	sel := laravelmodel.ExportSelection{}
	if _, err := exp.Export(ctx, resource.Query{}, sel, excel.CSV, "", &csvBuf, want.maxRows); err != nil {
		return fmt.Errorf("export: %w", err)
	}
	csv := csvBuf.String()
	if strings.Contains(csv, want.forbidCSV) || !strings.Contains(csv, want.wantCSV) {
		return fmt.Errorf("export leaked rows: %q", csv)
	}
	readPage, err := plan.List(ctx, resource.Query{})
	if err != nil {
		return fmt.Errorf("read plan: %w", err)
	}
	if len(readPage.Items) != 2 {
		return fmt.Errorf("read plan count = %d, want 2", len(readPage.Items))
	}
	if _, leaked := readPage.Items[0][want.hiddenKey]; leaked {
		return errors.New("read plan leaked hidden field")
	}
	cacts, err := coll.AuthorizedCollectionActions(ctx)
	if err != nil {
		return fmt.Errorf("collection actions: %w", err)
	}
	if len(cacts) != 1 || cacts[0].Key != want.actionKey {
		return fmt.Errorf("collection actions = %+v, want %q", cacts, want.actionKey)
	}
	return nil
}

func assertDualMutationIsolation(t *testing.T, ctx context.Context, active, archived laravelmodel.Compiled) {
	t.Helper()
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
	_, err := active.Update(ctx, "2", resource.Mutation{
		Revision: "1",
		Values:   map[string]json.RawMessage{"priority": json.RawMessage(`99`)},
	})
	assertDualValidationCode(t, err, "priority", "field_readonly")
	_, err = archived.Update(ctx, "4", resource.Mutation{
		Revision: "1",
		Values:   map[string]json.RawMessage{"internal_note": json.RawMessage(`"tamper"`)},
	})
	assertDualValidationCode(t, err, "internal_note", "field_readonly")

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

func assertDualValidationCode(t *testing.T, err error, field, wantCode string) {
	t.Helper()
	var coded interface{ FieldErrorCodes() map[string]string }
	if !errors.As(err, &coded) {
		t.Fatalf("got error %v, want coded ValidationError with %s=%s", err, field, wantCode)
	}
	if got := coded.FieldErrorCodes()[field]; got != wantCode {
		t.Fatalf("FieldErrorCodes()[%q] = %q (all=%v), want %q", field, got, coded.FieldErrorCodes(), wantCode)
	}
}

func TestSameTypeDualRegistrationConnectionsAndConcurrentMutations(t *testing.T) {
	t.Parallel()
	openPool := func(name string) *db.DB {
		conn, err := db.Open(db.Config{
			URL:            "sqlite:" + filepath.Join(t.TempDir(), name+".sqlite"),
			MaxConnections: 1,
		}, sqlite.Driver)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		ctx := conn.Context(t.Context())
		if _, err := db.Exec(ctx, `CREATE TABLE dual_categories (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			revision INTEGER NOT NULL DEFAULT 1,
			name TEXT NOT NULL,
			code TEXT NOT NULL,
			priority INTEGER NOT NULL DEFAULT 0,
			internal_note TEXT NOT NULL DEFAULT '',
			archived BOOLEAN NOT NULL DEFAULT 0
		)`); err != nil {
			t.Fatal(err)
		}
		return conn
	}

	poolA := openPool("pool_a")
	poolB := openPool("pool_b")
	allow := func(context.Context, resource.Operation, *dualCategory) error { return nil }
	scope := func(_ context.Context, q *model.Builder[dualCategory]) *model.Builder[dualCategory] { return q }

	compileFor := func(key string, conn *db.DB, hideField string) laravelmodel.Compiled {
		compiled, err := laravelmodel.Compile(dualCategoryBaseDef(key, key), laravelmodel.Options[dualCategory]{
			Connection: conn,
			Scope:      scope,
			Authorize:  allow,
			AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
				return resource.AllFields().Hide(hideField), nil
			},
			Import: laravelmodel.Import[dualCategory]().
				Fields("code", "name", "priority").
				MatchBy("code").
				AllowCreate().
				Formats(excel.CSV).
				Limits(25, 8192).
				Authorize(func(context.Context) error { return nil }),
		})
		if err != nil {
			t.Fatalf("compile %s: %v", key, err)
		}
		return compiled
	}

	resA := compileFor("pool-a-cats", poolA, "internal_note")
	resB := compileFor("pool-b-cats", poolB, "priority")
	// Bind an unrelated app DB with NO dual_categories table on ctx — each resource
	// MUST strictly route reads/writes/imports to its own Options.Connection.
	appPool, err := db.Open(db.Config{
		URL:            "sqlite:" + filepath.Join(t.TempDir(), "app_only.sqlite"),
		MaxConnections: 1,
	}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appPool.Close() })
	ctx := accesscheck.Bind(appPool.Context(t.Context()), dualAllowAllDecision{})

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := range 4 {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			code := fmt.Sprintf("a-%d", n)
			if _, err := resA.Create(ctx, resource.Mutation{
				Values: map[string]json.RawMessage{
					"name":     json.RawMessage(fmt.Sprintf("%q", "A-"+code)),
					"code":     json.RawMessage(fmt.Sprintf("%q", code)),
					"priority": json.RawMessage(strconv.Itoa(n + 1)),
				},
			}); err != nil {
				errCh <- fmt.Errorf("create A-%d: %w", n, err)
			}
		}(i)
		go func(n int) {
			defer wg.Done()
			code := fmt.Sprintf("b-%d", n)
			if _, err := resB.Create(ctx, resource.Mutation{
				Values: map[string]json.RawMessage{
					"name":          json.RawMessage(fmt.Sprintf("%q", "B-"+code)),
					"code":          json.RawMessage(fmt.Sprintf("%q", code)),
					"internal_note": json.RawMessage(fmt.Sprintf("%q", "note-"+code)),
				},
			}); err != nil {
				errCh <- fmt.Errorf("create B-%d: %w", n, err)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	assertPoolListIsolated(t, ctx, resA, "a-", "internal_note")
	assertPoolListIsolated(t, ctx, resB, "b-", "priority")

	// Verify runtime Import preview isolates connections and field visibility.
	impA := asCap[laravelmodel.Importable](t, resA)
	impB := asCap[laravelmodel.Importable](t, resB)
	if impA.ImportConnection() != poolA || impB.ImportConnection() != poolB {
		t.Fatal("import connections leaked between same-type registrations")
	}
	previewA, err := impA.PrepareImport(ctx)
	if err != nil {
		t.Fatalf("prepare import A: %v", err)
	}
	csvA := []byte("code,name,priority\na-new,New A,9\n")
	resPreview, err := previewA(importing.Request{
		Reader: bytes.NewReader(csvA),
		Size:   int64(len(csvA)),
		Format: excel.CSV,
	})
	if err != nil {
		t.Fatalf("preview import A: %v", err)
	}
	if resPreview.Create != 1 || resPreview.Invalid != 0 {
		t.Fatalf("unexpected import A preview: create=%d invalid=%d", resPreview.Create, resPreview.Invalid)
	}
}

func assertPoolListIsolated(
	t *testing.T, ctx context.Context, res laravelmodel.Compiled, wantPrefix, hiddenKey string,
) {
	t.Helper()
	page, err := res.List(ctx, resource.Query{})
	if err != nil || len(page.Records) != 4 {
		t.Fatalf("list (%s): len=%d err=%v", wantPrefix, len(page.Records), err)
	}
	for _, rec := range page.Records {
		if !strings.HasPrefix(fmt.Sprint(rec.Values["code"]), wantPrefix) {
			t.Fatalf("pool %s leaked foreign row: %+v", wantPrefix, rec.Values)
		}
		if _, leaked := rec.Values[hiddenKey]; leaked {
			t.Fatalf("pool %s leaked hidden %s: %+v", wantPrefix, hiddenKey, rec.Values)
		}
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
				Revision: strconv.FormatInt(rev, 10),
				Values:   map[string]json.RawMessage{"priority": json.RawMessage(strconv.FormatInt(rev+100, 10))},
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
