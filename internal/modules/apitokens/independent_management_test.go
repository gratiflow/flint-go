//nolint:testpackage // Exercise the independent management policy against real prefixed storage.
package apitokens

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/rbacsql"
	"github.com/gratiflow/flint-go/resource"
)

func TestTokenOwnerIDCast(t *testing.T) {
	t.Parallel()
	for dialect, want := range map[db.Dialect]string{
		db.MariaDB: "CAST(user_id AS CHAR)", db.MySQL: "CAST(user_id AS CHAR)",
		db.SQLite: "CAST(user_id AS TEXT)", db.Postgres: "CAST(user_id AS TEXT)",
	} {
		if got := userIDCastExpr(dialect); got != want {
			t.Errorf("dialect %v: got %q, want %q", dialect, got, want)
		}
	}
}

func TestIndependentOwnerRevocation(t *testing.T) {
	_, ctx, target, _ := tokenFixture(t)
	first, _ := issueToken(t, ctx, target)
	second, _ := issueToken(t, ctx, target)
	actorID, err := db.Table(panelstore.Table(ctx, panelstore.AdminAccounts)).InsertGetID(ctx, db.Values{
		"email": "manager@example.test", "password_hash": "unused", "display_name": "Manager",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx = panel.WithPrincipal(ctx, panel.Principal{Namespace: panel.AdminNamespace, Subject: strconv.FormatInt(actorID, 10)})
	h := adminHandler{independent: true, cfg: ManagementConfig{Authorize: func(context.Context, Action) error { return nil }}}
	if _, err := rbacsql.DesignateAdminOwner(ctx, false, target.account.Email, nil); err != nil {
		t.Fatal(err)
	}
	for _, access := range []bool{false, true} {
		h.hooks.HasAccess = access
		if _, ok, err := h.deleteToken(ctx, first.ID); ok || !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("owner token deletion with Access=%v: %v", access, err)
		}
		if n, err := h.deleteOwnerTokens(ctx, target.subject()); n != 0 || !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("owner bulk deletion with Access=%v: %v", access, err)
		}
	}
	owners := map[string]Owner{target.subject(): {}, strconv.FormatInt(actorID, 10): {}}
	visible, err := h.pageRevocations(ctx, true, owners)
	if err != nil || visible[target.subject()] || !visible[strconv.FormatInt(actorID, 10)] {
		t.Fatalf("unexpected revoke actions: %v, %v", visible, err)
	}
	h.cfg.AuthorizeOwnerRevoke = func(context.Context, int64) error {
		t.Fatal("owner exception called without basic revoke rights")
		return nil
	}
	if visible, err = h.pageRevocations(ctx, false, owners); err != nil || len(visible) != 0 {
		t.Fatalf("unexpected revoke actions without permission: %v, %v", visible, err)
	}
	h.cfg.AuthorizeOwnerRevoke = func(context.Context, int64) error { return errors.New("policy unavailable") }
	if n, err := h.deleteOwnerTokens(ctx, target.subject()); n != 0 || !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("failed policy allowed deletion: %v", err)
	}
	h.cfg.AuthorizeOwnerRevoke = func(tx context.Context, id int64) error {
		if !db.InTransaction(tx) || id != target.account.ID {
			t.Fatal("wrong authorization context or owner")
		}
		return nil
	}
	if _, ok, err := h.deleteToken(ctx, first.ID); err != nil || !ok {
		t.Fatalf("explicit exception: %v", err)
	}
	h.cfg.AuthorizeOwnerRevoke = nil
	if _, err := rbacsql.DesignateAdminOwner(ctx, false, "manager@example.test", nil); err != nil {
		t.Fatal(err)
	}
	if n, err := h.deleteOwnerTokens(ctx, target.subject()); n != 1 || err != nil {
		t.Fatalf("new owner revoked %d: %v", n, err)
	}
	if _, ok, err := h.deleteToken(ctx, second.ID); err != nil || ok {
		t.Fatalf("repeated deletion: %v", err)
	}
}

func TestIndependentManagementCanonicalIDs(t *testing.T) {
	_, ctx, target, r := tokenFixture(t)
	token, _ := issueToken(t, ctx, target)
	h := adminHandler{independent: true}
	r.Header.Set("Accept", "application/json")
	r.SetPathValue("id", "0"+strconv.FormatInt(token.ID, 10))
	if res := h.revoke(r); res.Status != http.StatusNotFound {
		t.Fatalf("noncanonical token ID: HTTP %d", res.Status)
	}
	r.SetPathValue("userId", "0"+target.subject())
	if res := h.revokeAllForOwner(r); res.Status != http.StatusBadRequest {
		t.Fatalf("noncanonical account ID: HTTP %d", res.Status)
	}
	if _, err := db.Table(panelstore.Table(ctx, "admin_setup")).WhereEq("singleton_id", 1).Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := h.deleteToken(ctx, token.ID); ok || err == nil {
		t.Fatalf("missing ownership lock: %v", err)
	}
	if rows, err := target.tokens(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("expected retained token: %v", err)
	}
}
