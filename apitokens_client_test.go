//nolint:testpackage // The compile hook owns the optional client capability boundary.
package flint

import (
	"strings"
	"testing"

	"go.laravel.com/auth"

	"github.com/gratiflow/flint-go/apitokens"
	"github.com/gratiflow/flint-go/internal/clientbundle"
	inttokens "github.com/gratiflow/flint-go/internal/modules/apitokens"
)

func TestIndependentAPITokensClientCapability(t *testing.T) {
	t.Parallel()
	cfg := apitokens.Config{Scopes: []apitokens.Scope{{Key: "catalog:read"}}}
	for _, client := range []Client{React, Vue} {
		legacy := clientBundle{Manifest: clientbundle.Manifest{
			Client: client, Contract: 9, Pages: []string{inttokens.PersonalPage, inttokens.AdminPage},
		}}
		for _, module := range []Module{
			apitokens.Module[auth.Authenticatable](cfg), apitokens.AdminModule(apitokens.ManagementConfig{}),
		} {
			if err := compileAPITokensAfter(&compileContext{module: module, bundle: legacy}); err != nil {
				t.Fatalf("existing token module must still load for %s: %v", client, err)
			}
		}
		independent := apitokens.IndependentModule(cfg)
		ctx := &compileContext{module: independent, bundle: legacy}
		if err := compileAPITokensAfter(ctx); err == nil || !strings.Contains(err.Error(), "independentApiTokens") {
			t.Fatalf("missing %s capability must prevent startup: %v", client, err)
		}
		ctx.bundle.IndependentAPITokens = true
		if err := compileAPITokensAfter(ctx); err != nil {
			t.Fatalf("current %s client rejected: %v", client, err)
		}
		ctx.bundle = clientbundle.Dev(client)
		if err := compileAPITokensAfter(ctx); err != nil {
			t.Fatalf("local HMR rejected: %v", err)
		}
	}
}

func TestMissingAuthenticationPageDiagnostic(t *testing.T) {
	t.Parallel()
	cfg := apitokens.Config{Scopes: []apitokens.Scope{{Key: "catalog:read"}}}
	ctx := &compileContext{module: apitokens.IndependentModule(cfg)}
	ctx.bundle.IndependentAPITokens = true
	for _, check := range []func(*compileContext) error{compileIndependentAfter, compileHostTwoFactorAfter, compileAPITokensAfter} {
		err := check(ctx)
		if err == nil || !strings.Contains(err.Error(), `requires page "Flint/`) ||
			!strings.Contains(err.Error(), "SDK") || strings.Contains(err.Error(), "pagesDir") {
			t.Errorf("unexpected page diagnostic: %v", err)
		}
	}
}
