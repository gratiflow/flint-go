package hosttwofactor

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const (
	actionCancel           = "cancel"
	localSignInRequiredMsg = "Set a local account password before managing two-factor authentication here."
	requiredDisableMsg     = "Two-factor authentication is required for this panel and cannot be disabled."
)

type handler[U auth.TwoFactorAuthenticatable] struct {
	cfg Config
	rt  HostRuntime
}

type settingsForm struct {
	Action  string `json:"action"`
	Current string `json:"current"`
}

type setupForm struct {
	Action string `json:"action"`
	Code   string `json:"code"`
}

type securityInput struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	Hint         string `json:"hint,omitempty"`
	Type         string `json:"type,omitempty"`
	Autocomplete string `json:"autocomplete,omitempty"`
	InputMode    string `json:"inputMode,omitempty"`
	Min          int    `json:"min,omitzero"`
	Max          int    `json:"max,omitzero"`
}

type securityButton struct {
	Action    string `json:"action"`
	Label     string `json:"label"`
	Secondary bool   `json:"secondary,omitempty"`
}

type securityLink struct {
	URL       string `json:"url"`
	Label     string `json:"label"`
	Secondary bool   `json:"secondary,omitempty"`
}

type securitySection struct {
	ID      string           `json:"id"`
	Title   string           `json:"title"`
	Text    []string         `json:"text,omitempty"`
	Links   []securityLink   `json:"links,omitempty"`
	Inputs  []securityInput  `json:"inputs,omitempty"`
	Buttons []securityButton `json:"buttons,omitempty"`
}

type accountSecurityView struct {
	Action            string            `json:"action"`
	Title             string            `json:"title,omitempty"`
	ActiveSettingsURL string            `json:"activeSettingsUrl,omitempty"`
	Message           string            `json:"message,omitempty"`
	Sections          []securitySection `json:"sections"`
}

func authorizePersonal(r *web.Request) error {
	if !accesscheck.AllowsMutation(r.Context()) {
		return resource.ErrForbidden
	}
	return nil
}

func guardUser[U auth.TwoFactorAuthenticatable](ctx context.Context) (user *U, ok bool) {
	defer func() {
		if recover() != nil {
			user, ok = nil, false
		}
	}()
	return auth.User[U](ctx), true
}

func pendingSetup(r *web.Request) (setup *auth.TwoFactorSetup, err error) {
	defer func() {
		if recover() != nil {
			setup, err = nil, auth.ErrUnauthenticated
		}
	}()
	return auth.PendingTwoFactorSetup(r)
}

func (h *handler[U]) currentUser(r *web.Request) (*U, error) {
	user, ok := guardUser[U](r.Context())
	if !ok {
		return nil, errors.New("flint: TwoFactor requires auth.Session for the matching user type")
	}
	if user == nil {
		return nil, auth.ErrUnauthenticated
	}
	return user, nil
}

func (h *handler[U]) basePath(r *web.Request) string {
	return panelweb.BasePath(r.Context())
}

func (h *handler[U]) settingsURL(r *web.Request) string {
	return panelweb.URL(h.basePath(r), SettingsPath)
}

func (h *handler[U]) setupURL(r *web.Request) string {
	return panelweb.URL(h.basePath(r), SetupPath)
}

func (h *handler[U]) tablePrefix() string {
	if h.rt.TablePrefix != nil {
		if p := h.rt.TablePrefix(); p != "" {
			return p
		}
	}
	return panelstore.DefaultPrefix
}

func (h *handler[U]) viteTags(ctx context.Context) template.HTML {
	if h.rt.ViteTags == nil {
		return ""
	}
	tags, err := h.rt.ViteTags(ctx)
	if err != nil {
		return ""
	}
	return tags
}

func (h *handler[U]) show(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return web.Abort(http.StatusForbidden)
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Abort(http.StatusUnauthorized)
		}
		return web.Fail(err)
	}
	return h.renderSettings(r, user, "", http.StatusOK)
}

