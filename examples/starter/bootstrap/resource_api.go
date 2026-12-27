package bootstrap

import (
	"context"
	"slices"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/apitokens"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/resource"
)

func starterAdminPersonalTokens(hasAccess bool) flint.Module {
	management := starterTokenManagement(hasAccess, true)
	// The independent directory has its own resolver and storage.
	management.ResolveOwners, management.SearchOwners = nil, nil
	return apitokens.IndependentModule(apitokens.Config{
		Scopes: []apitokens.Scope{{
			Key:   scopeCatalogRead,
			Label: "Read catalog", Labels: map[string]string{"ru": "Чтение каталога"},
			Description:  "List sellers via GET /api/catalog/sellers.",
			Descriptions: map[string]string{"ru": "Просмотр продавцов через GET /api/catalog/sellers."},
		}},
		Management: &management,
	})
}

// The catalog uses the panel's seller declaration but has its own stateless
// route. The existing /api/products and /api/me always belong to host users.
func starterPackages(
	env *config.Env, panel *flint.Panel, modules []flint.Module, independent, hasAccess bool,
) ([]laravel.Package, error) {
	packages := make([]laravel.Package, 1, 2)
	packages[0] = panel
	if !env.Bool("FLINT_DEMO_API_TOKENS", true) || !env.Bool("FLINT_DEMO_CATALOG", true) {
		return packages, nil
	}
	if independent && !slices.ContainsFunc(modules, func(m flint.Module) bool { return m.ID == "flint.api-tokens" }) {
		return packages, nil
	}
	var bind func(context.Context) (context.Context, error)
	if hasAccess {
		bind = panel.BindResourceAccess
	}
	verify := api.LaravelToken
	if independent {
		verify = api.Bearer(panel.VerifyAdminToken)
	}
	server, err := api.New(api.Config{
		Resources: []flint.Registration{flint.Model(sellerResource(false))},
		Publications: []api.Publication{{
			Name: "catalog", Path: "/catalog/sellers", Resource: sellersResource,
			List: []string{"id", demoCatalogNameKey}, Sorts: []string{demoCatalogNameKey},
			PageSize: apiListLimit, Authenticate: verify, BindAccess: bind,
			Authorize: func(ctx context.Context, _ api.Operation) error {
				if independent {
					caller, ok := api.Current(ctx)
					if ok && slices.Contains(caller.Scopes, scopeCatalogRead) {
						return nil
					}
				} else if user := auth.User[models.User](ctx); user != nil && user.Admin && auth.TokenCan(ctx, scopeCatalogRead) {
					return nil
				}
				return resource.ErrForbidden
			},
		}},
	})
	if err != nil {
		return packages, err
	}
	return append(packages, server), nil
}
