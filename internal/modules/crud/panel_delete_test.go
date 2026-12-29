package crud_test

import (
	"context"
	"net/http"
	"testing"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestPanelDeleteChecksSnapshotAndTrashState(t *testing.T) {
	t.Parallel()
	res := flint.Resource[trashableArticle]{
		Key: "articles", Title: "Articles", SoftDelete: true,
		Concurrency: flint.Concurrency{Snapshot: true},
		Fields:      []flint.Field{fields.Text("name", "Name", fields.Editable())},
		Scope:       flint.AllRows[trashableArticle],
		Authorize:   func(context.Context, resource.Operation, *trashableArticle) error { return nil },
	}
	var calls int
	res.Handlers.Delete = func(ctx context.Context, row trashableArticle) error {
		calls++
		_, err := db.Exec(ctx, "UPDATE trashable_articles SET deleted_at = CURRENT_TIMESTAMP WHERE id = ? AND name = ?",
			row.ID, row.Name)
		return err
	}
	client := articleClient(t, flint.Model(res))
	for _, sql := range []string{
		"CREATE TABLE trashable_articles (id INTEGER PRIMARY KEY, name TEXT, revision INTEGER, deleted_at DATETIME)",
		"INSERT INTO trashable_articles VALUES (1, 'First', 1, NULL)",
	} {
		if _, err := db.Exec(client.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}

	const path = articlesPath + "/1"
	stale := client.Get(articlesPath).AssertOK().Prop[string]("rows.0.snapshot")
	if _, err := db.Exec(client.Context(), "UPDATE trashable_articles SET name = 'Changed' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	client.DeleteJSON(path, map[string]string{"snapshot": stale}).AssertStatus(http.StatusConflict)
	if calls != 0 {
		t.Fatal("stale snapshot reached delete handler")
	}
	current := client.Get(articlesPath).AssertOK().Prop[string]("rows.0.snapshot")
	body := map[string]string{"snapshot": current}
	client.DeleteJSON(path, body).AssertOK()
	if calls != 1 {
		t.Fatalf("current snapshot reached delete handler %d times", calls)
	}
	client.Get(articlesPath+"?filter.deleted=only").AssertOK().AssertProp("rows.0.id", "1")
	client.DeleteJSON(path, body).AssertStatus(http.StatusNotFound)
	if calls != 1 {
		t.Fatal("trashed record reached delete handler again")
	}
}