func (h *handler[U]) renderSettings(r *web.Request, user *U, message string, status int) *web.Response {
	lang := panelweb.NoticeLocale(r)
	t := func(text string) string { return modadminauth.Text(lang, text) }
	if r.ExpectsJSON() && r.Header.Get("X-Inertia") == "" {
		if status >= http.StatusBadRequest {
			return panelweb.ResponseError(r, status, t(message))
		}
		return web.JSON(map[string]any{"enabled": (*user).TwoFactorCredentials() != nil}).WithStatus(status)
	}
	settingsURL := h.settingsURL(r)
	setupURL := h.setupURL(r)
	creds := (*user).TwoFactorCredentials()
	var pending *auth.TwoFactorSetup
	if creds == nil {
		pending, _ = pendingSetup(r)
	}
	hasPassword := (*user).AuthPassword() != ""

	view := accountSecurityView{
		Action:            settingsURL,
		Title:             settingsTitle,
		ActiveSettingsURL: settingsURL,
		Message:           t(message),
		Sections:          []securitySection{},
	}

	currentPassword := securityInput{
		Name:         "current",
		Label:        t("Current password"),
		Type:         "password",
		Autocomplete: "current-password",
	}

	switch {
	case creds != nil:
		remaining := len(creds.RecoveryCodes())
		statusLines := []string{
			t("Two-factor authentication is enabled."),
		}
		if enabledAt := creds.EnabledAt(); !enabledAt.IsZero() {
			statusLines = append(statusLines, fmt.Sprintf(t("Enabled on %s."), enabledAt.UTC().Format("2006-01-02")))
		}
		statusLines = append(statusLines, fmt.Sprintf(t("Unused recovery codes remaining: %d."), remaining))

		recoverySection := securitySection{
			ID:    "host-two-factor-recovery-heading",
			Title: t("Recovery codes"),
			Text:  statusLines,
		}
		if hasPassword {
			recoverySection.Inputs = []securityInput{currentPassword}
			recoverySection.Buttons = []securityButton{
				{Action: "view_codes", Label: t("View recovery codes")},
				{Action: "regenerate_codes", Label: t("Regenerate recovery codes"), Secondary: true},
			}
		} else {
			recoverySection.Text = append(recoverySection.Text, t(localSignInRequiredMsg))
		}
		view.Sections = append(view.Sections, recoverySection)

		disableSection := securitySection{
			ID:    "host-two-factor-disable-heading",
			Title: t("Disable two-factor authentication"),
		}
		switch {
		case h.cfg.Required:
			disableSection.Text = []string{t(requiredDisableMsg)}
		case !hasPassword:
			disableSection.Text = []string{t(localSignInRequiredMsg)}
		default:
			disableSection.Inputs = []securityInput{currentPassword}
			disableSection.Buttons = []securityButton{
				{Action: "disable", Label: t("Disable two-factor authentication"), Secondary: true},
			}
		}
		view.Sections = append(view.Sections, disableSection)

	case pending != nil:
		paragraphs := []string{t("Finish setting up your authenticator app to enable two-factor authentication.")}
		if h.cfg.Required {
			paragraphs = append(paragraphs, t("Two-factor authentication is required for this panel."))
		}
		view.Sections = append(view.Sections, securitySection{
			ID:    "host-two-factor-pending-heading",
			Title: t("Set up two-factor authentication"),
			Text:  paragraphs,
			Links: []securityLink{{URL: setupURL, Label: t("Continue setup")}},
			Buttons: []securityButton{
				{Action: actionCancel, Label: t("Cancel setup"), Secondary: true},
			},
		})

	default:
		paragraphs := []string{t("Two-factor authentication is not enabled.")}
		if h.cfg.Required {
			paragraphs = append(paragraphs, t("Two-factor authentication is required for this panel."))
		}
		sec := securitySection{
			ID:    "host-two-factor-status-heading",
			Title: t(settingsTitle),
			Text:  paragraphs,
		}
		if hasPassword {
			sec.Inputs = []securityInput{currentPassword}
			sec.Buttons = []securityButton{
				{Action: "enable", Label: t("Enable two-factor authentication")},
			}
		} else {
			sec.Text = append(sec.Text, t(localSignInRequiredMsg))
		}
		view.Sections = append(view.Sections, sec)
	}

	items, _ := panelweb.RequestSettings(r)
	return inertia.Render(modadminauth.AccountSecurityPage, inertia.Props{
		"accountSecurity":          view,
		panelweb.SettingsItemsProp: items,
	}).WithStatus(status)
}

