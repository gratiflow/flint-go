package laravelmodel_test

import (
	"context"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/validation"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

func TestManySelectionClearsEagerLoadedLinksForValidation(t *testing.T) {
	t.Parallel()
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}}, laraveltest.Env(map[string]string{
		"DATABASE_URL": "sqlite::memory:", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
	}))
	ctx := app.Context()
	lessonTables(t, ctx, "East")
	access := &lessonAccess{panel: db.From(ctx), business: db.From(ctx)}
	def, opts := access.registration()
	opts.Scope = func(_ context.Context, q *model.Builder[lesson]) *model.Builder[lesson] {
		return q.With("mentors")
	}
	var validated bool
	opts.ValidateUpdate = func(_ context.Context, row lesson) (validation.Errors, error) {
		validated = true
		if row.CampusID != nil || len(row.Mentors) != 0 {
			t.Errorf("validation saw stale links after clearing the campus: %+v", row)
		}
		return nil, nil
	}
	c, err := laravelmodel.Compile(def, opts)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := c.Create(ctx, lessonInput(`["1"]`))
	if err != nil {
		t.Fatal(err)
	}
	result, err := c.UpdateRecord(ctx, saved.ID, resource.UpdateCommand{
		Snapshot: saved.Snapshot, Values: map[string]any{"campus": nil, "teachers": []string{}},
	})
	if err != nil || !validated || !result.Changed {
		t.Fatalf("clear selection: validated=%t, changed=%t, error=%v", validated, result.Changed, err)
	}
	row, err := model.Query[lesson]().With("mentors").Find(ctx, saved.ID)
	if err != nil || row.CampusID != nil || len(row.Mentors) != 0 {
		t.Fatalf("saved lesson: %+v, error=%v", row, err)
	}
}

type teamSession struct {
	ID       int64
	Revision int64
	Teams    []initialTeam `model:"belongs_to_many,table=session_teams,parent_column=session_id,related_column=team_id"`
}
