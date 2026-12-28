//go:build !flintfast && flintbrowser

package settings_test

import (
	"context"
	"testing"
	"time"

	keys "github.com/assurrussa/api"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/api/servicekeys"
	"github.com/gratiflow/flint-go/resource"
)

func serviceModule(t *testing.T) (flint.Module, db.Migration) {
	t.Helper()
	store, err := keystore.New(keystore.Config{Prefix: "office_"})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := servicekeys.New(store, servicekeys.Config{
		Keys: keys.Config{Scopes: []string{"catalog:read", "stock:write"}, DefaultTTL: 24 * time.Hour, MaxTTL: 90 * 24 * time.Hour},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	return manager.Module(func(ctx context.Context, p servicekeys.Permission) error {
		op := resource.List
		if p == servicekeys.Manage {
			op = resource.Update
		}
		return flint.From(ctx).Access().Check(ctx, flint.ResourcePermission("api-publications", op))
	}), store.Migration()
}
