// Package apitokens implements separate host and administrator credentials.
package apitokens

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/auth"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	// ModuleID identifies the self-service API tokens module (and optional paired admin screen).
	ModuleID = "flint.api-tokens"
	// AdminModuleID identifies the standalone admin-only API tokens management module.
	AdminModuleID = "flint.api-tokens.admin"

	// View permits inspecting personal access tokens in the admin management screen.
	View = "flint.api_tokens.view"
	// Revoke permits revoking individual or per-user personal access tokens.
	Revoke = "flint.api_tokens.revoke"
	// Prune permits purging expired personal access tokens.
	Prune = "flint.api_tokens.prune"

	// PersonalPage is the Inertia component for self-service API tokens.
	PersonalPage = "Flint/Settings/APITokens"
	// AdminPage is the Inertia component for admin management of user API tokens.
	AdminPage = "Flint/Settings/APITokensAdmin"

	// PersonalPath is the panel-relative URL for self-service API tokens.
	PersonalPath = "/settings/api-tokens"
	// AdminPath is the panel-relative URL for admin management of user API tokens.
	AdminPath = "/settings/user-api-tokens"

	// PersonalDestination identifies the personal API tokens settings destination.
	PersonalDestination = "flint.settings.api-tokens"
	// AdminDestination identifies the admin user API tokens destination.
	AdminDestination = "flint.settings.user-api-tokens"

	AdminView              = "flint.admin_tokens.view"
	AdminRevoke            = "flint.admin_tokens.revoke"
	AdminPrune             = "flint.admin_tokens.prune"
	independentPath        = "/settings/admin-api-tokens"
	independentDestination = "flint.settings.admin-api-tokens"

	defaultPruneAfterHours = 24
	maxPruneAfterHours     = 24 * 365 * 100
	maxScopeKeyLength      = 64
	maxTokenNameLength     = 80
)

// Action names an administrative operation on personal_access_tokens.
type Action string

const (
	// ActionView lists and inspects non-secret token metadata.
	ActionView Action = "view"
	// ActionRevoke revokes one token or all tokens for an owner.
	ActionRevoke Action = "revoke"
	// ActionPrune deletes expired tokens older than the configured retention age.
	ActionPrune Action = "prune"
)

// Scope declares one allowlisted token scope selectable by users.
type Scope struct {
	Key          string
	Label        string
	Labels       map[string]string
	Description  string
	Descriptions map[string]string
}

// Lifetime declares one selectable token expiration preset.
type Lifetime struct {
	// Days is the lifetime in days. Zero means never expires (requires AllowNoExpiry).
	Days   int
	Label  string
	Labels map[string]string
}

// Owner describes the display identity of a personal access token owner.
type Owner struct {
	ID    string
	Label string
	Email string
}

// ManagementConfig configures admin inspection, revocation and pruning of personal_access_tokens.
type ManagementConfig struct {
	// Table overrides the personal_access_tokens table name (defaults to "personal_access_tokens").
	Table string
	// ShowInNavigation also adds User API tokens to the main sidebar navigation.
	ShowInNavigation bool
	// PruneAfterHours sets the retention window for pruning expired tokens (defaults to 24).
	PruneAfterHours int
	// ResolveOwners optionally resolves owner labels/emails in a single batch per page.
	ResolveOwners func(ctx context.Context, userIDs []string) (map[string]Owner, error)
	// SearchOwners optionally returns owner user IDs matching a search query (for example by email or name).
	SearchOwners func(ctx context.Context, query string) ([]string, error)
	// Authorize supplies an explicit host policy when Access RBAC is not installed,
	// or narrows Access RBAC when both are configured.
	Authorize func(ctx context.Context, action Action) error
	// AuthorizeOwnerRevoke optionally lets a non-owner revoke an independent
	// panel owner's tokens after ordinary revoke authorization. Return nil to
	// allow the target account. Keep this check read-only: it runs once per
	// distinct owner on list pages and again in the revocation transaction.
	// It does not apply to host user tokens or personal self-service.
	AuthorizeOwnerRevoke func(ctx context.Context, ownerID int64) error
}

