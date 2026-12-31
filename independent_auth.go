package flint

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/adminauth"
	intadminauth "github.com/gratiflow/flint-go/internal/adminauth"
	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/internal/rbaccache"
	"github.com/gratiflow/flint-go/internal/rbacsql"
	"github.com/gratiflow/flint-go/resource"
)

const independentAuthModuleID = adminauth.ModuleID

type invitationPanel = modadminauth.InvitationPanel

func compileIndependentBefore(ctx *compileContext) error {
	if ctx.invitation != nil {
		invitation := ctx.invitation.InvitationModule(ctx.modules, accessAdministratorsID, accessAdministratorsPath)
		ctx.modules = append(ctx.modules, invitation)
	}
	return nil
}

func compileIndependentAfter(ctx *compileContext) error {
	if !ctx.bundle.DevHMR {
		if err := ctx.bundle.RequirePages("independent authentication",
			modadminauth.AccountSecurityPage, modadminauth.GuestPage); err != nil {
			return err
		}
		if ctx.panel.config.adminLogoutMode == adminauth.LogoutChoice && !ctx.bundle.LogoutChoice {
			return errors.New(
				"flint: adminauth.LogoutChoice requires logoutChoice capability in the selected client. " +
					"Rebuild the client with the bundled SDK",
			)
		}
	}
	for _, route := range ctx.registry.Routes {
		if modadminauth.IsAdminAuthRoute(route.Path) || (ctx.invitation != nil && route.Path == modadminauth.InvitationAcceptRoute) {
			return fmt.Errorf("flint: independent authentication reserves %s%s", ctx.panel.config.BasePath, route.Path)
		}
	}
	return nil
}

func adminConfig(c panelConfig) modadminauth.Config {
	return modadminauth.Config{
		Enabled: c.independentAuth, BasePath: c.BasePath, LoginURL: c.LoginURL, TablePrefix: c.TablePrefix,
		Providers: c.adminSSO, Locales: c.locales,
		Options: modadminauth.Options{
			Security: c.adminSecurity, PasswordHasher: c.adminPasswordHasher, FirstAdminSetupToken: c.firstAdminSetupToken,
			SignInMode: c.adminSignInMode, LogoutMode: c.adminLogoutMode,
			AuthorizeSSO: c.adminAuthorizeSSO, OwnerSSO: c.adminOwnerSSO,
			Profile: c.adminProfile, Invitations: c.adminInvitations,
			InvitationConnection: c.adminInvitationConnection, InvitationQueue: c.adminInvitationQueue,
		},
	}
}

const ownerSyncTimeout = 2 * time.Second

func (p *Panel) adminHooks() modadminauth.HostHooks {
	return modadminauth.HostHooks{
		UsesBuiltInAccess:  p.setupUsesBuiltInAccess,
		PublishOwnerChange: p.publishAdminOwnerChange,
		SeedStarterRoles:   p.seedStarterRoles,
		NotifyAccessChange: p.notifyInvitationAccessChange,
		RealtimeContext:    p.independentRealtimeContext,
		Registration: func() (string, bool) {
			if ops := p.operations.Load(); ops != nil {
				return ops.prefix, true
			}
			return "", false
		},
		MailReady: &p.authMailReady,
	}
}

func (p *Panel) adminService() *modadminauth.Service {
	return modadminauth.New(adminConfig(p.config), p.adminHooks())
}

func (h *panelHandler) adminHandler() *modadminauth.Handler {
	hooks := h.panel.adminHooks()
	hooks.BindAdmission = h.bindIndependentAdmission
	hooks.RenderPanel = func(r *web.Request, next web.Next, authorized bool) *web.Response {
		return h.render(r, next, &panelAccessState{request: r, panelAuthorized: authorized})
	}
	hooks.SSOFailure = h.ssoFailure
	routes := make([]modadminauth.ReturnRoute, len(h.registry.Routes))
	for j, r := range h.registry.Routes {
		routes[j] = modadminauth.ReturnRoute{Method: r.Method, Path: r.Path, Page: r.Page}
	}
	service := modadminauth.New(adminConfig(h.config), hooks)
	return service.Handler(h.invitation, routes, h.registry.Pages, h.registry.Modules[panelwebAppearanceID])
}

func (p *Panel) newInvitationPanel(c *config.Config, prefix string) (*invitationPanel, error) {
	return p.adminService().NewInvitationPanel(c, prefix)
}

