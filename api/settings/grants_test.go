package settings_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
)

func TestGrantRequiresOperatorAndExactVerifiedIdentity(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	actor := flint.Principal{Namespace: "laravel", Subject: "1"}
	id := api.Identity{Principal: actor, CredentialID: api.BearerID("fixture"), Restrictions: &api.Restrictions{
		Operations: []api.Operation{api.List}, Fields: map[api.Operation][]string{api.List: {"name"}},
		Filters: []string{}, Sorts: []string{}, PageSize: 2,
	}}
	viewer := flint.WithPrincipal(ctx, actor)
	if err := m.Enroll(viewer, "catalog", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("unauthorized enrollment: %v", err)
	}
	if err := m.Enroll(ctx, "static", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("static enrollment: %v", err)
	}
	if err := m.Enroll(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	if err := m.RevokeGrant(viewer, "catalog", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("unauthorized revocation: %v", err)
	}
	if _, err := m.Grant(ctx, "other.feed", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("different publication: %v", err)
	}
	for _, other := range []api.Identity{
		{Principal: actor},
		{Principal: actor, ApplicationID: "reader", CredentialID: id.CredentialID},
		{CredentialID: id.CredentialID},
		{Principal: flint.Principal{Namespace: "flint-admin", Subject: "1"}, CredentialID: id.CredentialID},
		{Principal: flint.Principal{Namespace: "laravel", Subject: "2"}, CredentialID: id.CredentialID},
	} {
		if _, err := m.Grant(ctx, "catalog", other); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("wrong principal or ID: %v", err)
		}
	}
	id.Restrictions = nil
	grant, err := m.Grant(ctx, "catalog", id)
	if err != nil || !slices.Equal(grant.Operations, []api.Operation{api.List}) || grant.PageSize != 2 ||
		!slices.Equal(grant.Fields[api.List], []string{"name"}) || grant.Filters == nil || len(grant.Filters) != 0 ||
		grant.Sorts == nil || len(grant.Sorts) != 0 {
		t.Fatalf("identity limits changed: %+v, %v", grant, err)
	}
}

func TestApplicationGrantDoesNotCrossClientOrPersonalAccess(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	id := api.Identity{Principal: flint.Principal{Namespace: "laravel", Subject: "1"}, CredentialID: "issued", ApplicationID: "a"}
	if err := m.Enroll(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	for _, app := range []string{"", "b"} {
		other := id
		other.ApplicationID = app
		if _, err := m.Grant(ctx, "catalog", other); !errors.Is(err, resource.ErrForbidden) {
			t.Fatal("reused a grant", app, err)
		}
	}
	if _, err := m.Grant(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationRetryPreservesEditsAndRevocations(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	id := api.Identity{Principal: flint.Principal{Namespace: "client", Subject: "1"}, CredentialID: "issued"}
	if err := m.Enroll(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	if err := m.RevokeGrant(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	cmd := resource.UpdateCommand{Revision: "1", Values: map[string]any{"page_size": 4}}
	if _, err := m.Update(ctx, "catalog", cmd); err != nil {
		t.Fatal(err)
	}
	if err := m.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if rules, err := m.Settings(ctx, "catalog"); err != nil || rules.PageSize != 4 {
		t.Fatalf("migration lost settings: %+v, %v", rules, err)
	}
	if _, err := m.Grant(ctx, "catalog", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("migration restored grant: %v", err)
	}
	if err := m.Enroll(ctx, "catalog", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("migration removed revocation: %v", err)
	}
}

func TestIncompleteCredentialGrantFailsClosed(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	id := api.Identity{Principal: flint.Principal{Namespace: "client", Subject: "1"}, CredentialID: api.BearerID("fixture")}
	if err := m.Enroll(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{}`,
		`{"operations":["detail"],"fields":{"detail":[]}}`,
		`{"operations":["list"],"fields":{"list":["id"]},"pageSize":1,"filters":[]}`,
		`{"operations":["list"],"fields":{"list":["id"]},"pageSize":1,"sorts":[]}`,
		`{"operations":["list"],"fields":{"list":["id"]},"filters":[],"sorts":[]}`,
		`{"operations":["trash"],"fields":{"trash":["id"]}}`,
		`{"operations":["restore"],"fields":{"restore":[]}}`,
		`{"operations":["custom-read.price"],"fields":{"custom-read.stock":["id"]}}`,
		`{"operations":["unknown"],"fields":{"unknown":["id"]}}`,
	} {
		if _, err := db.Exec(ctx, "UPDATE office_api_grants SET limits = ?", invalid); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Grant(ctx, "catalog", id); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("incomplete grant %s: %v", invalid, err)
		}
	}
}

type singlePermission string

func (s singlePermission) Grants(_ context.Context, key string) ([]access.ScopeRef, error) {
	if key == string(s) {
		return []access.ScopeRef{{}}, nil
	}
	return nil, nil
}

func (s singlePermission) Check(_ context.Context, key string, _ ...access.ScopeRef) error {
	if key == string(s) {
		return nil
	}
	return resource.ErrForbidden
}

func TestGrantRequiresBothResourcePermissions(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	active := api.Identity{Principal: flint.Principal{Namespace: "clients", Subject: "4"}, CredentialID: "active"}
	if err := m.Enroll(ctx, "catalog", active); err != nil {
		t.Fatal(err)
	}
	for _, op := range []resource.Operation{resource.List, resource.Update} {
		restricted := api.WithAccess(ctx, singlePermission(flint.ResourcePermission("api-publications", op)))
		fresh := active
		fresh.CredentialID = "new-" + string(op)
		if err := m.Enroll(restricted, "catalog", fresh); !errors.Is(err, resource.ErrForbidden) {
			t.Errorf("enrollment with only %s: %v", op, err)
		}
		if err := m.RevokeGrant(restricted, "catalog", active); !errors.Is(err, resource.ErrForbidden) {
			t.Errorf("revocation with only %s: %v", op, err)
		}
	}
	if _, err := m.Grant(ctx, "catalog", active); err != nil {
		t.Fatal(err)
	}
}

type previewDecision struct{}

func (previewDecision) AllowsMutation() bool { return false }
func (previewDecision) Grants(context.Context, string) ([]access.ScopeRef, error) {
	return []access.ScopeRef{{}}, nil
}
func (previewDecision) Check(context.Context, string, ...access.ScopeRef) error { return nil }

func TestPreviewCannotChangePublicationsOrGrants(t *testing.T) {
	t.Parallel()
	m := manager(t, declarations())
	ctx := setup(t, m)
	restricted := api.WithAccess(ctx, previewDecision{})
	id := api.Identity{Principal: flint.Principal{Namespace: "users", Subject: "1"}, CredentialID: "reader"}
	cmd := resource.UpdateCommand{Revision: "1", Values: map[string]any{"disabled": true}}
	if _, err := m.Update(restricted, "catalog", cmd); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("preview update: %v", err)
	}
	if err := m.Seed(restricted); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("preview seed: %v", err)
	}
	if err := m.Enroll(restricted, "catalog", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("preview enrollment: %v", err)
	}
	if err := m.Enroll(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	if err := m.RevokeGrant(restricted, "catalog", id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("preview revoke: %v", err)
	}
	if _, err := m.Grant(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	if current, err := m.ReadForUpdate(ctx, "catalog"); err != nil || current.Revision != "1" {
		t.Fatalf("preview modified settings: %+v, %v", current, err)
	}
}