// Config configures personal self-service API tokens (and optional admin management).
type Config struct {
	// Scopes declares the allowlisted token scopes users may choose.
	Scopes []Scope
	// AllowWildcard permits issuing full-access ("*") tokens.
	// Startup fails closed if Scopes is empty and AllowWildcard is false.
	AllowWildcard bool
	// Lifetimes configures selectable expiration presets (defaults to 7, 30, 90 days).
	Lifetimes []Lifetime
	// DefaultLifetimeDays selects the default preset (defaults to 30 when available,
	// otherwise the first positive preset, or 0 when only non-expiring tokens are configured).
	DefaultLifetimeDays int
	// MaxLifetimeDays caps token lifetimes (defaults to the maximum configured preset).
	MaxLifetimeDays int
	// AllowNoExpiry permits issuing non-expiring tokens (Days == 0).
	AllowNoExpiry bool
	// Management optionally enables the Project settings admin screen alongside self-service.
	Management *ManagementConfig
}

// HostHooks binds panel runtime capabilities at compile time.
type HostHooks struct {
	Security  adminauth.Settings
	SSOOnly   bool
	BasePath  string
	HasAccess bool
	Can       func(context.Context, string) bool
	Journal   func() *audit.Journal
}

// Feature attaches compile-time binding metadata to API token modules.
type Feature struct {
	Independent   bool
	Scopes        []Scope
	Personal      bool
	HasManagement bool
	Pages         []string
	Bind          func(mod panelweb.Module, hooks HostHooks) (panelweb.Module, error)
}

func defaultLifetimes() []Lifetime {
	return []Lifetime{
		{Days: 7, Label: "7 days", Labels: map[string]string{"ru": "7 дней"}},
		{Days: 30, Label: "30 days", Labels: map[string]string{"ru": "30 дней"}},
		{Days: 90, Label: "90 days", Labels: map[string]string{"ru": "90 дней"}},
	}
}

func cloneConfig(cfg Config) Config {
	out := cfg
	if len(cfg.Scopes) > 0 {
		out.Scopes = make([]Scope, len(cfg.Scopes))
		for i, s := range cfg.Scopes {
			s.Labels = maps.Clone(s.Labels)
			s.Descriptions = maps.Clone(s.Descriptions)
			out.Scopes[i] = s
		}
	}
	if len(cfg.Lifetimes) > 0 {
		out.Lifetimes = make([]Lifetime, len(cfg.Lifetimes))
		for i, l := range cfg.Lifetimes {
			l.Labels = maps.Clone(l.Labels)
			out.Lifetimes[i] = l
		}
	}
	if cfg.Management != nil {
		copied := *cfg.Management
		out.Management = &copied
	}
	return out
}

func normalizeConfig(cfg Config) (Config, error) {
	out := cloneConfig(cfg)
	if err := normalizeScopes(&out); err != nil {
		return Config{}, err
	}
	if err := normalizeLifetimes(&out); err != nil {
		return Config{}, err
	}
	if out.Management != nil {
		if _, err := normalizeManagement(*out.Management); err != nil {
			return Config{}, err
		}
	}
	return out, nil
}

func normalizeScopes(out *Config) error {
	if len(out.Scopes) == 0 && !out.AllowWildcard {
		return errors.New("flint/apitokens: configure at least one Scope or set AllowWildcard: true")
	}
	seenScopes := make(map[string]bool, len(out.Scopes))
	for i := range out.Scopes {
		key := strings.TrimSpace(out.Scopes[i].Key)
		if key == "" || len(key) > maxScopeKeyLength || key == "*" || strings.ContainsAny(key, " \t\r\n") {
			return fmt.Errorf("flint/apitokens: invalid scope key %q", out.Scopes[i].Key)
		}
		if seenScopes[key] {
			return fmt.Errorf("flint/apitokens: duplicate scope key %q", key)
		}
		seenScopes[key] = true
		out.Scopes[i].Key = key
		if strings.TrimSpace(out.Scopes[i].Label) == "" {
			out.Scopes[i].Label = key
		}
	}
	return nil
}

