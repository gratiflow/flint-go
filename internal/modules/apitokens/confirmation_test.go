//nolint:testpackage // Exercise the confirmation callback and its stored result.
package apitokens

import (
	"context"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelstore"
)

func TestSSOTokenUsesConfirmedFactor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		local, confirmed bool
	}{
		{"provider only", false, true},
		{"local enrollment only", true, false},
		{"neither", false, false},
		{"both", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, ctx, owner, r := tokenFixture(t)
			owner.useSSO = true
			owner.security.MFA = adminauth.Optional
			if tc.local {
				if err := db.Table(panelstore.Table(ctx, adminauth.AdminFactors)).Insert(ctx, db.Values{
					"account_id": owner.account.ID, "kind": adminauth.FactorEmail, "revision": "fixture", "secret": "",
				}); err != nil {
					t.Fatal(err)
				}
			}
			r.Session().Put(adminauth.SSOSessionKey, map[string]any{"Provider": "test", "MFA": tc.confirmed})
			r.Session().Put(adminauth.SSOFreshAtKey, date.Now(ctx).Unix())
			var raw string
			err := owner.withConfirmation(r, confirmation{}, func(tx context.Context) error {
				var err error
				_, raw, err = owner.issue(tx, "Test", []string{tokenTestScope}, time.Hour)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			v := tokenVerifier()
			v.Security.MFA = adminauth.Required
			if !tc.confirmed {
				rejectToken(t, ctx, raw, v)
			} else if _, _, err := VerifyAdminToken(ctx, raw, v); err != nil {
				t.Fatalf("confirmed provider factor: %v", err)
			}
		})
	}
}
