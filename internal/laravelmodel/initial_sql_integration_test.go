package laravelmodel_test

import (
	"context"
	"testing"

	"go.laravel.com/db"
)

func TestInitialStringChoiceIgnoresInvalidPostgresUUID(t *testing.T) {
	ctx, id := postgresTeamFixture(t)
	compiled := initialMemberResource(t)
	check := func(ctx context.Context) error {
		form, err := compiled.CreateForm(ctx, map[string]string{"group": "not-a-uuid"})
		if err != nil {
			return err
		}
		choices := form.Choices["team"]
		if _, selected := form.Values["team"]; selected || len(choices) != 1 || choices[0].Value != id {
			t.Fatalf("invalid UUID should leave all choices available and none selected: %+v", form)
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
