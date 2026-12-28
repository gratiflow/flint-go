package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/rbacsql"
)

func TestSSOKeyConfirmation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, password   string
		local, confirmed bool
	}{
		{"required provider MFA", "", false, true},
		{"SSO only with old password", "unused", false, true},
		{"enrollment without provider MFA", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, account := confirmationAccount(t, tc.password)
			id := account.ID
			s := Service{ssoOnly: tc.password != "", security: adminauth.Settings{MFA: adminauth.Required}}
			if tc.local {
				s.security.MFA = adminauth.Optional
				if err := db.Table(panelstore.Table(ctx, adminauth.AdminFactors)).Insert(ctx, db.Values{
					"account_id": id, "kind": adminauth.FactorEmail, "revision": "fixture", "secret": "",
				}); err != nil {
					t.Fatal(err)
				}
			}
			r := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, mcpSettings, nil)).WithContext(ctx)
			r.SetSession(session.New(session.NewID(), nil))
			r.Session().Put(adminauth.SSOSessionKey, map[string]any{"Provider": "test", "MFA": tc.confirmed})
			r.Session().Put(adminauth.SSOFreshAtKey, date.Now(ctx).Unix())
			var screen mcpScreen
			ok, err := s.confirmationOptions(r, id, &screen)
			if err != nil || !ok || !screen.SSOReauth || !screen.SSOFresh || !screen.needsMFA || screen.CodeLabel != "" {
				t.Fatalf("SSO options %+v: %v", screen, err)
			}
			key := mcpKey{ID: "test", AccountID: id, SecurityVersion: account.SecurityVersion, Name: "Test", GrantJSON: "{}"}
			err = s.confirmKey(ctx, account, mcpIssueForm{}, adminauth.SessionSSO(r), func(tx context.Context) error {
				return key.insert(tx, time.Hour)
			})
			if err != nil || key.VerifiedMFA != tc.confirmed {
				t.Fatalf("verified MFA = %v: %v", key.VerifiedMFA, err)
			}
			want := mcpSuspended
			if tc.confirmed {
				want = mcpActive
			}
			if got := s.issuedView(r, account, key).Status; got != want {
				t.Fatalf("new key status %q want %q", got, want)
			}
			if err = s.checkMCPAccount(ctx, id, account.SecurityVersion, key.VerifiedMFA); (err == nil) != tc.confirmed {
				t.Fatalf("account verification: %v", err)
			}
		})
	}
}

func confirmationAccount(t *testing.T, password string) (context.Context, adminauth.Account) {
	t.Helper()
	migrations := slices.Concat(adminauth.Migrations(), rbacsql.Migrations(), []db.Migration{mcpMigration()})
	app := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Migrations: migrations,
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	app.Command("migrate --force").AssertSuccessful()
	ctx := app.Context()
	id, err := db.Table(panelstore.Table(ctx, panelstore.AdminAccounts)).InsertGetID(ctx, db.Values{
		"email": "mcp@example.test", "display_name": "Key Owner", "password_hash": password,
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := adminauth.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, account
}
