// Package adminauth integrates independent account flows with the panel shell.
package adminauth

import (
	"context"
	"sync/atomic"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/modules/profile"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/sociallogin"
)

// SignInMode controls whether local password authentication is enabled alongside SSO.
type SignInMode string

const (
	// SignInPasswordAndSSO allows both local password login and configured SSO providers.
	SignInPasswordAndSSO SignInMode = ""
	// SignInSSOOnly disables local password sign-in, password recovery, and non-SSO sessions.
	SignInSSOOnly SignInMode = "sso_only"
)

// LogoutMode controls whether sign-out ends only the Flint session or also revokes the SSO session.
type LogoutMode string

const (
	// LogoutLocal signs out of the Flint panel session only (default).
	LogoutLocal LogoutMode = ""
	// LogoutProvider signs out of Flint and initiates provider-side SSO logout when supported.
	LogoutProvider LogoutMode = "provider"
	// LogoutChoice lets the administrator choose between local-only and provider-wide sign-out.
	LogoutChoice LogoutMode = "choice"
)

// SSOIdentity pins an exact external identity for first-owner bootstrap in SignInSSOOnly mode.
type SSOIdentity struct {
	Provider string
	Issuer   string
	Subject  string
	Email    string
}

// Options configures Flint's separate administrator accounts,
// browser sessions, MFA, optional SSO, invitations and default profile.
type Options struct {
	// Security configures independent login, MFA, recovery and optional mail.
	Security AdminSecurityConfig
	// PasswordHasher optionally overrides go.laravel.com/hash for independent admin
	// password hashing, verification, and transparent rehash on login.
	// Nil preserves Laravel Go's native hash.From(ctx) driver.
	PasswordHasher adminauth.PasswordHasher
	// SignInMode controls whether local password sign-in is enabled alongside SSO.
	SignInMode SignInMode
	// LogoutMode controls whether sign-out ends only the Flint session or also the SSO provider session.
	LogoutMode LogoutMode
	// AuthorizeSSO optionally enforces a host-defined policy (such as issuer/subject or group allowlists)
	// on every SSO sign-in, link, setup, invitation acceptance, and session check.
	AuthorizeSSO func(context.Context, SSOProof) error
	// OwnerSSO optionally pins an exact external identity (provider, issuer, subject)
	// that can claim the first owner account on an empty SSO-only installation without email matching.
	OwnerSSO *SSOIdentity
	// Providers registers independent SSO methods in display order.
	// Use key "default" for the /auth/sso/callback route.
	Providers []Provider
	// SocialProviders explicitly enables Laravel Social drivers for the panel.
	SocialProviders []sociallogin.Provider
	// Invitations enables owner-issued invitations for independent accounts.
	Invitations bool
	// InvitationConnection optionally routes invitation workflow advance jobs to a named Laravel queue connection.
	InvitationConnection string
	// InvitationQueue optionally routes invitation workflow advance jobs to a named queue.
	InvitationQueue string
	// FirstAdminSetupToken enables one-time browser setup for an empty installation.
	FirstAdminSetupToken string
	// Profile adds host-owned fields to the built-in independent profile.
	// For a host-owned profile, install flint.Profile instead.
	Profile *profile.Editor
}

type Config struct {
	Enabled                         bool
	BasePath, LoginURL, TablePrefix string
	Options
	Providers Providers // Resolved once, including the single-provider shorthand.
	Locales   locale.Options
}

// SSOOnly reports whether this panel enforces strict SSO-only authentication.
func (c Config) SSOOnly() bool { return c.SignInMode == SignInSSOOnly }

type HostHooks struct {
	UsesBuiltInAccess  func() bool
	BindAdmission      func(*web.Request, int64) (*web.Request, error)
	RenderPanel        func(*web.Request, web.Next, bool) *web.Response
	SSOFailure         func(*web.Request) *web.Response
	PublishOwnerChange func(context.Context, string, uint64)
	SeedStarterRoles   func(context.Context, string) uint64
	NotifyAccessChange func(context.Context, uint64) error
	RealtimeContext    func(context.Context) (context.Context, error)
	Registration       func() (prefix string, registered bool)
	MailReady          *atomic.Bool
}

type Service struct {
	config Config
	host   HostHooks
}

func New(cfg Config, host HostHooks) *Service { return &Service{config: cfg, host: host} }

// ReturnRoute describes the registered path without exposing its handler or policy.
type ReturnRoute struct {
	Method, Path, Page string
}

type ReturnValidator struct {
	basePath string
	routes   []ReturnRoute
	pages    map[string]string
}

func (h *ReturnValidator) url(path string) string { return panelweb.URL(h.basePath, path) }

type Handler struct {
	*Service
	ReturnValidator
	invitation    *InvitationPanel
	hasAppearance bool
}

// Handler always supplies return validation, including panels with host-owned login.
func (p *Service) Handler(
	invitation *InvitationPanel, routes []ReturnRoute, pages map[string]string, hasAppearance bool,
) *Handler {
	return &Handler{
		Service: p, invitation: invitation, hasAppearance: hasAppearance,
		ReturnValidator: ReturnValidator{basePath: p.config.BasePath, routes: routes, pages: pages},
	}
}

func (h *Handler) bindPasswordHasher(r *web.Request, next web.Next) *web.Response {
	if h.config.PasswordHasher == nil {
		return next(r)
	}
	return next(r.WithContext(adminauth.WithPasswordHasher(r.Context(), h.config.PasswordHasher)))
}

func (h *Handler) RegisterRoutes(group *routing.Router, initialize, sessionsForPanel web.MiddlewareFunc) *routing.Router {
	group = group.Middleware(
		web.MiddlewareFunc(privateAdminResponse),
		web.MiddlewareFunc(h.bindPasswordHasher),
		web.MiddlewareFunc(h.PresentAdminAuth),
	)
	sessions := web.MiddlewareFunc(adminauth.Sessions)
	csrf := web.MiddlewareFunc(adminauth.CSRF)
	guestCSRF := web.MiddlewareFunc(h.guestAuthCSRF)
	authGroup := group.Middleware(sessions, guestCSRF)
	h.registerAdminSignIn(group.Middleware(initialize, sessions, guestCSRF))
	h.registerAdminSecurity(authGroup)
	h.registerAdminSSO(authGroup)
	h.registerAdminSetup(authGroup)
	if h.invitation != nil {
		h.invitation.registerGuest(authGroup)
	}
	panel := group.Middleware(initialize, sessionsForPanel, web.MiddlewareFunc(PanelFormCSRF))
	group.Middleware(sessions, csrf).Post(panelweb.AdminLogoutPath, h.signOutAdmin).Name("flint.admin.logout")
	return panel
}
