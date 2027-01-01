package adminauth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	factorSetupAction   = "setup"
	factorConfirmAction = "confirm"
	pendingKey          = "flint.admin.pending"
	changeKey           = "flint.admin.factor_change"
	resetTokenKey       = "flint.admin.reset_token"
	factorEnrollMode    = "enroll"
	factorLoginMode     = "login"
	viewContinue        = "Continue"
	viewManualCodeURL   = "ManualCodeURL"
	AccountSecurityPage = "Flint/Settings/Security"
	AccountSectionName  = "account"
	securitySectionName = "security"
)

type pendingFactor struct {
	Remember                               bool
	Change                                 bool
	Social                                 *ssoSession
	ReturnAttempt                          loginAttempt
	Account                                adminauth.Account
	ID, Mode, Kind, Secret, RecoveryDigest string
	Expires                                int64
}

type securityForm struct {
	Action   string `json:"action"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Confirm  string `json:"confirm"`
	Current  string `json:"current"`
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Token    string `json:"token"`
}

func (h *ReturnValidator) authPath(path string) string { return h.url("/auth/" + path) }

func Redirect(target string) *web.Response {
	return web.Redirect(target).WithStatus(http.StatusSeeOther)
}

func authFailure(r *web.Request, err error) *web.Response {
	status, message := http.StatusUnprocessableEntity, "Check your details and start again."
	if errors.Is(err, adminauth.ErrSendLimited) {
		status, message = http.StatusTooManyRequests, "Wait before requesting another code."
	} else if !adminauth.IsDenied(err) {
		r.Report(errors.New("flint admin security operation failed"))
		status, message = http.StatusServiceUnavailable, "The security service is temporarily unavailable."
	}
	return authPage(r, "Request could not be completed", map[string]any{viewMessage: message}, status)
}

func authPage(r *web.Request, title string, props map[string]any, status int) *web.Response {
	props["Title"] = title
	return guestAuthPage(r, guestSecurity, props, title, status, false)
}

func (h *Handler) registerAdminSecurity(group *routing.Router) {
	if !h.config.SSOOnly() {
		if h.config.Security.MFAOn() || h.config.Security.RecoveryToken != "" {
			h.securityRoute(group, "factor", h.factorPage, h.factorSubmit)
		}
		if h.config.Security.Mail != nil {
			h.securityRoute(group, "forgot", h.forgotPage, h.forgotSubmit)
			h.securityRoute(group, "reset", h.resetPage, h.resetSubmit)
		}
		if h.config.Security.RecoveryToken != "" {
			h.securityRoute(group, "recover", h.recoveryPage, h.recoverySubmit)
		}
	}
	if h.config.Security.VerificationEnabled() {
		h.securityRoute(group, "verify-email", h.verifyEmailPage, h.verifyEmailSubmit)
	}
	h.securityRoute(group, "account", h.accountPage, h.accountSubmit)
}

func (h *Handler) securityRoute(group *routing.Router, path string, get, post func(*web.Request) *web.Response) {
	group.Get("/auth/"+path, get).Name("flint.admin.auth." + path)
	group.Post("/auth/"+path, post).Middleware(h.authThrottle(path)).
		Name("flint.admin.auth." + path + ".submit")
}

func startPending(r *web.Request, a adminauth.Account, mode string) (pendingFactor, error) {
	id, err := adminauth.BeginFactor(r.Context(), a)
	if err != nil {
		return pendingFactor{}, err
	}
	r.Session().Invalidate()
	return pendingFactor{Account: a, ID: id, Mode: mode, Expires: date.Now(r).Add(adminauth.PendingLifetime).Unix()}, nil
}

func activeFactorChange(r *web.Request, a adminauth.Account) bool {
	p, ok := r.Session().Value[pendingFactor](changeKey)
	return ok && p.Change && p.Account.ID == a.ID && p.Account.SecurityVersion == a.SecurityVersion &&
		p.Expires > date.Now(r).Unix()
}

func (p pendingFactor) store(r *web.Request) {
	key := pendingKey
	if p.Change {
		key = changeKey
	}
	r.Session().Put(key, p)
}

func (h *Handler) factorReturn(r *web.Request) string {
	// Browser Back can revisit the former setup URL after cancellation.
	// The settings handler still checks the session and admission policy.
	if r.Session().Exists(adminVersionKey) {
		return h.authPath("account") + "?section=security"
	}
	return h.config.LoginURL
}

func (h *Handler) pendingFrom(r *web.Request) (pendingFactor, *web.Response) {
	p, ok := r.Session().Value[pendingFactor](pendingKey)
	if !ok {
		p, ok = r.Session().Value[pendingFactor](changeKey)
		if !ok || !p.Change {
			return pendingFactor{}, Redirect(h.factorReturn(r))
		}
		_, a, admitted, err := h.securityAccount(r)
		if err != nil {
			return pendingFactor{}, web.Abort(adminAdmissionStatus(err))
		}
		if !admitted || a.ID != p.Account.ID || a.SecurityVersion != p.Account.SecurityVersion ||
			h.accountIsSSOOnly(r.Context(), a.ID) {
			r.Session().Forget(changeKey)
			return pendingFactor{}, Redirect(h.config.LoginURL)
		}
	}
	s := h.config.Security
	if p.RecoveryDigest != "" {
		digest, valid := adminauth.RecoveryProof(s, p.Account, s.RecoveryToken)
		if !valid || digest != p.RecoveryDigest {
			return pendingFactor{}, Redirect(h.endFactor(r, p))
		}
	}
	if p.Account.ID <= 0 || p.Expires <= date.Now(r).Unix() ||
		p.RecoveryDigest == "" && (!s.MFAOn() || p.Mode == factorEnrollMode && p.Account.NeedsEmail(s)) {
		return pendingFactor{}, Redirect(h.endFactor(r, p))
	}
	if p.Social != nil && !h.pendingSocialValid(r, p) {
		r.Session().Invalidate()
		return pendingFactor{}, web.Abort(http.StatusForbidden)
	}
	return p, nil
}

func (h *Handler) endFactor(r *web.Request, p pendingFactor) string {
	if p.Change {
		r.Session().Forget(changeKey)
		return h.authPath("account") + "?section=security"
	}
	r.Session().Invalidate()
	return h.config.LoginURL
}

func (h *Handler) factorPage(r *web.Request) *web.Response {
	if r.ExpectsJSON() {
		return web.Abort(http.StatusNotAcceptable)
	}
	p, failed := h.pendingFrom(r)
	if failed != nil {
		return failed
	}
	if err := adminauth.CheckFactorProof(r.Context(), p.Account, p.ID); err != nil {
		if adminauth.IsDenied(err) {
			return Redirect(h.endFactor(r, p))
		}
		return authFailure(r, err)
	}
	return h.renderFactor(r, p, "", http.StatusOK)
}

func (h *Handler) renderFactor(r *web.Request, p pendingFactor, message string, status int) *web.Response {
	emailEnabled := h.config.Security.EmailFactor
	props := map[string]any{
		"Factor": true, "Kind": p.Kind, "ShowEmail": emailEnabled && p.RecoveryDigest == "",
		"SelectFactor": p.Kind == "", "Secret": p.Secret, viewAction: h.authPath("factor"),
		"EmailCode": p.Kind == adminauth.FactorEmail && emailEnabled, "Mode": p.Mode, viewLogin: !p.Change,
		"RecoveryOnly": p.Mode == factorLoginMode && p.Kind == adminauth.FactorEmail && !emailEnabled, viewMessage: message,
	}
	if p.Mode == factorLoginMode && p.Social == nil {
		if r.URL.Query().Get("recovery") == "1" {
			props["LostPhone"] = true
			props["EmailCode"] = false
			props[viewAction] = h.authPath("factor") + "?recovery=1"
			if h.ownerRecoveryAvailable(r, p.Account) {
				props["OwnerRecoveryURL"] = h.authPath("recover")
			}
		} else {
			props["LostPhoneURL"] = h.authPath("factor") + "?recovery=1"
		}
	}
	if p.Mode == factorEnrollMode && p.Kind == adminauth.FactorTOTP && p.Secret != "" {
		props["SetupQR"] = totpSetupQR(p.Account.Email, p.Secret)
	}
	if p.Mode == factorEnrollMode && p.Kind == adminauth.FactorTOTP && p.Secret == "" {
		props["RetrySetupURL"] = h.authPath("factor")
	}
	return guestAuthPage(r, guestSecurity, props, "Two-step verification", status, true)
}

func (h *Handler) factorFailure(r *web.Request, p pendingFactor, err error) *web.Response {
	if errors.Is(err, adminauth.ErrExpired) {
		target := h.endFactor(r, p)
		return authPage(r, "Verification expired", map[string]any{
			viewMessage: "Start again to request a new verification.", viewContinue: target,
		}, http.StatusUnprocessableEntity)
	}
	if !adminauth.IsDenied(err) {
		return authFailure(r, err)
	}
	p.Secret = ""
	return h.renderFactor(r, p, "Check the verification code and try again.", http.StatusUnprocessableEntity)
}

func (h *Handler) factorSubmit(r *web.Request) *web.Response {
	if res := RejectNonDocumentPost(r); res != nil {
		return res
	}
	p, failed := h.pendingFrom(r)
	if failed != nil {
		return failed
	}
	var form securityForm
	if err := r.BindInto(&form); err != nil {
		return authFailure(r, adminauth.ErrInvalid)
	}
	s := h.config.Security
	ctx := r.Context()
	if form.Action == "cancel" {
		if err := adminauth.CancelFactor(ctx, p.Account, p.ID); err != nil && !adminauth.IsDenied(err) {
			return authFailure(r, err)
		}
		return Redirect(h.endFactor(r, p))
	}
	if form.Action == factorSetupAction && p.Kind == "" {
		if err := selectAdminFactor(s, &p, form.Kind); err != nil {
			return authFailure(r, err)
		}
		p.store(r)
		return Redirect(h.authPath("factor"))
	}
	if form.Action == sendCodeAction && p.Kind == adminauth.FactorEmail && s.EmailFactor {
		if err := adminauth.IssueCode(ctx, s, p.Account, p.ID, "factor", p.Account.Email); err != nil {
			return authFailure(r, err)
		}
		return Redirect(h.authPath("factor"))
	}
	if form.Action != factorConfirmAction || p.Kind == "" {
		return authFailure(r, adminauth.ErrInvalid)
	}
	if p.Mode == factorLoginMode {
		return h.completeFactorLogin(r, p, form.Code)
	}
	codes, err := adminauth.CompleteFactor(ctx, s, p.Account, p.ID, p.Kind, p.Secret, form.Code, p.RecoveryDigest)
	if err != nil {
		return h.factorFailure(r, p, err)
	}
	p.Account.SecurityVersion++
	target := h.config.LoginURL
	if p.RecoveryDigest == "" {
		target = h.finishLogin(r, p.Account, true, p.Remember, p.ReturnAttempt)
		if p.Change {
			target = h.authPath("account") + "?section=security"
		}
	} else {
		r.Session().Invalidate()
	}
	return recoveryCodesPage(r, codes, target)
}

func selectAdminFactor(s adminauth.Settings, p *pendingFactor, kind string) error {
	if p.RecoveryDigest != "" && kind != adminauth.FactorTOTP {
		return adminauth.ErrInvalid
	}
	if p.RecoveryDigest == "" {
		if err := adminauth.ValidateFactorKind(s, kind); err != nil {
			return adminauth.ErrInvalid
		}
	}
	p.Kind = kind
	if kind == adminauth.FactorTOTP {
		p.Secret = adminauth.NewTOTP()
	}
	return nil
}

func (h *Handler) accountPage(r *web.Request) *web.Response {
	r, a, ok, err := h.securityAccount(r)
	if err != nil {
		if errors.Is(err, ErrSSOUnavailable) {
			return h.host.SSOFailure(r)
		}
		status := adminAdmissionStatus(err)
		if status == http.StatusForbidden && h.FirstReturn(r) {
			return Redirect(h.url("/"))
		}
		return web.Abort(status)
	}
	if !ok {
		return Redirect(h.LoginReturningTo(r.URL.RequestURI()))
	}
	h.FirstReturn(r)
	return h.renderAccount(r, a, "", http.StatusOK)
}

func (h *Handler) renderAccount(r *web.Request, a adminauth.Account, message string, status int) *web.Response {
	s := h.config.Security
	target, err := adminauth.PendingEmailChange(r.Context(), s, a)
	if err != nil {
		return authFailure(r, err)
	}
	factor, err := accountFactorControls(r, s, a.ID)
	if err != nil {
		return authFailure(r, err)
	}
	var linked []string
	if len(h.config.Providers) != 0 {
		linked, err = adminauth.LinkedSSO(r.Context(), a.ID)
		if err != nil {
			return authFailure(r, err)
		}
	}
	section, action := h.accountPresentation(r)
	ssoOnly := h.config.SSOOnly()
	if !ssoOnly {
		if hasPwd, pwdErr := adminauth.HasPassword(r.Context(), a.ID); pwdErr == nil && !hasPwd {
			ssoOnly = true
		}
	}
	freshAt, _ := r.Session().Value[int64](adminauth.SSOFreshAtKey)
	ssoFresh := adminauth.AuthorizeFreshSSO(r.Context(), freshAt) == nil
	var ssoReauthURL string
	if ssoOnly {
		if p, ok := h.resolveSSOOnlyProvider(""); ok {
			selected := ssoHandler{Handler: h, provider: p}
			ssoReauthURL = selected.ssoFormURL("", "", true)
		}
	}
	state := accountSecurityState{
		Section: section, Action: action, Email: a.Email, PendingEmail: target, Message: message,
		LoginURL: h.config.LoginURL, Factor: factor, Mail: s.Mail != nil, Providers: h.config.Providers, Linked: linked,
		SSOOnly: ssoOnly, SSOFresh: ssoFresh, SSOReauthURL: ssoReauthURL,
		MaxPasswordBytes: adminauth.PasswordHasherFrom(r.Context()).MaxPasswordBytes(),
	}
	if !ssoOnly && activeFactorChange(r, a) {
		state.ResumeFactorURL = h.authPath("factor")
	}
	if factor.Replace && section != AccountSectionName && !ssoOnly {
		state.RemainingCodes, err = adminauth.RemainingCodes(r.Context(), a.ID)
		if err != nil {
			return authFailure(r, err)
		}
		_, state.RecoveryLogin = adminauth.FactorManagement(r, a)
		if h.ownerRecoveryAvailable(r, a) {
			state.RecoveryURL = h.authPath("recover")
		}
	}
	page := web.Handler(func(pageRequest *web.Request) *web.Response {
		items, _ := panelweb.RequestSettings(pageRequest)
		props := inertia.Props{
			"accountSecurity": securityAccountView(state, NewTranslator(pageRequest.Context(), panelweb.NoticeLocale(pageRequest))),
			"accountSection":  section, panelweb.SettingsItemsProp: items,
		}
		if message != "" {
			props["accountSecurityMessages"] = SecurityMessages(pageRequest.Context(), func(t Translator) string {
				return t.securityMessage(message, state.MaxPasswordBytes)
			})
		}
		return inertia.Render(AccountSecurityPage, props).WithStatus(status)
	})
	return h.host.RenderPanel(r, page.Respond, true)
}

type accountFactorView adminauth.FactorView

func accountFactorControls(r *web.Request, settings adminauth.Settings, id int64) (accountFactorView, error) {
	view, err := adminauth.FactorControls(r.Context(), settings, id)
	return accountFactorView(view), err
}

func (h *Handler) accountPresentation(r *web.Request) (section, action string) {
	base := h.authPath("account")
	section = r.URL.Query().Get("section")
	if section != AccountSectionName && section != securitySectionName {
		return "", base
	}
	return section, base + "?section=" + section
}

func (h *Handler) accountSubmit(r *web.Request) *web.Response {
	r, a, ok, err := h.securityAccount(r)
	if err != nil {
		if errors.Is(err, ErrSSOUnavailable) {
			return h.host.SSOFailure(r)
		}
		return web.Abort(adminAdmissionStatus(err))
	}
	if !ok {
		if response := EnhancedSignInRequired(r); response != nil {
			return response
		}
		return Redirect(h.config.LoginURL)
	}
	var form securityForm
	if err := r.BindInto(&form); err != nil {
		return h.accountFailure(r, a, adminauth.ErrInvalid)
	}
	action, key, named := strings.Cut(form.Action, ":")
	if !named {
		key = adminauth.DefaultSSOProvider
	}
	if named && action != linkSSOAction && action != unlinkSSOAction {
		return web.Abort(http.StatusNotFound)
	}
	ssoOnly := h.accountIsSSOOnly(r.Context(), a.ID)
	if resp, handled, actionErr := h.dispatchAccountAction(r, a, form, action, key, ssoOnly); handled {
		return resp
	} else if actionErr != nil {
		return h.accountFailure(r, a, actionErr)
	}
	r.Session().Invalidate()
	return Redirect(h.config.LoginURL)
}

func (h *Handler) accountIsSSOOnly(ctx context.Context, accountID int64) bool {
	if h.config.SSOOnly() {
		return true
	}
	hasPwd, err := adminauth.HasPassword(ctx, accountID)
	return err == nil && !hasPwd
}

func (h *Handler) dispatchAccountAction(
	r *web.Request, a adminauth.Account, form securityForm, action, key string, ssoOnly bool,
) (*web.Response, bool, error) {
	ctx, s := r.Context(), h.config.Security
	switch action {
	case linkSSOAction, unlinkSSOAction:
		return h.dispatchSSOAccountAction(r, a, form, action, key, ssoOnly)
	case accountPasswordField:
		if ssoOnly {
			return web.Abort(http.StatusForbidden), true, nil
		}
		if issue := passwordIssueFor(ctx, form.Password, form.Confirm); issue != "" {
			return h.renderAccount(r, a, issue, http.StatusUnprocessableEntity), true, nil
		}
		return nil, false, adminauth.ChangePassword(ctx, s, a, form.Current, form.Password, form.Code, false)
	case accountEmailField:
		if ssoOnly {
			return web.Abort(http.StatusForbidden), true, nil
		}
		err := adminauth.StartEmailChange(ctx, s, a, form.Current, form.Code, form.Email)
		if err == nil {
			_, target := h.accountPresentation(r)
			return Redirect(target + "#confirm-email"), true, nil
		}
		return nil, false, err
	case "confirm_email":
		err := adminauth.ConfirmEmailChange(ctx, s, a, form.Code)
		if adminauth.IsDenied(err) {
			return h.renderAccount(r, a, "The address or code could not be confirmed.", http.StatusUnprocessableEntity), true, nil
		}
		return nil, false, err
	case "send_reauth":
		if ssoOnly {
			return web.Abort(http.StatusForbidden), true, nil
		}
		err := adminauth.BeginReauth(ctx, s, a, form.Current)
		if err == nil {
			_, target := h.accountPresentation(r)
			return Redirect(target), true, nil
		}
		return nil, false, err
	case "setup_factor":
		return h.dispatchSetupFactorAction(r, a, form, ssoOnly)
	case "regenerate_codes":
		if ssoOnly {
			return web.Abort(http.StatusForbidden), true, nil
		}
		if res := RejectNonDocumentPost(r); res != nil {
			return res, true, nil
		}
		management, _ := adminauth.FactorManagement(r, a)
		codes, err := adminauth.RegenerateCodes(management, s, a, form.Current, form.Code)
		if err != nil {
			return nil, false, err
		}
		r.Session().Invalidate()
		return recoveryCodesPage(r, codes, h.config.LoginURL), true, nil
	case factorDisableAction:
		if ssoOnly {
			return web.Abort(http.StatusForbidden), true, nil
		}
		return nil, false, adminauth.DisableFactor(ctx, s, a, form.Current, form.Code)
	default:
		return nil, false, adminauth.ErrInvalid
	}
}

func (h *Handler) dispatchSSOAccountAction(
	r *web.Request, a adminauth.Account, form securityForm, action, key string, ssoOnly bool,
) (*web.Response, bool, error) {
	provider, ok := h.config.Providers.lookup(key)
	if !ok {
		return web.Abort(http.StatusNotFound), true, nil
	}
	if action == linkSSOAction {
		selected := ssoHandler{Handler: h, provider: provider}
		return selected.startSSOLink(r, a, form), true, nil
	}
	if ssoOnly {
		freshAt, _ := r.Session().Value[int64](adminauth.SSOFreshAtKey)
		return nil, false, adminauth.UnlinkSSOWithFreshSSO(r.Context(), h.config.Security, a, key, freshAt)
	}
	return nil, false, adminauth.UnlinkSSO(r.Context(), h.config.Security, a, key, form.Current, form.Code)
}

func (h *Handler) dispatchSetupFactorAction(
	r *web.Request, a adminauth.Account, form securityForm, ssoOnly bool,
) (*web.Response, bool, error) {
	s := h.config.Security
	if ssoOnly || !s.MFAOn() {
		return h.accountFailure(r, a, adminauth.ErrUnavailable), true, nil
	}
	if res := RejectNonDocumentPost(r); res != nil {
		return res, true, nil
	}
	if activeFactorChange(r, a) {
		return nil, false, adminauth.ErrInvalid
	}
	management, _ := adminauth.FactorManagement(r, a)
	id, err := adminauth.BeginMFAChange(management, s, a, form.Current, form.Code)
	if err != nil {
		return nil, false, err
	}
	pendingFactor{
		Change: true, Account: a, ID: id, Mode: factorEnrollMode, Expires: date.Now(r).Add(adminauth.PendingLifetime).Unix(),
	}.store(r)
	return Redirect(h.authPath("factor")), true, nil
}

func passwordIssue(password, confirm string) string {
	return passwordIssueFor(context.Background(), password, confirm)
}

func passwordIssueFor(ctx context.Context, password, confirm string) string {
	if password != confirm {
		return "Passwords do not match."
	}
	if !adminauth.ValidPasswordFor(ctx, password) {
		if adminauth.PasswordHasherFrom(ctx).MaxPasswordBytes() != 72 {
			return lengthRequirementHintFmt
		}
		return lengthRequirementHint
	}
	return ""
}

func (h *Handler) accountFailure(r *web.Request, a adminauth.Account, err error) *web.Response {
	if adminauth.IsDenied(err) {
		return h.renderAccount(r, a, "Check your details and try again.", http.StatusUnprocessableEntity)
	}
	return authFailure(r, err)
}

func (h *Handler) forgotPage(r *web.Request) *web.Response {
	return authPage(r, "Reset your password", map[string]any{
		"Forgot": true, viewAction: h.authPath("forgot"), viewLogin: true,
		viewManualCodeURL: h.authPath("reset") + "?manual=1",
	}, http.StatusOK)
}

func (h *Handler) forgotSubmit(r *web.Request) *web.Response {
	var form securityForm
	if err := r.BindInto(&form); err == nil {
		a, err := adminauth.FindEmail(r.Context(), form.Email)
		if err == nil {
			err = adminauth.BeginReset(r.Context(), h.config.Security, a)
		}
		if err != nil && !adminauth.IsDenied(err) {
			r.Report(errors.New("flint password reset request was unavailable"))
		}
	}
	return authPage(r, "Check your email", map[string]any{
		viewMessage:       "If the account is eligible, an email with a reset link and code will be sent.",
		viewLogin:         true,
		viewManualCodeURL: h.authPath("reset") + "?manual=1",
	}, http.StatusAccepted)
}

func (h *Handler) passwordResetFormPath(r *web.Request) string {
	if r.URL.Query().Get("manual") == "1" {
		return h.authPath("reset") + "?manual=1"
	}
	return h.authPath("reset")
}

func (h *Handler) resetPage(r *web.Request) *web.Response {
	action := h.passwordResetFormPath(r)
	return h.renderReset(r, action, action == h.authPath("reset") && r.Session().Exists(resetTokenKey), "", http.StatusOK)
}

func (h *Handler) renderReset(r *web.Request, action string, hasToken bool, message string, status int) *web.Response {
	props := map[string]any{
		"Reset": true, viewAction: action, "HasResetToken": hasToken, viewLogin: true, viewMessage: message,
	}
	if action == h.authPath("reset") {
		props[viewManualCodeURL] = h.authPath("reset") + "?manual=1"
	}
	return authPage(r, "Choose a new password", props, status)
}

func (h *Handler) resetSubmit(r *web.Request) *web.Response {
	var form securityForm
	if err := r.BindInto(&form); err != nil {
		return authFailure(r, adminauth.ErrInvalid)
	}
	action := h.passwordResetFormPath(r)
	token := strings.TrimSpace(form.Token)
	if token == "" && action == h.authPath("reset") {
		token, _ = r.Session().Value[string](resetTokenKey)
	}
	if len(token) != 52 {
		return h.renderReset(r, action, false, "Enter the reset code from your email.", http.StatusUnprocessableEntity)
	}
	if issue := passwordIssueFor(r.Context(), form.Password, form.Confirm); issue != "" {
		r.Session().Put(resetTokenKey, token)
		return h.renderReset(r, h.authPath("reset"), true, issue, http.StatusUnprocessableEntity)
	}
	err := adminauth.CompleteReset(r.Context(), h.config.Security, token, form.Password)
	if adminauth.IsDenied(err) {
		r.Session().Forget(resetTokenKey)
		return h.renderReset(r, action, false, "The reset code has expired or is incorrect.", http.StatusUnprocessableEntity)
	}
	if err != nil {
		return authFailure(r, err)
	}
	r.Session().Invalidate()
	return Redirect(h.config.LoginURL)
}

func (h *Handler) recoveryAvailable(r *web.Request) bool {
	if h.config.SSOOnly() {
		return false
	}
	s := h.config.Security
	if s.RecoveryToken == "" {
		return false
	}
	used, err := adminauth.ConfiguredRecoveryUsed(r.Context(), s)
	return err == nil && !used
}

func (h *Handler) recoveryPage(r *web.Request) *web.Response {
	if !h.recoveryAvailable(r) {
		return web.Abort(http.StatusNotFound)
	}
	return authPage(r, "Recover administrator access", map[string]any{
		"Recover": true, viewAction: h.authPath("recover"), viewLogin: true,
	}, http.StatusOK)
}

func (h *Handler) recoverySubmit(r *web.Request) *web.Response {
	if res := RejectNonDocumentPost(r); res != nil {
		return res
	}
	var form securityForm
	if err := r.BindInto(&form); err != nil {
		return authFailure(r, adminauth.ErrInvalid)
	}
	a, err := adminauth.FindEmail(r.Context(), form.Email)
	if err != nil {
		return authFailure(r, err)
	}
	digest, ok := adminauth.RecoveryProof(h.config.Security, a, form.Token)
	if !ok {
		return authFailure(r, adminauth.ErrInvalid)
	}
	used, err := adminauth.RecoveryUsed(r.Context(), digest)
	if err != nil {
		return authFailure(r, err)
	}
	if used {
		return authFailure(r, adminauth.ErrInvalid)
	}
	bound, current, admitted, err := h.securityAccount(r)
	if err != nil {
		return authFailure(r, err)
	}
	change := admitted && current.ID == a.ID && current.SecurityVersion == a.SecurityVersion &&
		!h.accountIsSSOOnly(r.Context(), a.ID)
	if change && activeFactorChange(r, a) {
		return h.accountFailure(bound, a, adminauth.ErrInvalid)
	}
	id, err := adminauth.BeginFactor(r.Context(), a)
	if err != nil {
		return authFailure(r, err)
	}
	if !change {
		r.Session().Invalidate()
	}
	pendingFactor{
		Change: change, Account: a, ID: id, Mode: factorEnrollMode, Expires: date.Now(r).Add(adminauth.PendingLifetime).Unix(),
		Kind: adminauth.FactorTOTP, Secret: adminauth.NewTOTP(), RecoveryDigest: digest,
	}.store(r)
	return Redirect(h.authPath("factor"))
}

const (
	viewMessage = "Message"
	viewAction  = "Action"
	viewLogin   = "Login"
)

func IsAdminAuthRoute(path string) bool {
	if strings.HasPrefix(path, "/auth/sso/") || strings.HasPrefix(path, "/auth/social/") {
		return true
	}
	switch path {
	case "/login", "/logout", adminSetupPath, "/auth/factor", "/auth/account", "/auth/forgot", "/auth/reset",
		"/auth/verify-email", "/auth/recover", "/auth/sso", ssoCallbackRoute:
		return true
	default:
		return false
	}
}
