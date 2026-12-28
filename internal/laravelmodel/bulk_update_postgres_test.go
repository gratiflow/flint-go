//go:build !flintfast

package laravelmodel_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestPostgresBulkUpdateIDOverflow(t *testing.T) {
	dsn := os.Getenv("FLINT_TEST_RESOURCE_POSTGRES_URL")
	if dsn == "" {
		t.Skip("Set FLINT_TEST_RESOURCE_POSTGRES_URL to a disposable database.")
	}
	c, err := laravelmodel.Compile(resource.Definition[queuedItem]{
		Key: "items", Title: "Items", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields:    []resource.Field{fields.Text("label", "Label", fields.Editable())},
		BatchEdit: []string{"label"},
		BulkUpdates: []resource.BulkUpdate{{
			Key: "rename", Label: "Rename", Values: map[string]any{"label": "bulk"},
		}},
	}, laravelmodel.Options[queuedItem]{
		Scope:     func(_ context.Context, q *model.Builder[queuedItem]) *model.Builder[queuedItem] { return q },
		Authorize: func(context.Context, resource.Operation, *queuedItem) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	bulk := asCap[laravelmodel.ActionExecutable](t, c)
	batch := asCap[laravelmodel.BatchEditable](t, c)
	for typ, overflow := range map[string]string{"smallint": "32768", "integer": "2147483648"} {
		t.Run(typ, func(t *testing.T) {
			app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{postgres.Driver}}, laraveltest.Env(map[string]string{
				"DATABASE_URL": dsn, "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
			}))
			err := db.Transaction(withBatchConfirmCtx(t, app.Context()), func(ctx context.Context) error {
				ddl := "CREATE TEMP TABLE queued_items (id " + typ + " PRIMARY KEY, name text, label text, revision bigint) ON COMMIT DROP"
				if _, err := db.Exec(ctx, ddl); err != nil {
					return err
				}
				if _, err := db.Exec(ctx, "INSERT INTO queued_items VALUES (1, 'one', 'initial', 1)"); err != nil {
					return err
				}
				ids := []resource.RevisionedID{{ID: "1", Revision: "1"}, {ID: overflow, Revision: "1"}}
				if err := bulk.UpdateMany(ctx, "rename", ids); !errors.Is(err, resource.ErrInvalidQuery) {
					t.Errorf("UpdateMany overflow: %T %v", err, err)
				}
				if err := bulk.UpdateMany(ctx, "rename", ids[:1]); err != nil {
					return err
				}
				return checkPostgresBatchOverflow(t, ctx, batch, overflow)
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func checkPostgresBatchOverflow(t *testing.T, ctx context.Context, batch laravelmodel.BatchEditable, overflow string) error {
	t.Helper()
	records := []resource.BatchEditRecordInput{
		{ID: "1", Revision: "2", Values: map[string]json.RawMessage{"label": rawJSON(t, "batch")}},
	}
	preview, err := batch.PreviewBatchEdit(ctx, records)
	if err != nil {
		return err
	}
	invalid := records[0]
	invalid.ID = overflow
	_, err = batch.ApplyBatchEdit(ctx, []resource.BatchEditRecordInput{invalid}, preview.Confirmation)
	if !errors.Is(err, resource.ErrInvalidQuery) {
		t.Errorf("ApplyBatchEdit overflow: %T %v", err, err)
	}
	if _, err := batch.ApplyBatchEdit(ctx, records, preview.Confirmation); err != nil {
		return err
	}
	row, err := model.Query[queuedItem]().Find(ctx, 1)
	if err == nil && (row.Label != "batch" || row.Revision != 3) {
		t.Errorf("unexpected row after retries: %+v", row)
	}
	return err
}