func (h *handler[U]) submit(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return web.Abort(http.StatusForbidden)
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Abort(http.StatusUnauthorized)
		}
		return web.Fail(err)
	}
	var form settingsForm
	if err := r.BindInto(&form); err != nil {
		return h.renderSettings(r, user, "Check your details and try again.", http.StatusUnprocessableEntity)
	}
	creds := (*user).TwoFactorCredentials()

	switch form.Action {
	case actionCancel:
		return h.handleCancel(r, user, creds)
	case "enable":
		return h.handleEnable(r, user, creds, form.Current)
	case "view_codes":
		return h.handleViewCodes(r, user, creds, form.Current)
	case "regenerate_codes":
		return h.handleRegenerateCodes(r, user, creds, form.Current)
	case "disable":
		return h.handleDisable(r, user, creds, form.Current)
	default:
		return h.renderSettings(r, user, "Check your details and try again.", http.StatusUnprocessableEntity)
	}
}

func (h *handler[U]) handleCancel(r *web.Request, user *U, creds *auth.TwoFactorCredentials) *web.Response {
	if creds != nil {
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}
	if err := auth.DisableTwoFactor(r); err != nil {
		status, msg, hdrs := twoFactorErrorMessage(r, err)
		return copyHeaders(h.renderSettings(r, user, msg, status), hdrs)
	}
	return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
}

func (h *handler[U]) handleEnable(
	r *web.Request, user *U, creds *auth.TwoFactorCredentials, password string,
) *web.Response {
	if creds != nil {
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}
	if res := h.confirmPassword(r, user, password); res != nil {
		return res
	}
	if err := auth.EnableTwoFactor(r); err != nil {
		status, msg, hdrs := twoFactorErrorMessage(r, err)
		return copyHeaders(h.renderSettings(r, user, msg, status), hdrs)
	}
	return web.Redirect(h.setupURL(r)).WithStatus(http.StatusSeeOther)
}

func (h *handler[U]) handleViewCodes(
	r *web.Request, user *U, creds *auth.TwoFactorCredentials, password string,
) *web.Response {
	if r.Header.Get("X-Inertia") != "" {
		return web.Abort(http.StatusBadRequest)
	}
	if creds == nil {
		return h.renderSettings(r, user, "Two-factor authentication is not enabled.", http.StatusUnprocessableEntity)
	}
	if res := h.confirmPassword(r, user, password); res != nil {
		return res
	}
	return h.renderRecoveryCodes(r, creds.RecoveryCodes(), h.settingsURL(r), "Back to settings")
}

func (h *handler[U]) handleRegenerateCodes(
	r *web.Request, user *U, creds *auth.TwoFactorCredentials, password string,
) *web.Response {
	if r.Header.Get("X-Inertia") != "" {
		return web.Abort(http.StatusBadRequest)
	}
	if creds == nil {
		return h.renderSettings(r, user, "Two-factor authentication is not enabled.", http.StatusUnprocessableEntity)
	}
	if res := h.confirmPassword(r, user, password); res != nil {
		return res
	}
	if err := auth.RegenerateRecoveryCodes(r); err != nil {
		status, msg, hdrs := twoFactorErrorMessage(r, err)
		return copyHeaders(h.renderSettings(r, user, msg, status), hdrs)
	}
	fresh, _ := guardUser[U](r.Context())
	var codes []string
	if fresh != nil && (*fresh).TwoFactorCredentials() != nil {
		codes = (*fresh).TwoFactorCredentials().RecoveryCodes()
	}
	return h.renderRecoveryCodes(r, codes, h.settingsURL(r), "Back to settings")
}

