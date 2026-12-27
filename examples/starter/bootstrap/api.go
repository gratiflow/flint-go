package bootstrap

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/apitokens"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/examples/starter/policies"
	"github.com/gratiflow/flint-go/resource"
)

const (
	scopeProfileRead  = "profile:read"
	scopeCatalogRead  = "catalog:read"
	scopeCatalogWrite = "catalog:write"

	maxAPITokenDays = 90
	apiListLimit    = 50
	apiMessageKey   = "message"
	apiDataKey      = "data"
)

func apiError(status int, message string) *web.Response {
	return web.JSON(map[string]string{apiMessageKey: message}).WithStatus(status)
}

func starterAPIScopes() []apitokens.Scope {
	return []apitokens.Scope{
		{
			Key:         scopeProfileRead,
			Label:       "Read profile",
			Labels:      map[string]string{"ru": "Чтение профиля"},
			Description: "Inspect the authenticated account and active token via GET /api/me.",
			Descriptions: map[string]string{
				"ru": "Просмотр текущей учётной записи и метаданных токена через GET /api/me.",
			},
		},
		{
			Key:         scopeCatalogRead,
			Label:       "Read catalog",
			Labels:      map[string]string{"ru": "Чтение каталога"},
			Description: "List categories and products via GET /api/categories and GET /api/products.",
			Descriptions: map[string]string{
				"ru": "Просмотр категорий и товаров через GET /api/categories и GET /api/products.",
			},
		},
		{
			Key:         scopeCatalogWrite,
			Label:       "Write catalog",
			Labels:      map[string]string{"ru": "Изменение каталога"},
			Description: "Create catalog products via POST /api/products.",
			Descriptions: map[string]string{
				"ru": "Создание товаров каталога через POST /api/products.",
			},
		},
	}
}

func resolveStarterTokenOwners(ctx context.Context, userIDs []string) (map[string]apitokens.Owner, error) {
	ids := make([]any, 0, len(userIDs))
	for _, raw := range userIDs {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return map[string]apitokens.Owner{}, nil
	}
	type userRow struct {
		ID    int64  `db:"id"`
		Email string `db:"email"`
	}
	rows, err := db.Table("users").
		Select("id", "email").
		WhereIn("id", ids).
		Get[userRow](db.Writer(ctx))
	if err != nil {
		return nil, err
	}
	owners := make(map[string]apitokens.Owner, len(rows))
	for _, row := range rows {
		key := strconv.FormatInt(row.ID, 10)
		owners[key] = apitokens.Owner{
			ID:    key,
			Label: row.Email,
			Email: row.Email,
		}
	}
	return owners, nil
}

func starterTokenManagement(hasAccess, independent bool) apitokens.ManagementConfig {
	cfg := apitokens.ManagementConfig{
		PruneAfterHours: 24,
		ResolveOwners:   resolveStarterTokenOwners,
	}
	if hasAccess {
		return cfg
	}
	if independent {
		cfg.Authorize = func(ctx context.Context, _ apitokens.Action) error {
			p, ok := flint.PrincipalFrom(ctx)
			if !ok || !p.Valid() {
				return resource.ErrForbidden
			}
			return nil
		}
		return cfg
	}
	cfg.Authorize = func(ctx context.Context, _ apitokens.Action) error {
		p, ok := flint.PrincipalFrom(ctx)
		if !ok || !p.Valid() {
			return resource.ErrForbidden
		}
		return policies.PanelPrincipal(ctx, p)
	}
	return cfg
}

func starterAPITokensModule(hasAccess bool) flint.Module {
	mgmt := starterTokenManagement(hasAccess, false)
	return apitokens.Module[models.User](apitokens.Config{
		Scopes:        starterAPIScopes(),
		AllowWildcard: true,
		AllowNoExpiry: true,
		Management:    &mgmt,
	})
}

func starterAPITokenAdminModule(hasAccess bool) flint.Module {
	return apitokens.AdminModule(starterTokenManagement(hasAccess, true))
}