func (h *panelHandler) configureIndependentSession(r *laravel.Registrar, prefix string) error {
	var err error
	h.operations.adminSessionCookie, err = modadminauth.SessionCookie(r, prefix)
	return err
}

func independentProfileModule(c panelConfig) Module {
	return modadminauth.ProfileModule(adminConfig(c))
}

func validateAdminSetup(c panelConfig) error { return modadminauth.ValidateSetup(adminConfig(c)) }

func (p *Panel) adminProvisionCommands(prefix string) []laravel.Command {
	return p.adminService().ProvisionCommands(prefix)
}

func authText(lang, text string) string { return modadminauth.Text(lang, text) }

func (h *panelHandler) bindIndependentAdmission(r *web.Request, id int64) (*web.Request, error) {
	principal := Principal{Namespace: panel.AdminNamespace, Subject: strconv.FormatInt(id, 10)}
	r = withAccessPanel(r.WithContext(WithPrincipal(r.Context(), principal)), h.panel)
	if err := h.panelAdmission(r); err != nil {
		return r, err
	}
	ctx, err := h.panel.bindAccess(r.Context(), principal)
	return r.WithContext(ctx), err
}

func (p *Panel) setupUsesBuiltInAccess() bool {
	return p.config.access != nil && p.config.access.Source == nil
}

func (p *Panel) starterRoles() []rbac.Role {
	if !p.setupUsesBuiltInAccess() || !p.config.access.SeedStarterRoles {
		return nil
	}
	perms := p.accessService().AccessPermissions()
	if len(perms) == 0 {
		if saved := p.compiledPermissions.Load(); saved != nil {
			perms = *saved
		}
	}
	if len(perms) == 0 {
		return nil
	}
	registered := make(map[string]bool, len(perms))
	for _, key := range perms {
		registered[key] = true
	}
	return rbac.StarterRoles(registered)
}

func (p *Panel) seedStarterRoles(ctx context.Context, prefix string) uint64 {
	roles := p.starterRoles()
	if len(roles) == 0 {
		return 0
	}
	store := rbacsql.NewWithIndependentOwners(prefix, db.From(ctx).Writer())
	gen, seeded, err := store.SeedStarterRoles(ctx, roles)
	if err != nil || !seeded {
		return 0
	}
	return gen
}

func (p *Panel) publishAdminOwnerChange(ctx context.Context, prefix string, generation uint64) {
	if generation == 0 {
		return
	}
	if runtime := p.accessRuntime(); runtime != nil {
		if err := runtime.PublishChange(ctx, generation); err != nil {
			slog.WarnContext(ctx, "Flint owner change committed. The access catalog will refresh on schedule.")
		}
		waitCtx, cancel := context.WithTimeout(ctx, ownerSyncTimeout)
		defer cancel()
		if err := runtime.WaitGeneration(waitCtx, generation); err != nil {
			slog.WarnContext(ctx, "Flint owner change committed. The local access snapshot will refresh on schedule.")
		}
		return
	}
	bus, err := p.accessBus(ctx, prefix)
	if err != nil || rbaccache.Publish(ctx, bus, generation) != nil {
		slog.WarnContext(ctx, "Flint owner change committed. The access catalog will refresh on schedule.")
	}
}

func (p *Panel) notifyInvitationAccessChange(ctx context.Context, generation uint64) error {
	err := p.Access().NotifyChange(ctx, generation)
	if runtime := p.accessRuntime(); runtime != nil && generation > 0 {
		waitCtx, cancel := context.WithTimeout(ctx, ownerSyncTimeout)
		defer cancel()
		_ = runtime.WaitGeneration(waitCtx, generation)
	}
	return err
}

func (p *Panel) independentRealtimeContext(ctx context.Context) (context.Context, error) {
	if !p.config.independentAuth {
		return nil, resource.ErrForbidden
	}
	ops := p.operations.Load()
	if ops == nil || ops.app != config.From(ctx) {
		return nil, ErrPanelNotRegistered
	}
	ctx = panelstore.WithPrefix(ctx, ops.prefix)
	return intadminauth.WithSessionCookie(ctx, ops.adminSessionCookie), nil
}

// Auth returns the independent authentication operations for this panel.
func (p *Panel) Auth() adminauth.Service { return modadminauth.NewFacadeService(p.adminService) }