func normalizeLifetimes(out *Config) error {
	if len(out.Lifetimes) == 0 {
		out.Lifetimes = defaultLifetimes()
	}
	seenDays := make(map[int]bool, len(out.Lifetimes)+1)
	maxPreset := 0
	for i := range out.Lifetimes {
		days := out.Lifetimes[i].Days
		if days < 0 {
			return fmt.Errorf("flint/apitokens: invalid negative lifetime %d", days)
		}
		if days == 0 && !out.AllowNoExpiry {
			return errors.New("flint/apitokens: lifetime with Days == 0 requires AllowNoExpiry: true")
		}
		if seenDays[days] {
			return fmt.Errorf("flint/apitokens: duplicate lifetime %d", days)
		}
		seenDays[days] = true
		if days > maxPreset {
			maxPreset = days
		}
		if strings.TrimSpace(out.Lifetimes[i].Label) == "" {
			out.Lifetimes[i].Label = defaultLifetimeLabel(days)
		}
	}
	if out.AllowNoExpiry && !seenDays[0] {
		out.Lifetimes = append(out.Lifetimes, Lifetime{
			Days: 0, Label: "Never expires", Labels: map[string]string{"ru": "Без срока"},
		})
		seenDays[0] = true
	}
	return validateLifetimeBounds(out, seenDays, maxPreset)
}

func defaultLifetimeLabel(days int) string {
	if days == 0 {
		return "Never expires"
	}
	return fmt.Sprintf("%d days", days)
}

func validateLifetimeBounds(out *Config, seenDays map[int]bool, maxPreset int) error {
	if out.MaxLifetimeDays < 0 {
		return fmt.Errorf("flint/apitokens: invalid MaxLifetimeDays %d", out.MaxLifetimeDays)
	}
	if out.MaxLifetimeDays == 0 && maxPreset > 0 {
		out.MaxLifetimeDays = maxPreset
	}
	if out.MaxLifetimeDays > 0 {
		for _, lt := range out.Lifetimes {
			if lt.Days > out.MaxLifetimeDays {
				return fmt.Errorf("flint/apitokens: lifetime %d exceeds MaxLifetimeDays %d", lt.Days, out.MaxLifetimeDays)
			}
		}
	}
	if out.DefaultLifetimeDays < 0 {
		return fmt.Errorf("flint/apitokens: invalid DefaultLifetimeDays %d", out.DefaultLifetimeDays)
	}
	if out.DefaultLifetimeDays == 0 {
		out.DefaultLifetimeDays = pickDefaultLifetime(out.Lifetimes, seenDays)
		return nil
	}
	if !seenDays[out.DefaultLifetimeDays] {
		return fmt.Errorf("flint/apitokens: DefaultLifetimeDays %d must match a configured Lifetime", out.DefaultLifetimeDays)
	}
	return nil
}

func pickDefaultLifetime(lifetimes []Lifetime, seenDays map[int]bool) int {
	if seenDays[30] {
		return 30
	}
	for _, lt := range lifetimes {
		if lt.Days > 0 {
			return lt.Days
		}
	}
	return 0
}

func normalizeManagement(cfg ManagementConfig) (ManagementConfig, error) {
	if err := ValidateTable(cfg.Table); err != nil {
		return ManagementConfig{}, err
	}
	if cfg.PruneAfterHours < 0 || cfg.PruneAfterHours > maxPruneAfterHours {
		return ManagementConfig{}, fmt.Errorf("flint/apitokens: invalid PruneAfterHours %d", cfg.PruneAfterHours)
	}
	if cfg.PruneAfterHours == 0 {
		cfg.PruneAfterHours = defaultPruneAfterHours
	}
	return cfg, nil
}

// New constructs the personal self-service API tokens module (and optional admin management).
func New[U auth.Authenticatable](cfg Config) panelweb.Module {
	return newPersonal(cfg, hostAccount[U], false)
}

// NewIndependent installs self-service tokens owned by Flint administrators.
func NewIndependent(cfg Config) panelweb.Module {
	return newPersonal(cloneConfig(cfg), nil, true)
}