type apiTokenIssueRequest struct {
	Email    string   `json:"email"`
	Password string   `json:"password"`
	Name     string   `json:"name"`
	Scopes   []string `json:"scopes"`
	Days     int      `json:"days"`
	Code     string   `json:"code"`
}

func (f *apiTokenIssueRequest) Rules() validation.Rules {
	return validation.For(
		f,
		rule.Field(&f.Email, rule.Required, rule.Email),
		rule.Field(&f.Password, rule.Required),
		rule.Field(&f.Name, rule.Required),
	)
}

type apiProductCreateRequest struct {
	Name        string  `json:"name"`
	NameEnglish string  `json:"nameEnglish"`
	SKU         *string `json:"sku"`
	Price       int64   `json:"price"`
	SellerID    int64   `json:"sellerId"`
}

func (f *apiProductCreateRequest) Rules() validation.Rules {
	return validation.For(
		f,
		rule.Field(&f.Name, rule.Required),
		rule.Field(&f.SellerID, rule.Required),
	)
}

func starterAPIRoutes(route *routing.Router, _ *config.Config) {
	// Issue a scoped personal access token with host credentials (supports 2FA).
	route.Post("/tokens", apiIssueToken)

	route.Middleware(auth.Authenticate{}).Group(func(authed *routing.Router) {
		authed.Delete("/tokens/current", apiRevokeCurrentToken)
		authed.Get("/me", apiMe).Middleware(auth.RequireScopes(scopeProfileRead))
		authed.Get("/categories", apiListCategories).Middleware(auth.RequireScopes(scopeCatalogRead))
		authed.Get("/products", apiListProducts).Middleware(auth.RequireScopes(scopeCatalogRead))
		authed.Post("/products", apiCreateProduct).Middleware(auth.RequireScopes(scopeCatalogWrite))
	})
}

func apiIssueToken(r *web.Request) *web.Response {
	form, err := r.Validate[apiTokenIssueRequest]()
	if err != nil {
		return web.Fail(err)
	}
	name := strings.TrimSpace(form.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return apiError(http.StatusUnprocessableEntity, "Token name must be 1 to 80 characters.")
	}
	scopes, ok := normalizeStarterAPIScopes(form.Scopes)
	if !ok {
		return apiError(http.StatusUnprocessableEntity, "One or more requested scopes are not allowed.")
	}
	if form.Days < 0 || form.Days > maxAPITokenDays {
		return apiError(http.StatusUnprocessableEntity, "Token lifetime must be between 0 and 90 days.")
	}

	user, err := auth.Validate[models.User](r, form.Email, form.Password)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return apiError(http.StatusUnauthorized, "These credentials do not match our records.")
	}
	if auth.HasTwoFactor(user) {
		if strings.TrimSpace(form.Code) == "" {
			return web.JSON(map[string]bool{"two_factor": true})
		}
		user, err = auth.VerifyTwoFactor(r, user, strings.TrimSpace(form.Code))
		if err != nil {
			return web.Fail(err)
		}
	}

	opts := []auth.TokenOption{auth.WithScopes(scopes...)}
	if form.Days > 0 {
		opts = append(opts, auth.ExpiresIn(time.Duration(form.Days)*24*time.Hour))
	}
	created, err := auth.CreateToken(r, user, name, opts...)
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{
		"token":  created.PlainText(),
		"record": created.Token,
	}).WithStatus(http.StatusCreated).
		WithHeader("Cache-Control", "private, no-store").
		WithHeader("Referrer-Policy", "no-referrer")
}

