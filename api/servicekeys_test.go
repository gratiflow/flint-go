package api_test

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	keys "github.com/assurrussa/api"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/api/servicekeys"
	"github.com/gratiflow/flint-go/resource"
)

func TestServiceKeyConfirmationRequiresSuccessfulOperation(t *testing.T) {
	t.Parallel()
	store, err := keystore.New(keystore.Config{})
	if err != nil {
		t.Fatal(err)
	}
	const read = "catalog:read"
	cfg := servicekeys.Config{
		Keys: keys.Config{Scopes: []string{read}, DefaultTTL: time.Hour, MaxTTL: time.Hour},
		Plan: func(context.Context, keys.Credential) (servicekeys.Plan, error) {
			return servicekeys.Plan{Policy: keystore.Policy{
				Strategy: keystore.OnConfirmation, Confirmation: keystore.FirstSuccess, Timeout: time.Minute,
			}}, nil
		},
	}
	s, err := servicekeys.New(store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	spec := articleAPI()
	p := &spec.Publications[0]
	p.Guest = nil
	p.Authenticate = s.Authenticate
	p.Authorize = func(ctx context.Context, op api.Operation) error {
		id, ok := api.Current(ctx)
		if !ok || id.Principal.Namespace != "flint-service" || !slices.Contains(id.Scopes, read) || op != api.List {
			return resource.ErrForbidden
		}
		return nil
	}
	badResponse := true
	p.Respond = func(_ context.Context, _ api.Operation, status int, data any) *web.Response {
		if badResponse {
			return web.Abort(http.StatusConflict)
		}
		return web.JSON(data).WithStatus(status)
	}
	replaceStatus := 0
	app := newAppWithMiddleware(t, spec, web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		res := next(r)
		if replaceStatus != 0 {
			return web.JSON(true).WithStatus(replaceStatus)
		}
		return res
	}))
	ctx := app.Context()
	if err = store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := s.Manager().CreateClient(ctx, "CRM", []string{read})
	if err != nil {
		t.Fatal(err)
	}
	init, err := s.Manager().IssueOnce(ctx, "start", keys.IssueRequest{ClientID: c.ID, Name: "CRM", Scopes: c.Scopes})
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.Rotate(ctx, servicekeys.Job{OperationID: "switch", CredentialID: init.Receipt.Credential.ID, Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	oldClient, newClient := app.WithToken(init.Issued.Token), app.WithToken(next.Issued.Token)
	const path = "/api/catalog"
	newClient.GetJSON(path + "/1").AssertForbidden()
	newClient.GetJSON(path + "?bad=1").AssertBadRequest()
	newClient.GetJSON(path).AssertStatus(http.StatusConflict)
	badResponse = false
	replaceStatus = http.StatusServiceUnavailable
	newClient.GetJSON(path).AssertStatus(http.StatusServiceUnavailable)
	replaceStatus = http.StatusOK
	newClient.GetJSON(path).AssertOK()
	replaceStatus = 0
	oldClient.GetJSON(path).AssertOK()
	if r, err := store.Rotation(ctx, "switch"); err != nil || r.State != keystore.Waiting {
		t.Fatalf("confirmed too early: %+v %v", r, err)
	}
	newClient.GetJSON(path).AssertOK()
	if r, err := store.Rotation(ctx, "switch"); err != nil || r.ConfirmedBy != keystore.FirstSuccess {
		t.Fatalf("success did not confirm: %+v %v", r, err)
	}
	oldClient.GetJSON(path).AssertUnauthorized()
	if err = s.Manager().SetClientScopes(ctx, c.ID, nil); err != nil {
		t.Fatal(err)
	}
	newClient.GetJSON(path).AssertForbidden()
	if err = s.Manager().Revoke(ctx, init.Receipt.Credential.ID); err != nil {
		t.Fatal(err)
	}
	newClient.GetJSON(path).AssertUnauthorized()
}