func (h *handler[U]) handleDisable(
	r *web.Request, user *U, creds *auth.TwoFactorCredentials, password string,
) *web.Response {
	if h.cfg.Required {
		return h.renderSettings(r, user, requiredDisableMsg, http.StatusForbidden)
	}
	if creds == nil {
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}
	if res := h.confirmPassword(r, user, password); res != nil {
		return res
	}
	if err := auth.DisableTwoFactor(r); err != nil {
		status, msg, hdrs := twoFactorErrorMessage(r, err)
		return copyHeaders(h.renderSettings(r, user, msg, status), hdrs)
	}
	return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
}

func (h *handler[U]) confirmPassword(r *web.Request, user *U, password string) *web.Response {
	if (*user).AuthPassword() == "" {
		return h.renderSettings(r, user, localSignInRequiredMsg, http.StatusUnprocessableEntity)
	}
	if err := auth.ConfirmPassword(r, password); err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Abort(http.StatusUnauthorized)
		}
		status, msg, hdrs := twoFactorErrorMessage(r, err)
		return copyHeaders(h.renderSettings(r, user, msg, status), hdrs)
	}
	return nil
}

func (h *handler[U]) showSetup(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return web.Abort(http.StatusForbidden)
	}
	if r.Header.Get("X-Inertia") != "" {
		return inertia.Location(r.URL.RequestURI()).
			WithHeader("Vary", "X-Inertia").
			WithHeader("Cache-Control", "private, no-store")
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Abort(http.StatusUnauthorized)
		}
		return web.Fail(err)
	}
	if (*user).TwoFactorCredentials() != nil {
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}
	pending, err := pendingSetup(r)
	if err != nil {
		return web.Fail(err)
	}
	if pending == nil {
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}
	return h.renderSetupDocument(r, pending, "", http.StatusOK)
}

func (h *handler[U]) submitSetup(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return web.Abort(http.StatusForbidden)
	}
	if r.Header.Get("X-Inertia") != "" {
		return web.Abort(http.StatusBadRequest)
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Abort(http.StatusUnauthorized)
		}
		return web.Fail(err)
	}
	if (*user).TwoFactorCredentials() != nil {
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}
	var form setupForm
	if err := r.BindInto(&form); err != nil {
		pending, _ := pendingSetup(r)
		if pending == nil {
			return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
		}
		return h.renderSetupDocument(r, pending, "Check the verification code and try again.", http.StatusUnprocessableEntity)
	}
	if form.Action == actionCancel {
		if err := auth.DisableTwoFactor(r); err != nil {
			return web.Fail(err)
		}
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}

	pending, err := pendingSetup(r)
	if err != nil {
		return web.Fail(err)
	}
	if pending == nil {
		return web.Redirect(h.settingsURL(r)).WithStatus(http.StatusSeeOther)
	}
	if err := auth.ConfirmTwoFactor(r, strings.TrimSpace(form.Code)); err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Abort(http.StatusUnauthorized)
		}
		status, msg, hdrs := twoFactorErrorMessage(r, err)
		return copyHeaders(h.renderSetupDocument(r, pending, msg, status), hdrs)
	}

	fresh, _ := guardUser[U](r.Context())
	var codes []string
	if fresh != nil && (*fresh).TwoFactorCredentials() != nil {
		codes = (*fresh).TwoFactorCredentials().RecoveryCodes()
	}
	continueURL := h.settingsURL(r)
	if h.cfg.Required {
		continueURL = panelweb.URL(h.basePath(r), "/")
	}
	return h.renderRecoveryCodes(r, codes, continueURL, "Continue")
}

