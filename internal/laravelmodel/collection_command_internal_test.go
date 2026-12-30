package laravelmodel

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/batchconfirm"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/resource"
)

func commandFixture(t *testing.T, a CollectionAction) (*laraveltest.Client, context.Context, *store[selectionOrder]) {
	t.Helper()
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}}, laraveltest.Env(map[string]string{
		"DATABASE_URL": "sqlite::memory:", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
	})).FreezeSecond()
	data, s := selectionFixture(t, 3, &atomic.Int64{})
	ctx := db.From(data).Context(app.Context())
	ctx = panel.WithPrincipal(ctx, panel.Principal{Namespace: "staff", Subject: "7"})
	s.options.CollectionActions = []CollectionAction{a}
	if err := s.bindCollectionActions(); err != nil {
		t.Fatal(err)
	}
	return app, ctx, s
}

func TestCollectionPlanAttempt(t *testing.T) {
	t.Parallel()
	var planCalls, writes, reads int
	var attempt CollectionAttempt
	allowed := true
	inProgress := false
	a := CollectionAction{
		Key: "ship", Label: "Ship", Selection: []SelectionMode{FilteredRows}, Idempotent: true,
		Authorize: func(context.Context) error {
			if !allowed {
				return resource.ErrForbidden
			}
			return nil
		},
		Plan: func(_ context.Context, in CollectionInput) (ActionPlan, error) {
			planCalls++
			if in.Selection.Count() != 3 || in.PlanVersion != "" || in.RequestID != "" {
				t.Fatal("unexpected calculation input")
			}
			return ActionPlan{Summary: "Ship three", Version: "rate-42", CanApply: true}, nil
		},
		Apply: func(ctx context.Context, in CollectionInput) (resource.ActionEffect, error) {
			writes++
			if in.PlanVersion != "rate-42" || in.RequestID == "" || len(in.Fingerprint) == 0 {
				t.Fatal("missing verified attempt")
			}
			attempt = in.CollectionAttempt
			_, err := db.Exec(ctx, "UPDATE selection_orders SET city='Samara' WHERE team=1")
			return resource.ActionEffect{Notice: "Shipped"}, err
		},
		LookupResult: func(_ context.Context, in CollectionAttempt) (*resource.ActionEffect, error) {
			reads++
			if inProgress {
				return nil, resource.ErrForbidden
			}
			if writes == 0 {
				return nil, nil //nolint:nilnil // No committed receipt for this attempt.
			}
			if in != attempt {
				t.Fatal("lookup identity changed")
			}
			return &resource.ActionEffect{Notice: "Shipped"}, nil
		},
	}
	_, ctx, s := commandFixture(t, a)
	info := CollectionActionInfo{Key: a.Key, Selection: a.Selection}
	err := s.BindCollectionAction(ctx, "/office", &info, resource.Query{})
	if err != nil {
		t.Fatal(err)
	}
	c := CollectionCommand{Phase: "plan", Selection: &CommandSelection{Mode: FilteredRows, Context: info.Context}}
	calc, err := s.DispatchCollection(ctx, "/office", a.Key, c)
	if err != nil {
		t.Fatal(err)
	}
	c.Phase, c.Confirmation, c.RequestID = "apply", calc.Plan.Confirmation, calc.Plan.RequestID
	inProgress = true
	if _, err = s.DispatchCollection(ctx, "/office", a.Key, c); !errors.Is(err, resource.ErrForbidden) || writes != 0 {
		t.Fatalf("pending receipt: %v, writes=%d", err, writes)
	}
	inProgress = false
	for _, retry := range []bool{false, true} {
		result, err := s.DispatchCollection(ctx, "/office", a.Key, c)
		if err != nil || result.Replayed != retry || result.Effect.Notice != "Shipped" {
			t.Fatalf("retry %v: %+v, %v", retry, result, err)
		}
	}
	allowed = false
	if _, err = s.DispatchCollection(ctx, "/office", a.Key, c); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("revoked replay: %v", err)
	}
	if planCalls != 1 || writes != 1 || reads != 3 {
		t.Fatalf("plan=%d apply=%d lookup=%d", planCalls, writes, reads)
	}
}

