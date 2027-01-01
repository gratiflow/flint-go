package adminauth

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	confirmationPath         = "/settings/confirm"
	confirmationNotice       = "flint.confirmation.notice"
	confirmationTitle        = "Confirm your identity"
	confirmationPrompt       = "Confirm your identity in Settings, then submit the action again."
	confirmationSuccess      = "Identity confirmed. Return to the action and submit it again."
	confirmationInvalid      = "Check your details and try again."
	confirmationSendCode     = "send_reauth"
	confirmationPasswordAuto = "current-password"
)

func confirmationModule(within time.Duration, form web.Handler) panelweb.Module {
	const id = "flint.settings.confirmation"
	titles := map[string]string{"ru": Text("ru", confirmationTitle)}
	return panelweb.Module{
		ID: id, Requires: []string{panelweb.SettingsID}, Pages: []string{AccountSecurityPage},
		Validate: func() error {
			if within <= 0 {
				return errors.New("flint: recent confirmation requires a positive duration")
			}
			return nil
		},
		Settings: []panelweb.Setting{{
			ID: id, Group: panelweb.SettingSecurity, Title: confirmationTitle, Titles: titles,
			PanelPath: confirmationPath, Order: 56, SettingsPage: true, Authorize: authorizeConfirmation,
		}},
		Routes: []panelweb.Route{
			(panelweb.Route{
				Method: http.MethodGet, Path: confirmationPath, Page: AccountSecurityPage,
				Authorize: authorizeConfirmation, Handler: form,
			}).WithNavigation(panelweb.Navigation{
				ID: id, Parent: panelweb.SettingsID, Hidden: true, Title: confirmationTitle, Titles: titles,
			}),
			{
				Method: http.MethodPost, Path: confirmationPath, Destination: id,
				Authorize: authorizeConfirmation, Handler: form,
				Middleware: []web.Middleware{middleware.ThrottlePerMinute(8).WithBucket(id)},
			},
		},
	}
}

func confirmationURL(r *web.Request) string {
	return panelweb.URL(panelweb.BasePath(r.Context()), confirmationPath)
}

func confirmationRequired(r *web.Request) *web.Response {
	if r.Header.Get("X-Inertia") == "true" || !r.ExpectsJSON() && r.Prefers("text/plain", "text/html") == "text/html" {
		return Redirect(confirmationURL(r))
	}
	t := NewTranslator(r.Context(), panelweb.NoticeLocale(r))
	return panelweb.CodedResponseError(r, http.StatusLocked, "confirmation_required", t(confirmationPrompt))
}

// GET and POST share the same personal setting. Only this endpoint reads a
// credential. Redirects always return here, never to an arbitrary Referer.
func (p confirmationPolicy) form(r *web.Request) *web.Response {
	var account adminauth.Account
	var sso bool
	if p.config.Enabled {
		var err error
		account, err = realtimeSessionAccount(r.Context(), r.Session())
		if err != nil {
			return web.Abort(adminAdmissionStatus(err))
		}
		sso, err = adminauth.UseSSOConfirmation(r.Context(), account.ID, p.config.SSOOnly())
		if err != nil {
			return web.Abort(http.StatusServiceUnavailable)
		}
	}
	if r.Method != http.MethodPost {
		message, _ := r.Session().Value[string](confirmationNotice)
		return p.render(r, account, sso, message, http.StatusOK)
	}
	if r.Header.Get("X-Inertia") != "" {
		return web.Abort(http.StatusBadRequest)
	}

	form, err := bindSecurityForm(r)
	if err != nil {
		return p.render(r, account, sso, confirmationInvalid, http.StatusUnprocessableEntity)
	}
	message := confirmationSuccess
	switch {
	case form.Action == confirmationSendCode && p.config.Enabled && !sso && p.config.Security.EmailFactor:
		err = adminauth.BeginReauth(r.Context(), p.config.Security, account, form.Current)
		message = "Code requested. Check your email."
	case form.Action != factorConfirmAction:
		return web.Abort(http.StatusBadRequest)
	case p.config.Enabled:
		err = p.confirm(r, account, sso, form)
	default:
		err = auth.ConfirmPassword(r, form.Current)
	}
	if err != nil {
		switch {
		case errors.Is(err, adminauth.ErrSendLimited):
			return p.render(r, account, sso, "Wait before requesting another code.", http.StatusTooManyRequests)
		case adminauth.IsDenied(err), errors.Is(err, auth.ErrUnauthenticated):
			return p.render(r, account, sso, confirmationInvalid, http.StatusUnprocessableEntity)
		default:
			if _, invalid := errors.AsType[*web.InputError](err); invalid {
				return p.render(r, account, sso, confirmationInvalid, http.StatusUnprocessableEntity)
			}
			return web.Abort(http.StatusServiceUnavailable)
		}
	}
	if r.ExpectsJSON() {
		return web.NoContent()
	}
	r.Session().Flash(confirmationNotice, message)
	return Redirect(confirmationURL(r))
}