func (h *handler[U]) renderSetupDocument(
	r *web.Request, pending *auth.TwoFactorSetup, message string, status int,
) *web.Response {
	setupURL := h.setupURL(r)
	return modadminauth.RenderGuestSecurityDocument(r, modadminauth.GuestDocumentOptions{
		Title:           "Set up two-factor authentication",
		Message:         message,
		QR:              modadminauth.RenderTOTPQR(pending.OTPAuthURL()),
		Key:             pending.Secret(),
		PrivateReferrer: true,
		Status:          status,
		BasePath:        h.basePath(r),
		TablePrefix:     h.tablePrefix(),
		HasAppearance:   h.rt.HasAppearance,
		Locales:         h.rt.Locales,
		Language:        panelweb.NoticeLocale(r),
		ViteTags:        h.viteTags(r.Context()),
		Forms: []modadminauth.GuestDocumentForm{
			{
				Action:    setupURL,
				Submit:    "Confirm",
				Operation: "confirm",
				Fields: []modadminauth.GuestDocumentField{{
					Name:  "code",
					Label: "Verification code",
					Auto:  "one-time-code",
					Max:   32,
				}},
			},
			{
				Action:    setupURL,
				Submit:    "Cancel setup",
				Operation: actionCancel,
				Variant:   "secondary",
			},
		},
		Links: []modadminauth.GuestDocumentLink{{
			URL:   h.settingsURL(r),
			Label: "Back to settings",
		}},
	})
}

func (h *handler[U]) renderRecoveryCodes(
	r *web.Request, codes []string, continueURL, continueLabel string,
) *web.Response {
	opts := modadminauth.GuestDocumentOptions{
		Title:           "Save your recovery codes",
		Codes:           codes,
		PrivateReferrer: true,
		Status:          http.StatusOK,
		BasePath:        h.basePath(r),
		TablePrefix:     h.tablePrefix(),
		HasAppearance:   h.rt.HasAppearance,
		Locales:         h.rt.Locales,
		Language:        panelweb.NoticeLocale(r),
		ViteTags:        h.viteTags(r.Context()),
		Links: []modadminauth.GuestDocumentLink{{
			URL:    continueURL,
			Label:  continueLabel,
			Button: true,
		}},
	}
	if len(codes) == 0 {
		opts.Info = "No unused recovery codes remain. Regenerate codes to create a new set."
	}
	return modadminauth.RenderGuestSecurityDocument(r, opts)
}

func (h *handler[U]) enforceRequired(r *web.Request, routePath string, isAPIOrFile bool) *web.Response {
	if !h.cfg.Required {
		return nil
	}
	if routePath == SettingsPath || routePath == SetupPath {
		return nil
	}
	user, ok := guardUser[U](r.Context())
	if !ok || user == nil {
		return panelweb.PanelRejection(r, http.StatusForbidden, "Two-factor authentication is required.")
	}
	if auth.HasTwoFactor(user) {
		return nil
	}
	if r.Method == http.MethodGet && !r.ExpectsJSON() && !isAPIOrFile {
		target := h.settingsURL(r)
		if pending, err := pendingSetup(r); err == nil && pending != nil {
			target = h.setupURL(r)
		}
		if r.Header.Get("X-Inertia") != "" {
			return inertia.Location(target).WithHeader("Vary", "X-Inertia")
		}
		return web.Redirect(target).WithStatus(http.StatusSeeOther)
	}
	return panelweb.PanelRejection(r, http.StatusForbidden, "Two-factor authentication is required.")
}

func twoFactorErrorMessage(r *web.Request, err error) (int, string, http.Header) {
	if webErr, ok := errors.AsType[*web.Error](err); ok {
		msg := strings.TrimSpace(webErr.Message)
		if msg == "" {
			msg = "Check your details and try again."
		}
		return webErr.Status, msg, webErr.Header
	}
	if inputErr, ok := errors.AsType[*web.InputError](err); ok {
		for _, field := range inputErr.Fields {
			if len(field.Messages) > 0 && strings.TrimSpace(field.Messages[0]) != "" {
				return http.StatusUnprocessableEntity, field.Messages[0], nil
			}
		}
		return http.StatusUnprocessableEntity, "Check your details and try again.", nil
	}
	r.Report(err)
	return http.StatusServiceUnavailable, "The security service is temporarily unavailable.", nil
}

func copyHeaders(res *web.Response, headers http.Header) *web.Response {
	for key, values := range headers {
		for _, v := range values {
			res.Header.Add(key, v)
		}
	}
	return res
}
