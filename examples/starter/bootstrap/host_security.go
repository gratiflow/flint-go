package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"go.laravel.com/auth"
	"go.laravel.com/hash"
	"go.laravel.com/inertia"
	laravelmw "go.laravel.com/middleware"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/resource"
)

const (
	hostSecurityPath   = "/settings/security"
	hostSecurityPage   = "Flint/Settings/Security"
	hostSecurityNotice = "starter.host-security.notice"
	passwordSection    = "change-password"
	logoutOtherDevices = "logout_other_devices"
	changePassword     = "change_password"
	changeAndRevoke    = "change_password_and_revoke"
	revokeFailed       = "revoke_failed"
)

type hostSecurity struct {
	tokens bool
	// A host with a device directory can return display labels for this owner.
	// Session IDs and credentials must never be part of a label.
	activeDevices func(ctx context.Context, ownerID string) ([]string, error)
}

// A host can retain /api/tokens without installing the personal settings page.
// Check the final composition before offering revocation and its retry link.
func (s *hostSecurity) bindTokenSettings(enabled bool, modules []flint.Module) {
	s.tokens = enabled && slices.ContainsFunc(modules, func(m flint.Module) bool { return m.ID == "flint.api-tokens" })
}

func (s *hostSecurity) module() flint.Module {
	const id, parent = "starter.host-security", "flint.settings"
	const title = "Password and sessions"
	titles := map[string]string{"ru": "Пароль и сеансы"}
	page := flint.Route{
		Method: http.MethodGet, Path: hostSecurityPath, Page: hostSecurityPage,
		Authorize: hostSecurityAccess, Handler: s.show,
	}
	return flint.Module{
		ID: id, Requires: []string{parent},
		Settings: []flint.Setting{{
			ID: id, Group: flint.SettingSecurity, Title: title, Titles: titles, Order: 50,
			PanelPath: hostSecurityPath, SettingsPage: true, Authorize: hostSecurityAccess,
		}},
		Routes: []flint.Route{
			page.WithNavigation(flint.Navigation{ID: id, Parent: parent, Hidden: true, Title: title, Titles: titles}),
			{
				Method: http.MethodPost, Path: hostSecurityPath, Destination: id,
				Authorize: hostSecurityAccess, Handler: s.submit,
				Middleware: []web.Middleware{laravelmw.ThrottlePerMinute(15).WithBucket(id)},
			},
		},
	}
}

func hostSecurityAccess(r *web.Request) error {
	principal, ok := flint.PrincipalFrom(r)
	user := auth.User[models.User](r)
	if !ok || !r.HasSession() || user == nil || user.AuthPassword() == "" || principal.Namespace != "laravel" ||
		principal.Subject != user.AuthIdentifier() || flint.PanelMutationURL(r, hostSecurityPath) == "" {
		return resource.ErrForbidden
	}
	return nil
}

type hostSecurityForm struct {
	Action       string `json:"action"`
	Current      string `json:"current_password"` //nolint:tagliatelle // Laravel excludes this name from trimming and old input.
	Password     string `json:"password"`
	Confirmation string `json:"password_confirmation"` //nolint:tagliatelle // Laravel's rule.Confirmed wire name.
}

func (f *hostSecurityForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Action, rule.Required, rule.In(logoutOtherDevices, changePassword, changeAndRevoke)),
		rule.Field(&f.Current, rule.Required, hash.Password),
		rule.Field(&f.Password, rule.When(f.Action != logoutOtherDevices,
			rule.Required, rule.Password, hash.Password, rule.Confirmed, rule.Different(&f.Current))),
	)
}

func (s *hostSecurity) submit(r *web.Request) *web.Response {
	form, err := r.Validate[hostSecurityForm]()
	if err != nil || form.Action == changeAndRevoke && !s.tokens {
		return s.invalid(r, "invalid")
	}
	if form.Action == logoutOtherDevices {
		// Laravel verifies the current password and refreshes this session.
		err = auth.LogoutOtherDevices(r, form.Current)
	} else {
		err = auth.ConfirmPassword(r, form.Current)
	}
	if err != nil {
		if _, ok := errors.AsType[*web.InputError](err); ok {
			return s.invalid(r, "incorrect")
		}
		return web.Fail(err)
	}
	result := form.Action
	if form.Action != logoutOtherDevices {
		owner := auth.User[models.User](r)
		if err := auth.UpdatePassword(r, form.Password); err != nil {
			return web.Fail(err)
		}
		// Password storage has already succeeded. A failed revocation can be
		// retried separately from personal API token settings.
		if form.Action == changeAndRevoke {
			if _, err := auth.RevokeAllTokens(r, owner); err != nil {
				result = revokeFailed
			}
		}
	}
	r.Session().Flash(hostSecurityNotice, result)
	return web.Redirect(flint.PanelURL(r, hostSecurityPath)).WithStatus(http.StatusSeeOther)
}

func (s *hostSecurity) invalid(r *web.Request, result string) *web.Response {
	if r.ExpectsJSON() && r.Header.Get("X-Inertia") == "" {
		return web.Abort(http.StatusUnprocessableEntity)
	}
	return s.render(r, result).WithStatus(http.StatusUnprocessableEntity)
}

func (s *hostSecurity) show(r *web.Request) *web.Response {
	result, _ := r.Session().Value[string](hostSecurityNotice)
	return s.render(r, result)
}

func (s *hostSecurity) render(r *web.Request, result string) *web.Response {
	url := flint.PanelMutationURL(r, hostSecurityPath)
	view := s.view(r, auth.ID(r), url, result, flint.ActionLocale(r))
	props := inertia.Props{
		// The panel reloads only its language catalog when switching locale.
		"accountSecurity": inertia.Always(view),
		"back":            flint.PanelBack(r).URL,
		"backLabel":       "Back to settings",
	}
	// A partial locale reload replaces the labels. Keep the result with
	// this visit, so a separate tab or a new GET starts with a clean form.
	if view.Message != "" {
		props["accountSecurityMessages"] = s.messages(result)
	}
	if result == revokeFailed {
		props["accountSecurityCompleted"] = passwordSection
	}
	return inertia.Render(hostSecurityPage, props).WithHeader("Cache-Control", "private, no-store")
}