func newPersonal(cfg Config, resolve ownerResolver, independent bool) panelweb.Module {
	pages := []string{PersonalPage}
	if cfg.Management != nil {
		pages = append(pages, AdminPage)
	}
	mod := panelweb.Module{
		ID:       ModuleID,
		Requires: []string{panelweb.SettingsID},
		Pages:    slices.Clone(pages),
	}
	if independent {
		installAdminTokens(&mod)
	}
	panelweb.MarkPanelJournalWriter(&mod)
	panelweb.SetModuleFeature(&mod, Feature{
		Personal:      true,
		Independent:   independent,
		Scopes:        cfg.Scopes,
		HasManagement: cfg.Management != nil,
		Pages:         pages,
		Bind: func(base panelweb.Module, hooks HostHooks) (panelweb.Module, error) {
			norm, err := normalizeConfig(cfg)
			if err != nil {
				return panelweb.Module{}, err
			}
			owner := resolve
			if independent {
				if norm.AllowWildcard || norm.AllowNoExpiry || int64(norm.MaxLifetimeDays) > math.MaxInt64/int64(24*time.Hour) {
					return panelweb.Module{}, errors.New("flint/apitokens: administrator tokens require explicit scopes and finite lifetimes")
				}
				owner = hooks.independentAccount
			}
			base = bindPersonalRoutes(base, norm, hooks, owner, independent)
			if norm.Management != nil {
				base, err = bindAdminRoutes(base, *norm.Management, hooks, independent)
				if err != nil {
					return panelweb.Module{}, err
				}
			}
			return base, nil
		},
	})
	return mod
}

// NewAdmin constructs the standalone admin management module for personal_access_tokens.
func NewAdmin(cfg ManagementConfig) panelweb.Module {
	pages := []string{AdminPage}
	mod := panelweb.Module{
		ID:       AdminModuleID,
		Requires: []string{panelweb.SettingsID},
		Pages:    slices.Clone(pages),
	}
	panelweb.MarkPanelJournalWriter(&mod)
	panelweb.SetModuleFeature(&mod, Feature{
		Personal:      false,
		HasManagement: true,
		Pages:         pages,
		Bind: func(base panelweb.Module, hooks HostHooks) (panelweb.Module, error) {
			return bindAdminRoutes(base, cfg, hooks, false)
		},
	})
	return mod
}

func bindPersonalRoutes(
	base panelweb.Module, cfg Config, hooks HostHooks, resolve ownerResolver, independent bool,
) panelweb.Module {
	h := &personalHandler{cfg: cfg, hooks: hooks, currentUser: resolve}
	const title = "API tokens"
	titles := map[string]string{"ru": "API-токены"}
	throttle := middleware.ThrottlePerMinute(15).WithBucket("flint.api_tokens.personal")

	base.Settings = append(base.Settings, panelweb.Setting{
		ID:           PersonalDestination,
		Group:        panelweb.SettingSecurity,
		Title:        title,
		Titles:       titles,
		Order:        58,
		URL:          panelweb.URL(hooks.BasePath, PersonalPath),
		SettingsPage: true,
		Authorize:    authorizePersonal,
	})
	base.Routes = append(base.Routes,
		(panelweb.Route{
			Method:    http.MethodGet,
			Path:      PersonalPath,
			Page:      PersonalPage,
			Authorize: authorizePersonal,
			Handler:   h.show,
		}).WithNavigation(panelweb.Navigation{
			ID:     PersonalDestination,
			Parent: panelweb.SettingsID,
			Hidden: true,
			Title:  title,
			Titles: titles,
		}),
		panelweb.APIRoute(panelweb.Route{
			Method:     http.MethodPost,
			Path:       PersonalPath,
			Authorize:  authorizePersonal,
			Middleware: []web.Middleware{throttle},
			Handler:    h.create,
		}),
		panelweb.APIRoute(panelweb.Route{
			Method:     http.MethodPost,
			Path:       PersonalPath + "/{id}/revoke",
			Authorize:  authorizePersonal,
			Middleware: []web.Middleware{throttle},
			Handler:    h.revoke,
		}),
		panelweb.APIRoute(panelweb.Route{
			Method:     http.MethodPost,
			Path:       PersonalPath + "/revoke-all",
			Authorize:  authorizePersonal,
			Middleware: []web.Middleware{throttle},
			Handler:    h.revokeAll,
		}),
	)
	if independent {
		base.Routes = append(base.Routes, panelweb.APIRoute(panelweb.Route{
			Method: http.MethodPost, Path: PersonalPath + codePath,
			Authorize: authorizePersonal, Middleware: []web.Middleware{throttle},
			Handler: hooks.sendCode,
		}))
	}
	return base
}

