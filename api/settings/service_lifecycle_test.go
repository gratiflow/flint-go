//go:build !flintfast

package settings_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	keys "github.com/assurrussa/api"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/api/servicekeys"
	"github.com/gratiflow/flint-go/resource"
)

func TestServiceKeyOutlivesOperatorAndManagementModule(t *testing.T) {
	dsn := "sqlite://" + filepath.Join(t.TempDir(), "services.sqlite")
	store, err := keystore.New(keystore.Config{})
	if err != nil {
		t.Fatal(err)
	}
	const scope = "catalog:read"
	svc, err := servicekeys.New(store, servicekeys.Config{Keys: keys.Config{
		Scopes: []string{scope}, DefaultTTL: 24 * time.Hour, MaxTTL: 30 * 24 * time.Hour,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := svc.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg := declarations()
	cfg.Publications[0].Authenticate = svc.Authenticate
	cfg.Publications[0].Authorize = func(ctx context.Context, _ api.Operation) error {
		if id, ok := api.Current(ctx); ok && slices.Contains(id.Scopes, scope) {
			return nil
		}
		return resource.ErrForbidden
	}
	server, m := apiApp(t, dsn, cfg)
	ctx := server.Context()
	seedAPI(t, ctx, m)
	if err = store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := svc.Manager().CreateClient(ctx, "CRM", []string{scope})
	if err != nil {
		t.Fatal(err)
	}
	actor := flint.Principal{Namespace: "staff", Subject: "owner"}
	enabled := true
	module := svc.Module(func(ctx context.Context, _ servicekeys.Permission) error {
		if id, ok := flint.PrincipalFrom(ctx); ok && id == actor && enabled {
			return nil
		}
		return resource.ErrForbidden
	})
	const (
		path    = "/admin/settings/service-keys"
		catalog = "/api/catalog"
		header  = "X-Test-Staff"
	)
	owner := settingsPanel(t, dsn, m, flint.Settings(), module).WithHeader(header, actor.Subject)
	command := map[string]any{
		"action": "issue", "clientId": c.ID, "operationId": "one", "scopes": c.Scopes, "days": 7, "name": "sync",
	}
	var result struct {
		Token string `json:"token"`
	}
	body := owner.PostJSON(path, command).AssertOK().Body
	if err = json.Unmarshal([]byte(body), &result); err != nil || result.Token == "" {
		t.Fatal("no issued credential")
	}
	creds, err := svc.Manager().Credentials(ctx, c.ID, "", 2)
	if err != nil || len(creds) != 1 {
		t.Fatalf("credentials after issue: %d, %v", len(creds), err)
	}
	integration := server.WithToken(result.Token)
	integration.GetJSON(catalog).AssertForbidden()
	if err = m.Enroll(flint.WithPrincipal(ctx, actor), "catalog", servicekeys.Identity(creds[0])); err != nil {
		t.Fatal(err)
	}
	integration.GetJSON(catalog).AssertOK()
	enabled = false
	owner.Get(path).AssertForbidden()
	owner.PostJSON(path, command).AssertForbidden()
	integration.GetJSON(catalog).AssertOK()
	disabled := settingsPanel(t, dsn, m, flint.Settings()).WithHeader(header, actor.Subject)
	disabled.Get(path).AssertNotFound()
	disabled.PostJSON(path, command).AssertNotFound()
	integration.GetJSON(catalog).AssertOK()
	if err = svc.Manager().Revoke(ctx, creds[0].ID); err != nil {
		t.Fatal(err)
	}
	enabled = true
	restored := settingsPanel(t, dsn, m, flint.Settings(), module).WithHeader(header, actor.Subject)
	restored.Get(path).AssertOK().AssertInertia("Flint/Settings/ServiceKeys")
	restored.PostJSON(path, command).AssertOK().AssertJSONPath("replayed", true).AssertJSONMissingPath("token")
	integration.GetJSON(catalog).AssertUnauthorized()
}
