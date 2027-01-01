// Package hosttwofactor implements host-session two-factor authentication settings
// and branded challenge views backed by go.laravel.com/auth.
package hosttwofactor

import (
	"context"
	"html/template"
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/locale"
	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	// ModuleID identifies the built-in host two-factor authentication module.
	ModuleID = "flint.two-factor"
	// DestinationID identifies the personal settings destination for host 2FA.
	DestinationID = "flint.settings.two-factor"
	// SettingsPath is the panel-relative settings page URL.
	SettingsPath = "/settings/two-factor"
	// SetupPath is the panel-relative document-boundary QR/confirmation URL.
	SetupPath = "/settings/two-factor/setup"

	settingsTitle = "Two-factor authentication"
)

// Config configures the host two-factor authentication module.
type Config struct {
	// Required forces authenticated host panel users without confirmed 2FA to
	// complete enrollment before accessing other panel routes and blocks
	// disabling 2FA from the panel settings screen.
	Required bool
	// RecoveryURL is a local absolute path to the host's verified replacement
	// process. Omit it when the application has no such route.
	RecoveryURL string
}

// HostRuntime supplies panel-level presentation and routing context bound at compile time.
type HostRuntime struct {
	BasePath         string
	TablePrefix      func() string
	HasAppearance    bool
	HasPersonalTheme bool
	Locales          locale.Options
	ViteTags         func(context.Context) (template.HTML, error)
}

// GateFunc enforces mandatory host 2FA after panel admission and RBAC binding.
type GateFunc func(r *web.Request, routePath string, isAPIOrFile bool) *web.Response

// Feature carries compile-time binding hooks attached to the host two-factor module.
type Feature struct {
	Config Config
	Bind   func(mod panelweb.Module, rt HostRuntime) (panelweb.Module, GateFunc)
}

// New constructs the host two-factor authentication module for user type U.
func New[U auth.TwoFactorAuthenticatable](cfg Config) panelweb.Module {
	mod := panelweb.Module{
		ID:       ModuleID,
		Requires: []string{panelweb.SettingsID},
		Pages:    []string{modadminauth.AccountSecurityPage, modadminauth.GuestPage},
	}
	panelweb.SetModuleFeature(&mod, Feature{
		Config: cfg,
		Bind: func(base panelweb.Module, rt HostRuntime) (panelweb.Module, GateFunc) {
			h := &handler[U]{cfg: cfg, rt: rt}
			titles := map[string]string{"ru": "Двухфакторная аутентификация"}
			throttle := middleware.ThrottlePerMinute(15).WithBucket("flint.host.two_factor")

			base.Settings = append(base.Settings, panelweb.Setting{
				ID:           DestinationID,
				Group:        panelweb.SettingSecurity,
				Title:        settingsTitle,
				Titles:       titles,
				Order:        55,
				URL:          panelweb.URL(rt.BasePath, SettingsPath),
				SettingsPage: true,
				Authorize:    authorizePersonal,
			})
			base.Routes = append(base.Routes,
				(panelweb.Route{
					Method:    http.MethodGet,
					Path:      SettingsPath,
					Page:      modadminauth.AccountSecurityPage,
					Authorize: authorizePersonal,
					Handler:   h.show,
				}).WithNavigation(panelweb.Navigation{
					ID:     DestinationID,
					Parent: panelweb.SettingsID,
					Hidden: true,
					Title:  settingsTitle,
					Titles: titles,
				}),
				panelweb.Route{
					Method:      http.MethodPost,
					Path:        SettingsPath,
					Destination: DestinationID,
					Authorize:   authorizePersonal,
					Middleware:  []web.Middleware{throttle},
					Handler:     h.submit,
				},
				panelweb.Route{
					Method:      http.MethodGet,
					Path:        SetupPath,
					Destination: DestinationID,
					Authorize:   authorizePersonal,
					Handler:     h.showSetup,
				},
				panelweb.Route{
					Method:      http.MethodPost,
					Path:        SetupPath,
					Destination: DestinationID,
					Authorize:   authorizePersonal,
					Middleware:  []web.Middleware{throttle},
					Handler:     h.submitSetup,
				},
			)
			if cfg.Required {
				return base, h.enforceRequired
			}
			return base, nil
		},
	})
	return mod
}
