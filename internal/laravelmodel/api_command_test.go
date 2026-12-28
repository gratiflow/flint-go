package laravelmodel_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type commandNote struct {
	ID              int64
	Body            string
	Revision        int64
	CommentableType string
	CommentableID   int64
	Commentable     p3Commentable `model:"morph_to"`
	Mentors         []mentor      `model:"belongs_to_many,table=note_staff,parent_column=note_id,related_column=mentor_id"`
}

func TestAPITransactionPreflightsRelationFieldsBeforeHooks(t *testing.T) {
	t.Parallel()
	app := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Morphs: []any{p3Video{}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx, journal := journalFixture(t, app.Context())
	for _, query := range []string{
		"CREATE TABLE command_notes (id INTEGER PRIMARY KEY, body TEXT, revision INTEGER, " +
			"commentable_type TEXT, commentable_id INTEGER)",
		"CREATE TABLE mentors (id INTEGER PRIMARY KEY, name TEXT, campus_id INTEGER)",
		"CREATE TABLE note_staff (note_id INTEGER, mentor_id INTEGER, UNIQUE(note_id, mentor_id))",
		"CREATE TABLE p3_videos (id INTEGER PRIMARY KEY, title TEXT, revision INTEGER)",
		"INSERT INTO command_notes VALUES (1,'old',1,'video',1),(2,'old',1,'video',1)",
		"INSERT INTO mentors VALUES (1,'Taylor',1)",
		"INSERT INTO p3_videos VALUES (1,'First',1),(2,'Second',1)",
	} {
		if _, err := db.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	var schemaDenied, rowDenied string
	var before, after int
	c, err := laravelmodel.Compile(resource.Definition[commandNote]{
		Key: "notes", Title: "Notes", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{fields.Text("body", "Body", fields.Editable())},
	}, laravelmodel.Options[commandNote]{
		Scope:     func(_ context.Context, q *model.Builder[commandNote]) *model.Builder[commandNote] { return q },
		Authorize: func(context.Context, resource.Operation, *commandNote) error { return nil },
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			if schemaDenied != "" {
				return resource.AllFields().Hide(schemaDenied), nil
			}
			return resource.AllFields(), nil
		},
		AuthorizeRecordFields: func(_ context.Context, row commandNote) (resource.FieldPolicy, error) {
			if row.ID == 2 && rowDenied != "" {
				return resource.AllFields().ReadOnly(rowDenied), nil
			}
			return resource.AllFields(), nil
		},
		Relations: []laravelmodel.Relation[commandNote]{
			laravelmodel.BelongsToMany[commandNote]("teachers", "Teachers", "mentors",
				func(_ context.Context, q *model.Builder[mentor]) *model.Builder[mentor] { return q.WhereGt("id", 0) },
				func(m mentor) string { return m.Name }, fields.Editable()).
				AllowAttach(func(context.Context, commandNote, mentor) error { return nil }).Build(),
			laravelmodel.MorphToSelect[commandNote]("target", "Target", "commentable", []laravelmodel.MorphTarget{
				laravelmodel.MorphOption[p3Video]("video", "Video",
					func(_ context.Context, q *model.Builder[p3Video]) *model.Builder[p3Video] { return q.WhereGt("id", 0) },
					func(v p3Video) string { return v.Title }),
			}, fields.Editable()),
		},
		History:    laravelmodel.History[commandNote]().Fields("body"),
		BeforeSave: func(context.Context, resource.Operation, *commandNote) error { before++; return nil },
		AfterWrite: func(context.Context, resource.Operation, commandNote) error { after++; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	writer := asCap[laravelmodel.CommandModel](t, c)
	refs := []resource.RevisionedID{{ID: "1", Revision: "1"}, {ID: "2", Revision: "1"}}
	keys := []string{"body", "teachers", "target"}
	values := map[string]json.RawMessage{
		"body":     rawJSON(t, "new"),
		"teachers": rawJSON(t, []string{"1"}),
		"target":   rawJSON(t, "video:2"),
	}
	run := func() error {
		return writer.APITransaction(ctx, resource.Update, refs, keys, func(tx context.Context) error {
			for _, ref := range refs {
				if _, err := c.Update(tx, ref.ID, resource.Mutation{Revision: ref.Revision, Values: values}); err != nil {
					return err
				}
			}
			return nil
		})
	}
	checkRows := func(body string, revision, targetID int64, links int) {
		t.Helper()
		for _, ref := range refs {
			row, err := model.Query[commandNote]().With("mentors").Find(ctx, ref.ID)
			if err != nil || row.Body != body || row.Revision != revision ||
				row.CommentableType != "video" || row.CommentableID != targetID || len(row.Mentors) != links {
				t.Fatalf("row %s = %+v, %v", ref.ID, row, err)
			}
		}
	}
	for _, tc := range []struct{ schema, row string }{
		{row: "teachers"}, {row: "target"}, {schema: "teachers"}, {schema: "target"},
	} {
		schemaDenied, rowDenied = tc.schema, tc.row
		before, after = 0, 0
		if err := run(); !errors.Is(err, resource.ErrForbidden) || before != 0 || after != 0 {
			t.Errorf("schema=%q row=%q: error=%v before=%d after=%d", schemaDenied, rowDenied, err, before, after)
		}
		checkRows("old", 1, 1, 0)
		historyEvents(t, ctx, journal, 0)
	}
	schemaDenied, rowDenied = "", ""
	if err := run(); err != nil || before != 2 || after != 2 {
		t.Fatalf("allowed: error=%v before=%d after=%d", err, before, after)
	}
	checkRows("new", 2, 2, 1)
	historyEvents(t, ctx, journal, 2)
}