func (p confirmationPolicy) render(
	r *web.Request, account adminauth.Account, sso bool, message string, status int,
) *web.Response {
	t := NewTranslator(r.Context(), panelweb.NoticeLocale(r))
	if r.ExpectsJSON() && r.Header.Get("X-Inertia") == "" && status >= http.StatusBadRequest {
		return panelweb.ResponseError(r, status, t(message))
	}
	view := accountSecurityView{
		Action: confirmationURL(r), Message: t(message), Sections: []securitySection{},
	}
	section := securitySection{
		ID: "confirm-identity", Title: t(confirmationTitle),
		Buttons: []securityButton{{Action: factorConfirmAction, Label: t("Confirm")}},
	}
	if sso {
		p.ssoControls(r, &view, &section, t)
	} else if err := p.passwordControls(r, account.ID, &view, &section, t); err != nil {
		return web.Abort(http.StatusServiceUnavailable)
	}
	view.Sections = append(view.Sections, section)
	items, _ := panelweb.RequestSettings(r)
	props := inertia.Props{
		"accountSecurity": inertia.Always(struct {
			accountSecurityView
			Title             string `json:"title"`
			ActiveSettingsURL string `json:"activeSettingsUrl"`
		}{view, section.Title, view.Action}),
		panelweb.SettingsItemsProp: items,
	}
	if message != "" {
		props["accountSecurityMessages"] = SecurityMessages(r.Context(), func(t Translator) string { return t(message) })
	}
	return inertia.Render(AccountSecurityPage, props).WithStatus(status)
}

func (p confirmationPolicy) ssoControls(r *web.Request, view *accountSecurityView, section *securitySection, t Translator) {
	proof := adminauth.SessionSSO(r)
	if p.freshSSO(r, proof) {
		return
	}
	section.Buttons = nil
	provider, ok := p.config.Providers.lookup(proof.Provider)
	if !ok || proof.Social || provider.social != nil {
		section.Text = []string{t("Request could not be completed")}
		return
	}
	// The ordinary SSO attempt may return only to this GET setting. Neither
	// the protected URL nor any of its input is included in the attempt.
	allowed := []ReturnRoute{{Method: http.MethodGet, Path: confirmationPath, Page: AccountSecurityPage}}
	selected := ssoHandler{Handler: p.Handler(nil, allowed, nil, false), provider: provider}
	attempt := confirmationAttempt(r, selected.Handler, view.Action)
	view.LockedMessage, view.LoginLabel = t("Continue with SSO"), t("Re-authenticate with SSO")
	view.LoginURL = selected.ssoFormURL(attempt.ID, "", true)
}

// Changing language should not evict login attempts belonging to other tabs.
func confirmationAttempt(r *web.Request, h *Handler, target string) loginAttempt {
	if r.Header.Get("X-Inertia-Partial-Component") == AccountSecurityPage {
		saved, _ := r.Session().Value[[]loginAttempt](loginAttemptsKey)
		for _, candidate := range slices.Backward(saved) {
			if candidate.Target != target {
				continue
			}
			if attempt := h.loadAttempt(r, candidate.ID); attempt.ID != "" {
				return attempt
			}
		}
	}
	return h.newAttempt(r, target)
}

func (p confirmationPolicy) passwordControls(
	r *web.Request, id int64, view *accountSecurityView, section *securitySection, t Translator,
) error {
	password := securityInput{
		Name: CurrentPasswordField, Label: t("Current password"), Type: accountPasswordField, Autocomplete: confirmationPasswordAuto,
	}
	section.Inputs = []securityInput{password}
	if !p.config.Enabled {
		return nil
	}
	factor, err := adminauth.FactorControls(r.Context(), p.config.Security, id)
	if err != nil {
		return err
	}
	if factor.Locked {
		section.Text, section.Buttons, section.Inputs = []string{t(factor.Status)}, nil, nil
	}
	if factor.CodeLabel != "" {
		section.Inputs = append(section.Inputs, securityInput{
			Name: securityCodeField, Label: t(factor.CodeLabel), Type: accountPasswordField,
			Autocomplete: securityOTPAutocomplete, Max: 32,
		})
	}
	if factor.SendCode {
		view.Sections = append(view.Sections, securitySection{
			ID: "confirm-email-code", Title: t("Verify with your current email"), Inputs: []securityInput{password},
			Buttons: []securityButton{{Action: confirmationSendCode, Label: t("Send a verification code to the current address")}},
		})
	}
	return nil
}