func normalizeStarterAPIScopes(requested []string) ([]string, bool) {
	if len(requested) == 0 {
		return []string{scopeProfileRead}, true
	}
	if slices.Contains(requested, "*") {
		return []string{"*"}, true
	}
	allowed := map[string]bool{
		scopeProfileRead:  true,
		scopeCatalogRead:  true,
		scopeCatalogWrite: true,
	}
	out := make([]string, 0, len(requested))
	for _, raw := range requested {
		key := strings.TrimSpace(raw)
		if !allowed[key] {
			return nil, false
		}
		if !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out, len(out) > 0
}

func apiRevokeCurrentToken(r *web.Request) *web.Response {
	tok := auth.CurrentToken(r)
	if tok == nil {
		return apiError(http.StatusBadRequest, "No personal access token on this request.")
	}
	if err := tok.Revoke(r); err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

func apiMe(r *web.Request) *web.Response {
	user := auth.User[models.User](r)
	if user == nil {
		return web.Fail(auth.ErrUnauthenticated)
	}
	return web.JSON(map[string]any{
		"user": map[string]any{
			"id":                 user.ID,
			"email":              user.Email,
			"team_id":            user.TeamID,
			"admin":              user.Admin,
			"two_factor_enabled": auth.HasTwoFactor(user),
		},
		"token": auth.CurrentToken(r),
	}).WithHeader("Cache-Control", "private, no-store")
}

func apiListCategories(r *web.Request) *web.Response {
	user := auth.User[models.User](r)
	if user == nil {
		return web.Fail(auth.ErrUnauthenticated)
	}
	rows, err := model.Query[models.Category]().
		WhereEq("team_id", user.TeamID).
		OrderBy("id").
		Limit(apiListLimit).
		Get(r.Context())
	if err != nil {
		return web.Fail(err)
	}
	type categoryItem struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Enabled     bool   `json:"enabled"`
		Locked      bool   `json:"locked"`
	}
	items := make([]categoryItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, categoryItem{
			ID:          row.ID,
			Name:        row.Name,
			Description: row.Description,
			Enabled:     row.Enabled,
			Locked:      row.Locked,
		})
	}
	return web.JSON(map[string]any{apiDataKey: items})
}

func apiListProducts(r *web.Request) *web.Response {
	rows, err := model.Query[models.DemoProduct]().
		WhereNull("deleted_at").
		OrderByDesc("id").
		Limit(apiListLimit).
		Get(r.Context())
	if err != nil {
		return web.Fail(err)
	}
	type productItem struct {
		ID          int64   `json:"id"`
		Name        string  `json:"name"`
		NameEnglish string  `json:"nameEnglish,omitempty"`
		SKU         *string `json:"sku,omitempty"`
		Price       int64   `json:"price"`
		SellerID    int64   `json:"sellerId"`
	}
	items := make([]productItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, productItem{
			ID:          row.ID,
			Name:        row.Name,
			NameEnglish: row.NameEnglish,
			SKU:         row.SKU,
			Price:       row.Price,
			SellerID:    row.SellerID,
		})
	}
	return web.JSON(map[string]any{apiDataKey: items})
}

func apiCreateProduct(r *web.Request) *web.Response {
	form, err := r.Validate[apiProductCreateRequest]()
	if err != nil {
		return web.Fail(err)
	}
	name := strings.TrimSpace(form.Name)
	if name == "" || utf8.RuneCountInString(name) > 255 {
		return apiError(http.StatusUnprocessableEntity, "Product name must be 1 to 255 characters.")
	}
	if form.Price < 0 || form.Price > models.MaxDemoPrice {
		return apiError(http.StatusUnprocessableEntity, "Price is out of allowed bounds.")
	}
	exists, err := db.Table("demo_sellers").WhereEq("id", form.SellerID).Exists(r.Context())
	if err != nil {
		return web.Fail(err)
	}
	if !exists {
		return apiError(http.StatusUnprocessableEntity, "Seller not found.")
	}
	product := models.DemoProduct{
		Name:        name,
		NameEnglish: strings.TrimSpace(form.NameEnglish),
		SKU:         form.SKU,
		Price:       form.Price,
		SellerID:    form.SellerID,
		Revision:    1,
	}
	if err := model.Create(r.Context(), &product); err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{
		apiDataKey: map[string]any{
			"id":          product.ID,
			"name":        product.Name,
			"nameEnglish": product.NameEnglish,
			"sku":         product.SKU,
			"price":       product.Price,
			"sellerId":    product.SellerID,
		},
	}).WithStatus(http.StatusCreated)
}
