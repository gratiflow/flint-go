package laravelmodel_test

import (
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
)

func TestConnectedRelationSnapshot(t *testing.T) {
	resourceDatabases(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}}, laraveltest.Env(map[string]string{
			"DATABASE_URL": "sqlite::memory:", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
		}))
		tenant := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{driver}},
			laraveltest.Env(map[string]string{"DATABASE_URL": dsn}))
		ctx, biz := app.Context(), tenant.Context()
		lessonTables(t, ctx, "Sentinel")
		lessonTables(t, biz, "East")
		if err := model.Create(ctx, &lesson{Name: "Untouched"}); err != nil {
			t.Fatal(err)
		}
		access := &lessonAccess{panel: db.From(ctx), business: db.From(biz)}
		c, err := laravelmodel.Compile(access.registration())
		if err != nil {
			t.Fatal(err)
		}
		checkLessonSelection(t, ctx, c, access)
		checkLessonConflicts(t, ctx, biz, c, access)
		row, err := model.Find[lesson](ctx, 1)
		if err != nil || row.Name != "Untouched" {
			t.Fatalf("panel row changed: %+v %v", row, err)
		}
	})
}
