package laravelmodel_test

import (
	"context"
	"encoding/json"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestManySelectionInvalidPostgresUUIDPreservesTransaction(t *testing.T) {
	t.Parallel()
	ctx, id := postgresTeamFixture(t)
	teams := laravelmodel.BelongsToMany[teamSession]("teams", "Teams", "teams",
		func(_ context.Context, q *model.Builder[initialTeam]) *model.Builder[initialTeam] {
			return q.WhereEq("active", true)
		}, func(team initialTeam) string { return team.ID }, fields.Editable()).Build()
	c, err := laravelmodel.Compile(resource.Definition[teamSession]{
		Key: "sessions", Title: "Sessions", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{fields.Integer("id", "ID")},
	}, laravelmodel.Options[teamSession]{
		Scope:     func(_ context.Context, q *model.Builder[teamSession]) *model.Builder[teamSession] { return q },
		Authorize: func(context.Context, resource.Operation, *teamSession) error { return nil },
		Relations: []laravelmodel.Relation[teamSession]{teams},
	})
	if err != nil {
		t.Fatal(err)
	}
	react := asCap[laravelmodel.ReactiveResource](t, c)
	bad := resource.Mutation{Values: map[string]json.RawMessage{"teams": json.RawMessage(`["not-a-uuid"]`)}}
	check := func(ctx context.Context) error {
		_, err := react.PreviewForm(ctx, "", bad, nil)
		requireReactionCode(t, err, "teams", "invalid_choice")
		_, err = c.Create(ctx, bad)
		requireReactionCode(t, err, "teams", "invalid_choice")
		preview, err := react.PreviewForm(ctx, "", resource.Mutation{}, nil)
		if err != nil || len(preview.Choices["teams"]) != 1 || preview.Choices["teams"][0].Value != id {
			t.Fatalf("valid preview after bad UUID: %+v, error=%v", preview, err)
		}
		return nil
	}
	if err := check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(ctx, check); err != nil {
		t.Fatal(err)
	}
}
