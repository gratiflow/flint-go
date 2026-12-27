package adminauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/rbacsql"
)

const adminSetupPath = "/auth/register"

func ValidateSetup(cfg Config) error {
	if cfg.FirstAdminSetupToken == "" {
		return nil
	}
	if !cfg.Enabled {
		return errors.New("flint: first administrator setup requires IndependentAuth")
	}
	token, err := hex.DecodeString(cfg.FirstAdminSetupToken)
	if err != nil || len(token) != sha256.Size {
		return errors.New("flint: FIRST_ADMIN_SETUP_TOKEN must contain 32 random bytes encoded as hex")
	}
	return nil
}

// ReportAdminSetup checks the startup status after migrations. A retained
// token is safe to ignore once the persistent setup fence has closed.
func (p *Service) ReportAdminSetup(ctx context.Context) error {
	if p.config.FirstAdminSetupToken == "" {
		return nil
	}
	prefix, registered := p.host.Registration()
	if !registered {
		return panel.ErrPanelNotRegistered
	}
	available, err := rbacsql.AdminSetupAvailable(panelstore.WithPrefix(ctx, prefix))
	if err != nil {
		return err
	}
	if !available {
		slog.WarnContext(ctx, "Flint administrator setup is closed. Remove the one-time setting from the environment.",
			"setting", "FIRST_ADMIN_SETUP_TOKEN")
	}
	return nil
}

func (h *Handler) registerAdminSetup(group *routing.Router) {
	if h.config.FirstAdminSetupToken == "" {
		return
	}
	group.Get(adminSetupPath, h.showAdminSetup).Name("flint.admin.setup")
	group.Post(adminSetupPath, h.submitAdminSetup).
		Middleware(middleware.ThrottlePerMinute(6).WithBucket("flint.admin.setup")).Name("flint.admin.setup.submit")
}

func (h *Handler) adminSetupAvailable(r *web.Request) bool {
	if h.config.FirstAdminSetupToken == "" {
		return false
	}
	available, err := rbacsql.AdminSetupAvailable(r.Context())
	if err != nil {
		r.Report(err)
	}
	return available
}

func (h *Handler) showAdminSetup(r *web.Request) *web.Response {
	if !h.adminSetupAvailable(r) {
		return web.Abort(http.StatusNotFound)
	}
	return h.adminSetupPage(r, "", http.StatusOK)
}

func (h *Handler) adminSetupPage(r *web.Request, message string, status int) *web.Response {
	props := map[string]any{
		"setupURL": h.url(adminSetupPath), "loginURL": h.config.LoginURL, "message": message,
		guestSSOOnlyKey: h.config.SSOOnly(),
	}
	if h.config.SSOOnly() {
		var choices []guestChoice
		for _, p := range h.config.Providers {
			if p.social == nil {
				choices = append(choices, guestChoice{Value: p.Key, Label: p.Label})
			}
		}
		props["ssoChoices"] = choices
	}
	return guestAuthPage(r, guestSetup, props, "Set up the first administrator", status, false)
}

func (h *Handler) submitAdminSetup(r *web.Request) *web.Response {
	if !h.adminSetupAvailable(r) {
		return web.Abort(http.StatusNotFound)
	}
	var form struct {
		Email        string `json:"email"`
		Password     string `json:"password"`
		Confirmation string `json:"confirmation"`
		Token        string `json:"token"`
		Provider     string `json:"provider"`
	}
	if err := r.BindInto(&form); err != nil || len(form.Token) != sha256.Size*2 {
		return h.adminSetupPage(r, "Check the setup token and form fields.", http.StatusUnprocessableEntity)
	}
	expected := sha256.Sum256([]byte(strings.ToLower(h.config.FirstAdminSetupToken)))
	provided := sha256.Sum256([]byte(strings.ToLower(form.Token)))
	if subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
		return h.adminSetupPage(r, "Check the setup token and form fields.", http.StatusUnprocessableEntity)
	}
	if h.config.SSOOnly() {
		email, ok := adminauth.NormalizeAdminEmail(form.Email)
		if !ok {
			return h.adminSetupPage(r, "Enter a valid email address.", http.StatusUnprocessableEntity)
		}
		provider, ok := h.resolveSSOOnlyProvider(form.Provider)
		if !ok {
			return h.adminSetupPage(r, "Select an SSO provider.", http.StatusUnprocessableEntity)
		}
		intent := ssoSetupIntent{
			ID: rand.Text(), Provider: provider.Key, Email: email,
			Expires: date.Now(r).Add(5 * time.Minute).Unix(),
		}
		r.Session().Put(ssoSetupIntentKey, intent)
		q := url.Values{"setupIntent": {intent.ID}, guestFreshParam: {"1"}}
		if provider.Key != adminauth.DefaultSSOProvider {
			q.Set(providerQuery, provider.Key)
		}
		return Redirect(h.authPath("sso") + "?" + q.Encode())
	}
	if form.Password != form.Confirmation {
		return h.adminSetupPage(r, "The passwords do not match.", http.StatusUnprocessableEntity)
	}

	email, digest, err := adminauth.PrepareAdminCredentials(r.Context(), form.Email, form.Password)
	if err != nil {
		return h.adminSetupPage(r, "Enter a valid email and a password of at least 12 characters.", http.StatusUnprocessableEntity)
	}
	const action = "admin.setup.web"
	ctx := adminauth.WithOperation(r.Context())
	generation, err := rbacsql.ProvisionAdmin(ctx, h.host.UsesBuiltInAccess(), true,
		email, digest, auditAdminProvision(action, h.config.Security))
	if errors.Is(err, rbacsql.ErrAdminSetupClosed) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		adminauth.LogSecurity(ctx, action, "failed")
		return h.adminSetupPage(r, "Administrator setup is temporarily unavailable.", http.StatusServiceUnavailable)
	}
	adminauth.LogSecurity(ctx, action, "succeeded")
	if h.host.UsesBuiltInAccess() && h.host.SeedStarterRoles != nil {
		if seededGen := h.host.SeedStarterRoles(context.WithoutCancel(ctx), h.config.TablePrefix); seededGen > generation {
			generation = seededGen
		}
	}
	h.host.PublishOwnerChange(context.WithoutCancel(ctx), h.config.TablePrefix, generation)
	r.Session().Invalidate()
	return web.Redirect(h.config.LoginURL).WithStatus(http.StatusSeeOther)
}

