package adminauth

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/appearance"
	"github.com/gratiflow/flint-go/internal/modules/profile"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
)

func ProfileModule(cfg Config) panelweb.Module {
	options := profile.Options{
		Identity: independentProfile, LogoutURL: panelweb.URL(cfg.BasePath, panelweb.AdminLogoutPath),
		Editor: cfg.Profile,
	}
	var logoutProvider func(*web.Request) bool
	switch cfg.LogoutMode {
	case LogoutLocal:
		// The panel signs out locally even when the session uses SSO.
	case LogoutChoice:
		options.LogoutChoice = cfg.Providers.supportsProviderLogout
	case LogoutProvider:
		logoutProvider = cfg.Providers.supportsProviderLogout
	}
	if cfg.Profile == nil {
		options.UpdateName = updateIndependentProfile
		return profile.NewIndependent(options, nil, logoutProvider)
	}
	return profile.NewIndependent(options, func(r *web.Request) (adminauth.Account, error) {
		account, err := profileAccount(r)
		if err != nil {
			return adminauth.Account{}, err
		}
		version, ok := r.Session().Value[int64](adminVersionKey)
		if !ok || account.SecurityVersion != version {
			return adminauth.Account{}, adminauth.ErrInvalid
		}
		return account, nil
	}, logoutProvider)
}

func (providers Providers) supportsProviderLogout(r *web.Request) bool {
	if !r.HasSession() {
		return false
	}
	binding, ok := r.Session().Value[ssoSession](ssoSessionKey)
	if !ok {
		return false
	}
	method, exists := providers.lookup(binding.Provider)
	if !exists || method.social != nil {
		return false
	}
	logoutAdapter, ok := method.Adapter.(SSOWithLogout)
	return ok && logoutAdapter.SupportsProviderLogout()
}

type profileDecision interface {
	IsSuperuser() bool
	ProfileRoles() []rbac.RoleAssignment
}

func independentProfile(r *web.Request) (profile.Identity, error) {
	account, err := profileAccount(r)
	if err != nil {
		return profile.Identity{}, err
	}
	identity := profile.Identity{Name: account.DisplayName, Email: account.Email}
	if identity.Name == "" {
		identity.Name = account.Email
	}
	if decision, ok := accesscheck.From(r.Context()).(profileDecision); ok {
		if decision.IsSuperuser() {
			identity.Role = NewTranslator(r.Context(), panelweb.NoticeLocale(r))("Owner")
		}
		for _, role := range decision.ProfileRoles() {
			entry := profile.Role{Name: role.Name}
			if !role.Scope.Global() {
				entry.Scope = role.Scope.Kind + " / " + role.Scope.ID
			}
			identity.Roles = append(identity.Roles, entry)
		}
	}
	return identity, nil
}

func profileAccount(r *web.Request) (adminauth.Account, error) {
	userID, _ := r.Session().Value[string](session.UserIDKey)
	id, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		return adminauth.Account{}, err
	}
	return adminauth.Find(r.Context(), id)
}

func updateIndependentProfile(r *web.Request) *web.Response {
	var form struct {
		Name string `json:"name"`
	}
	if err := r.BindInto(&form); err != nil {
		return web.Fail(err)
	}
	name := strings.TrimSpace(form.Name)
	if !appearance.ValidDisplayName(name) {
		return web.Abort(http.StatusUnprocessableEntity)
	}
	account, err := profileAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	version, _ := r.Session().Value[int64](adminVersionKey)
	if account.SecurityVersion != version {
		return web.Abort(http.StatusForbidden)
	}
	target := panelweb.URL(panelweb.BasePath(r.Context()), panelweb.ProfilePath)
	if name == account.DisplayName {
		return Redirect(target)
	}
	if err := adminauth.UpdateDisplayName(r.Context(), account, name); errors.Is(err, adminauth.ErrInvalid) {
		return web.Abort(http.StatusConflict)
	} else if err != nil {
		return web.Fail(err)
	}
	panelweb.FlashNotice(r, panelweb.Notice(r, "success", panelweb.DisplayNameUpdated))
	return Redirect(target)
}
