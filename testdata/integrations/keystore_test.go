package standalone_test

import (
	"testing"
	"time"

	keys "github.com/assurrussa/api"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/api/keystore"
)

func TestStandaloneLaravelStore(t *testing.T) {
	store, err := keystore.New(keystore.Config{})
	if err != nil {
		t.Fatal(err)
	}
	host := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx := host.Context()
	if err = store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	service, err := keys.New(store, keys.Config{DefaultTTL: time.Hour, MaxTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	c, err := service.CreateClient(ctx, "Sync", nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := service.IssueOnce(ctx, "initial", keys.IssueRequest{ClientID: c.ID, Name: "Sync"})
	if err != nil {
		t.Fatal(err)
	}
	pending := keystore.WithRotation(ctx, keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: time.Minute})
	next, err := service.RotateOnce(pending, "rotate", keys.RotateRequest{CredentialID: key.Receipt.Credential.ID, ExpectedGeneration: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Confirm(ctx, "rotate", next.Receipt.Version.ID, keystore.Host); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Authenticate(ctx, next.Issued.Token); err != nil {
		t.Fatal(err)
	}
	host.Get("/admin").AssertNotFound()
}