func bindAdminRoutes(
	base panelweb.Module, raw ManagementConfig, hooks HostHooks, independent bool,
) (panelweb.Module, error) {
	cfg, err := normalizeManagement(raw)
	if err != nil {
		return panelweb.Module{}, err
	}
	if !hooks.HasAccess && cfg.Authorize == nil {
		return panelweb.Module{}, errors.New(
			"flint/apitokens: admin token management requires access.Module or ManagementConfig.Authorize",
		)
	}
	h := &adminHandler{cfg: cfg, hooks: hooks, path: AdminPath, independent: independent, auditName: AdminModuleID}
	title := "User API tokens"
	titles := map[string]string{"ru": "API-токены пользователей"}
	destination := AdminDestination
	if independent {
		if cfg.Table != "" || cfg.ResolveOwners != nil || cfg.SearchOwners != nil {
			return panelweb.Module{}, errors.New("flint/apitokens: administrator tokens require Flint storage and owners")
		}
		h.path, h.auditName = independentPath, "flint.admin-tokens"
		title, titles["ru"] = "Administrator API tokens", "API-токены администраторов"
		destination = independentDestination
	}
	viewPerm, revokePerm, prunePerm := "", "", ""
	if hooks.HasAccess {
		viewPerm = h.permissionForAction(ActionView)
		revokePerm = h.permissionForAction(ActionRevoke)
		prunePerm = h.permissionForAction(ActionPrune)
		base.Permissions = append(base.Permissions, viewPerm, revokePerm, prunePerm)
	}

	navParent := panelweb.SettingsID
	navHidden := true
	navOrder := 62
	navIcon := ""
	if cfg.ShowInNavigation {
		navParent = panelweb.HomeDestination
		navHidden = false
		navOrder = 86
		navIcon = "key"
	}

	base.Settings = append(base.Settings, panelweb.Setting{
		ID:           destination,
		Group:        panelweb.SettingProject,
		Title:        title,
		Titles:       titles,
		Order:        62,
		URL:          panelweb.URL(hooks.BasePath, h.path),
		SettingsPage: true,
		Authorize:    h.authorizeSetting,
	})
	base.Routes = append(base.Routes,
		(panelweb.Route{
			Method:       http.MethodGet,
			Path:         h.path,
			Page:         AdminPage,
			Permission:   viewPerm,
			Authorize:    h.authorizeView,
			ReadOnlyView: true,
			Handler:      h.list,
		}).WithNavigation(panelweb.Navigation{
			ID:     destination,
			Parent: navParent,
			Hidden: navHidden,
			Order:  navOrder,
			Icon:   navIcon,
			Title:  title,
			Titles: titles,
		}),
		panelweb.APIRoute(panelweb.Route{
			Method:     http.MethodPost,
			Path:       h.path + "/{id}/revoke",
			Permission: revokePerm,
			Authorize:  h.authorizeRevoke,
			Handler:    h.revoke,
		}),
		panelweb.APIRoute(panelweb.Route{
			Method:     http.MethodPost,
			Path:       h.path + "/owners/{userId}/revoke-all",
			Permission: revokePerm,
			Authorize:  h.authorizeRevoke,
			Handler:    h.revokeAllForOwner,
		}),
		panelweb.APIRoute(panelweb.Route{
			Method:     http.MethodPost,
			Path:       h.path + "/prune",
			Permission: prunePerm,
			Authorize:  h.authorizePrune,
			Handler:    h.prune,
		}),
	)
	return base, nil
}