func TestCollectionConfirmationBinding(t *testing.T) {
	t.Parallel()
	action := CollectionAction{
		Key: "reprice", Label: "Reprice", Idempotent: true,
		Fields: []resource.Field{{Key: "force", Label: "Force", Kind: resource.Boolean}},
		Plan: func(context.Context, CollectionInput) (ActionPlan, error) {
			return ActionPlan{Summary: "Price", CanApply: true, Version: "v1"}, nil
		},
		Apply: func(context.Context, CollectionInput) (resource.ActionEffect, error) {
			t.Fatal("applied stale plan")
			return resource.ActionEffect{}, nil
		},
	}
	app, ctx, s := commandFixture(t, action)
	scope := "org-a"
	s.options.SelectionScope = func(context.Context) (string, error) { return scope, nil }
	result, err := s.DispatchCollection(ctx, "/office", action.Key, CollectionCommand{Phase: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	c := CollectionCommand{Phase: "apply", RequestID: result.Plan.RequestID, Confirmation: result.Plan.Confirmation}
	check := func(actor context.Context, base string, cmd CollectionCommand, want error) {
		t.Helper()
		if _, err := s.DispatchCollection(actor, base, action.Key, cmd); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
	check(ctx, "/different", c, ErrPlanChanged)
	check(panel.WithPrincipal(ctx, panel.Principal{Namespace: "staff", Subject: "8"}), "/office", c, ErrPlanChanged)
	check(panelstore.WithPartition(ctx, "other"), "/office", c, ErrPlanChanged)
	check(panelstore.WithPartition(ctx, ""), "/office", c, resource.ErrForbidden)
	scope = "org-b"
	check(ctx, "/office", c, ErrPlanChanged)
	scope = "org-a"
	other := c
	other.RequestID = strings.Repeat("3", 32)
	check(ctx, "/office", other, ErrPlanChanged)
	other = c
	other.Values = map[string]json.RawMessage{"extra": json.RawMessage("true")}
	check(ctx, "/office", other, resource.ErrInvalidQuery)
	for _, raw := range []string{"false", "null"} {
		other.Values = map[string]json.RawMessage{"force": json.RawMessage(raw)}
		check(ctx, "/office", other, ErrPlanChanged)
	}
	app.Travel(batchconfirm.Lifetime + time.Second)
	check(ctx, "/office", c, ErrPlanChanged)
}

func TestCollectionRegistration(t *testing.T) {
	t.Parallel()
	apply := func(context.Context, CollectionInput) (resource.ActionEffect, error) {
		return resource.ActionEffect{}, nil
	}
	run := func(context.Context, map[string]any) (resource.ActionEffect, error) {
		return resource.ActionEffect{}, nil
	}
	for i, spec := range []CollectionAction{
		{Apply: apply},
		{Run: run, Selection: []SelectionMode{FilteredRows}},
		{Apply: apply, Run: run, Selection: []SelectionMode{SelectedRows}},
		{Apply: apply, Selection: []SelectionMode{"unsupported"}},
		{Apply: apply, Selection: []SelectionMode{FilteredRows, FilteredRows}},
		{
			Apply: apply, Selection: []SelectionMode{SelectedRows},
			LookupResult: func(context.Context, CollectionAttempt) (*resource.ActionEffect, error) {
				return nil, resource.ErrForbidden
			},
		},
		{Run: run, Idempotent: true},
	} {
		spec.Key, spec.Label = "order", "Order"
		if _, err := compileCollectionActions([]CollectionAction{spec}); err == nil {
			t.Errorf("accepted invalid command %d", i)
		}
	}
	_, s := selectionFixture(t, 1, &atomic.Int64{})
	s.options.Targets.CustomList = true
	s.options.CollectionActions = []CollectionAction{{
		Key: "order", Label: "Order", Selection: []SelectionMode{SelectedRows}, Apply: apply,
	}}
	if err := s.bindCollectionActions(); err == nil || !strings.Contains(err.Error(), "SelectionSource") {
		t.Fatalf("source: %v", err)
	}
	s.options.SelectionSource = SelectResourceRows
	if err := s.bindCollectionActions(); err != nil {
		t.Fatal(err)
	}
}

func TestCollectionAppliedDefaults(t *testing.T) {
	t.Parallel()
	calls := 0
	action := CollectionAction{
		Key: "ship", Label: "Ship", Selection: []SelectionMode{FilteredRows},
		Apply: func(_ context.Context, in CollectionInput) (resource.ActionEffect, error) {
			calls++
			if in.Selection.Count() != 2 {
				t.Errorf("unexpected selection size %d", in.Selection.Count())
			}
			return resource.ActionEffect{}, nil
		},
	}
	_, ctx, s := commandFixture(t, action)
	if _, err := db.Exec(ctx, "UPDATE selection_orders SET city='Samara' WHERE id=3"); err != nil {
		t.Fatal(err)
	}
	info := CollectionActionInfo{Key: action.Key, Selection: action.Selection}
	err := s.BindCollectionAction(ctx, "/office", &info, resource.Query{})
	if err != nil {
		t.Fatal(err)
	}
	cmd := CollectionCommand{
		Phase: "apply", RequestID: strings.Repeat("a", 32),
		Selection: &CommandSelection{Mode: FilteredRows, Context: info.Context},
	}
	s.options.AuthorizeFields = func(context.Context) (resource.FieldPolicy, error) {
		return resource.AllFields().Hide("city"), nil
	}
	checkStale := func() {
		t.Helper()
		if _, err := s.DispatchCollection(ctx, "/office", action.Key, cmd); !errors.Is(err, ErrPlanChanged) || calls != 0 {
			t.Fatalf("changed defaults: err=%v apply=%d", err, calls)
		}
	}
	checkStale()
	s.options.AuthorizeFields = nil
	s.options.DefaultFilters["city"] = "Samara"
	checkStale()
	s.options.DefaultFilters["city"] = "Kazan"
	if _, err := s.DispatchCollection(ctx, "/office", action.Key, cmd); err != nil || calls != 1 {
		t.Fatalf("original defaults: err=%v apply=%d", err, calls)
	}
}

func TestCollectionUsesListConnectionForMembership(t *testing.T) {
	t.Parallel()
	business, _ := selectionFixture(t, 2, &atomic.Int64{})
	var applied []string
	action := CollectionAction{
		Key: "ship", Label: "Ship", Selection: []SelectionMode{FilteredRows},
		Apply: func(ctx context.Context, in CollectionInput) (resource.ActionEffect, error) {
			if db.From(ctx).Pool() != db.From(business).Pool() {
				t.Fatal("Apply must use the resource connection")
			}
			return resource.ActionEffect{}, in.Selection.ForEachBatch(ctx, 10, func(rows []resource.RevisionedID) error {
				for _, row := range rows {
					applied = append(applied, row.ID)
				}
				return nil
			})
		},
	}
	_, ctx, s := commandFixture(t, action)
	s.options.Connection = db.From(business)
	if _, err := db.Exec(business, "UPDATE selection_orders SET team=2 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	// Both databases have an assignment table, but only the panel's assignment
	// describes this operator. A wrong connection silently selects another order.
	for i, c := range []context.Context{ctx, business} {
		if _, err := db.Exec(c, "CREATE TABLE assigned_teams AS SELECT ? AS team", i+1); err != nil {
			t.Fatal(err)
		}
	}
	team := func(c context.Context) int64 {
		row, err := db.Table("assigned_teams").First[struct{ Team int64 }](c)
		if err != nil {
			t.Fatal(err)
		}
		return row.Team
	}
	s.options.Scope = func(c context.Context, q *model.Builder[selectionOrder]) *model.Builder[selectionOrder] {
		return q.WhereEq("team", team(c))
	}
	page, err := s.List(ctx, resource.Query{})
	if err != nil || len(page.Records) != 1 || page.Records[0].ID != "1" {
		t.Fatalf("list: %+v, %v", page.Records, err)
	}
	info := CollectionActionInfo{Key: action.Key, Selection: action.Selection}
	if err = s.BindCollectionAction(ctx, "/office", &info, resource.Query{}); err != nil {
		t.Fatal(err)
	}
	cmd := CollectionCommand{
		Phase: "apply", RequestID: strings.Repeat("a", 32),
		Selection: &CommandSelection{Mode: FilteredRows, Context: info.Context},
	}
	custom := func(c context.Context, _ SelectionQuery, yield func([]string) error) error {
		if team(c) != 1 {
			return errors.New("source received the resource connection")
		}
		return yield([]string{"1"})
	}
	for i, source := range []SelectionSource{nil, custom} {
		s.options.SelectionSource, applied = source, nil
		if _, err := s.DispatchCollection(ctx, "/office", action.Key, cmd); err != nil || len(applied) != 1 || applied[0] != "1" {
			t.Errorf("source %d: applied %v, want the listed order 1, err=%v", i, applied, err)
		}
	}
}

func TestCollectionReadsCurrentWriter(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	t.Parallel()
	a := CollectionAction{
		Key: "ship", Label: "Ship", Selection: []SelectionMode{SelectedRows},
		Apply: func(context.Context, CollectionInput) (resource.ActionEffect, error) {
			t.Fatal("applied a stale revision from a replica")
			return resource.ActionEffect{}, nil
		},
	}
	_, ctx, s := commandFixture(t, a)
	dir := t.TempDir()
	writer := "sqlite://" + filepath.Join(dir, "writer.sqlite")
	reader := "sqlite://" + filepath.Join(dir, "reader.sqlite")
	for dsn, revision := range map[string]int{writer: 8, reader: 7} {
		conn, err := db.Open(db.Config{URL: dsn}, sqlite.Driver)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		sql := "CREATE TABLE selection_orders (id INTEGER PRIMARY KEY, team INTEGER, city TEXT, " +
			"name TEXT, revision INTEGER, deleted_at DATETIME)"
		if _, err = db.Exec(conn.Context(ctx), sql); err != nil {
			t.Fatal(err)
		}
		insert := "INSERT INTO selection_orders VALUES (1, 1, 'Kazan', 'Yes', ?, NULL)"
		if _, err = db.Exec(conn.Context(ctx), insert, revision); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := db.Open(db.Config{URL: writer, ReadHosts: []string{reader}}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s.options.Connection = conn
	info := CollectionActionInfo{Key: a.Key, Selection: a.Selection}
	if err = s.BindCollectionAction(ctx, "/office", &info, resource.Query{}); err != nil {
		t.Fatal(err)
	}
	stale := orderRefs(1, 1)
	list := testList(t, ctx, s, resource.Query{})
	visible, err := s.prepareSelection(conn.Context(ctx), SelectionStorage{}, SelectedRows, list, stale)
	if err != nil {
		t.Fatalf("expected the stale version on the replica: %v", err)
	}
	visible.close()
	cmd := CollectionCommand{
		Phase: "apply", RequestID: strings.Repeat("a", 32),
		Selection: &CommandSelection{Mode: SelectedRows, Context: info.Context, Records: stale},
	}
	if _, err = s.DispatchCollection(ctx, "/office", a.Key, cmd); !errors.Is(err, ErrPlanChanged) {
		t.Fatalf("expected conflict on writer, got %v", err)
	}
}
