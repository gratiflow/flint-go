package laravelmodel_test

import (
	"context"
	"errors"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestRecordDetailInvalidPostgresUUIDPreservesTransaction(t *testing.T) {
	t.Parallel()
	ctx, id := postgresTeamFixture(t)
	source, err := laravelmodel.Compile(resource.Definition[initialTeam]{
		Key: "teams", Title: "Teams", Fields: []resource.Field{fields.Boolean("active", "Active")},
	}, laravelmodel.Options[initialTeam]{
		Scope:     func(_ context.Context, q *model.Builder[initialTeam]) *model.Builder[initialTeam] { return q },
		Authorize: func(context.Context, resource.Operation, *initialTeam) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func(ctx context.Context) error {
		if _, err := source.ReadRecord(ctx, "not-a-uuid"); !errors.Is(err, resource.ErrInvalidQuery) {
			t.Errorf("invalid detail ID: %v", err)
		}
		if _, err := source.FocusedRecord(ctx, "not-a-uuid"); !errors.Is(err, resource.ErrInvalidQuery) {
			t.Errorf("invalid web preview ID: %v", err)
		}
		row, err := source.ReadRecord(ctx, id)
		active, _ := row.Values["active"].(bool)
		if err == nil && (row.ID != id || !active) {
			t.Errorf("valid detail after invalid UUID: %+v", row)
		}
		return err
	}
	if err := check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(ctx, check); err != nil {
		t.Fatal(err)
	}
}