func auditAdminProvision(action string, settings adminauth.Settings) func(context.Context, int64) error {
	return func(ctx context.Context, accountID int64) error {
		if err := adminauth.RecordEmailPolicy(ctx, accountID, settings.EmailVerification, ""); err != nil {
			return err
		}
		return adminauth.Audit(ctx, accountID, action, "succeeded")
	}
}

func (p *Service) ProvisionCommands(prefix string) []laravel.Command {
	return []laravel.Command{
		adminauth.FirstAdminCommandWithHasher(prefix, func(ctx context.Context, email, digest string) error {
			return p.provisionCLIAdmin(ctx, prefix, email, digest)
		}, p.config.PasswordHasher),
		&adminOwnerCommand{panel: p, prefix: prefix},
	}
}

func (h *Handler) resolveSSOOnlyProvider(requested string) (method, bool) {
	if requested != "" {
		p, ok := h.config.Providers.lookup(requested)
		return p, ok && p.social == nil
	}
	for _, p := range h.config.Providers {
		if p.social == nil {
			return p, true
		}
	}
	return method{}, false
}

func (p *Service) provisionCLIAdmin(ctx context.Context, prefix, email, digest string) error {
	if p.config.SSOOnly() {
		return errors.New(
			"flint: password account provisioning is disabled in SignInSSOOnly mode; use FirstAdminSetupToken or OwnerSSO",
		)
	}
	const createAction, setupAction = "admin.create.cli", "admin.setup.cli"
	ctx = adminauth.WithOperation(ctx)
	tryAdditional := func() (bool, error) {
		created, err := rbacsql.ProvisionAdditionalAdmin(ctx, email, digest, auditAdminProvision(createAction, p.config.Security))
		if created && err == nil {
			adminauth.LogSecurity(ctx, createAction, "succeeded")
		}
		return created, err
	}
	if created, err := tryAdditional(); created || err != nil {
		return err
	}
	generation, err := rbacsql.ProvisionAdmin(ctx, p.host.UsesBuiltInAccess(), false,
		email, digest, auditAdminProvision(setupAction, p.config.Security))
	if errors.Is(err, rbacsql.ErrAdminSetupClosed) {
		// Web setup or another CLI command may have created the owner in between.
		if created, retryErr := tryAdditional(); created || retryErr != nil {
			return retryErr
		}
	}
	if err != nil {
		return err
	}
	adminauth.LogSecurity(ctx, setupAction, "succeeded")
	if p.host.UsesBuiltInAccess() && p.host.SeedStarterRoles != nil {
		if seededGen := p.host.SeedStarterRoles(context.WithoutCancel(ctx), prefix); seededGen > generation {
			generation = seededGen
		}
	}
	p.host.PublishOwnerChange(context.WithoutCancel(ctx), prefix, generation)
	return nil
}

type adminOwnerCommand struct {
	panel  *Service
	prefix string
}

func (*adminOwnerCommand) Name() string { return "flint:admin:owner" }
func (*adminOwnerCommand) Description() string {
	return "Grant the system superuser role to an existing Flint administrator."
}

func (*adminOwnerCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "EMAIL", Description: "The existing Flint administrator's email address", Required: true}}
}

func (cmd *adminOwnerCommand) Run(ctx context.Context, output *console.Console) error {
	email, valid := adminauth.NormalizeAdminEmail(output.Args[0])
	if !valid {
		return errors.New("enter a valid administrator email address")
	}
	const action = "admin.owner.grant"
	ctx = adminauth.WithOperation(panelstore.WithPrefix(ctx, cmd.prefix))
	generation, err := rbacsql.DesignateAdminOwner(ctx, cmd.panel.host.UsesBuiltInAccess(), email,
		func(ctx context.Context, id int64) error { return adminauth.Audit(ctx, id, action, "succeeded") })
	if err != nil {
		return err
	}
	adminauth.LogSecurity(ctx, action, "succeeded")
	if cmd.panel.host.UsesBuiltInAccess() && cmd.panel.host.SeedStarterRoles != nil {
		if seededGen := cmd.panel.host.SeedStarterRoles(context.WithoutCancel(ctx), cmd.prefix); seededGen > generation {
			generation = seededGen
		}
	}
	cmd.panel.host.PublishOwnerChange(context.WithoutCancel(ctx), cmd.prefix, generation)
	output.Line("Granted the Flint superuser role.")
	return nil
}
