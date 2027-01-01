package adminauth

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"go.laravel.com/db"
	"go.laravel.com/middleware"
	"go.laravel.com/rate"
	"go.laravel.com/routing"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	adminEmailKey   = "flint.admin.email"
	adminVersionKey = adminauth.SessionVersionKey
	adminMFAKey     = "flint.admin.mfa"
)

func (h *Handler) registerAdminSignIn(group *routing.Router) {
	group.Get(panelweb.AdminLoginPath, func(r *web.Request) *web.Response {
		return h.adminLoginPage(r, "", http.StatusOK)
	}).Name("flint.admin.login")
	group.Post(panelweb.AdminLoginPath, h.signInAdmin).
		Middleware(h.authThrottle("login")).
		Name("flint.admin.authenticate")
}

// Keep Laravel's separate POST buckets and exact retry headers. A throttled
// document offers a fresh GET without replaying the submitted credentials.
func (h *Handler) authThrottle(path string) web.Middleware {
	limit := middleware.ThrottlePerMinute(8).WithBucket("flint.admin." + path)
	switch path {
	case "login", "factor", "account", "recover":
	default:
		return limit
	}
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		res := limit.Handle(r, next)
		if res.Status != http.StatusTooManyRequests || r.ExpectsJSON() || r.Header.Get("X-Inertia") != "" {
			return res
		}
		limited, ok := errors.AsType[*rate.TooManyAttemptsError](res.Cause())
		if !ok {
			return res
		}
		headers := limited.Header()
		seconds, _ := strconv.Atoi(headers.Get("Retry-After"))
		back := h.authPath(path)
		switch path {
		case "login":
			back = h.config.LoginURL
		case "account":
			_, back = h.accountPresentation(r)
		case "factor":
			if r.URL.Query().Get("recovery") == "1" {
				back += "?recovery=1"
			}
		}
		res = authPage(r, "Request could not be completed", map[string]any{
			"RetryAfterSeconds": seconds, viewContinue: back,
		}, http.StatusTooManyRequests)
		for name, values := range headers {
			res.Header[name] = values
		}
		return res
	})
}

const (
	strictOrigin = "strict-origin"
	noReferrer   = "no-referrer"
)

func privateAdminResponse(r *web.Request, next web.Next) *web.Response {
	res := next(r)
	policy := strictOrigin
	if res.Header.Get("Referrer-Policy") == noReferrer {
		policy = noReferrer
	}
	return res.WithHeader("Cache-Control", "private, no-store").
		WithHeader("X-Frame-Options", "DENY").
		WithHeader("Referrer-Policy", policy)
}

func (h *Handler) adminLoginPage(r *web.Request, message string, status int) *web.Response {
	s := h.config.Security
	attempt := h.formAttempt(r)
	props := map[string]any{
		attemptQuery: attempt.ID,
		"message":    message, "loginURL": h.config.LoginURL, "setupAvailable": h.adminSetupAvailable(r),
		"mailEnabled": s.Mail != nil, "recoveryAvailable": h.recoveryAvailable(r),
		guestSSOOnlyKey: h.config.SSOOnly(),
	}
	cookies := newSSOResponse()
	forms := make([]ssoLoginOption, 0, len(h.config.Providers))
	for _, provider := range h.config.Providers {
		selected := ssoHandler{Handler: h, provider: provider}
		option := selected.loginOption(r, attempt.ID, cookies)
		forms = append(forms, option)
	}
	props["providers"] = forms
	return cookies.preparedPage(guestAuthPage(r, guestLogin, props, "Sign in to your account", status, false))
}

func (h *Handler) signInAdmin(r *web.Request) *web.Response {
	if h.config.SSOOnly() {
		return web.Abort(http.StatusForbidden)
	}
	ctx := adminauth.WithOperation(r.Context())
	const invalid = "Email or password is incorrect."
	var credentials struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Remember string `json:"remember"`
		Attempt  string `json:"attempt"`
	}
	if err := r.BindInto(&credentials); err != nil {
		return h.adminLoginPage(r, invalid, http.StatusUnprocessableEntity)
	}
	account, ok, err := adminauth.Authenticate(ctx, credentials.Email, credentials.Password)
	if err != nil {
		return authFailure(r, err)
	}
	outcome := "denied"
	if ok {
		outcome = "accepted"
	}
	if err := adminauth.Audit(ctx, account.ID, "login_password", outcome); err != nil {
		return authFailure(r, err)
	}
	adminauth.LogSecurity(ctx, "login_password", outcome)
	if !ok {
		return h.adminLoginPage(r, invalid, http.StatusUnprocessableEntity)
	}

	attempt := h.loadAttempt(r, credentials.Attempt)
	remember := credentials.Remember == "1"
	settings := h.config.Security
	if settings.MFAOn() {
		response := h.passwordFactor(r, account, remember, attempt)
		if response != nil {
			return response
		}
	}
	return Redirect(h.finishLogin(r, account, false, remember, attempt))
}

func (h *Handler) passwordFactor(
	r *web.Request, account adminauth.Account, remember bool, attempt loginAttempt,
) *web.Response {
	settings := h.config.Security
	factor, err := adminauth.ReadFactor(r.Context(), account.ID)
	if err != nil {
		return authFailure(r, err)
	}
	if factor.Kind != "" && factor.Kind != adminauth.FactorEmail && !factor.Allowed(settings) {
		const message = "The enrolled factor is unavailable. Use owner recovery or contact the installation owner."
		return h.adminLoginPage(r, message, http.StatusForbidden)
	}
	// Verify a required mailbox before a password holder can enroll the
	// first factor. Already enrolled factors still gate email verification.
	if factor.Kind == "" && (settings.MFA != MFARequired || account.NeedsEmail(settings)) {
		return nil
	}
	pending, err := startPending(r, account, factorLoginMode)
	if err != nil {
		return authFailure(r, err)
	}
	pending.Remember, pending.ReturnAttempt = remember, attempt
	if factor.Kind == "" {
		pending.Mode = factorEnrollMode
	} else {
		pending.Kind = factor.Kind
	}
	pending.store(r)
	return Redirect(h.authPath("factor"))
}

func setIndependentSession(r *web.Request, account adminauth.Account, mfa bool) {
	s := r.Session()
	s.Invalidate()
	s.Put(session.UserIDKey, strconv.FormatInt(account.ID, 10))
	s.Put(adminEmailKey, account.Email)
	s.Put(adminVersionKey, account.SecurityVersion)
	s.Put(adminMFAKey, mfa)
}

func (h *Handler) signOutAdmin(r *web.Request) *web.Response {
	var form struct {
		Mode string `json:"mode"`
	}
	_ = r.BindInto(&form)
	binding, hasSSO := r.Session().Value[ssoSession](ssoSessionKey)
	r.Session().Invalidate()

	w := newSSOResponse()
	redirectTarget := h.performSSOLogout(r, w, binding, hasSSO, form.Mode)
	return w.response(Redirect(redirectTarget))
}

func (h *Handler) performSSOLogout(
	r *web.Request, w *ssoResponse, binding ssoSession, hasSSO bool, mode string,
) string {
	if !hasSSO {
		return h.config.LoginURL
	}
	provider, ok := h.config.Providers.lookup(binding.Provider)
	if !ok || provider.social != nil {
		return h.config.LoginURL
	}
	logoutAdapter, ok := provider.Adapter.(SSOWithLogout)
	if !ok {
		return h.config.LoginURL
	}
	remote := h.config.LogoutMode == LogoutProvider ||
		(h.config.LogoutMode == LogoutChoice && mode == "provider")
	target, err := logoutAdapter.Logout(r.Context(), w, r.Request, binding.SSOProof, remote)
	if err == nil && remote && isHTTPSLogoutURL(target) {
		return target
	}
	return h.config.LoginURL
}

func isHTTPSLogoutURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func IndependentPrincipal(r *web.Request, settings adminauth.Settings, providers Providers) (panel.Principal, bool, error) {
	return IndependentPrincipalWithConfig(r, Config{
		Enabled: true, Providers: providers, Options: Options{Security: settings},
	})
}

func IndependentPrincipalWithConfig(r *web.Request, cfg Config) (panel.Principal, bool, error) {
	account, ok, err := independentAccountWithConfig(r, cfg)
	if err != nil || !ok {
		return panel.Principal{}, false, err
	}
	return panel.Principal{Namespace: panel.AdminNamespace, Subject: strconv.FormatInt(account.ID, 10)}, true, nil
}

func independentAccountWithConfig(r *web.Request, cfg Config) (adminauth.Account, bool, error) {
	settings := cfg.Security
	if !r.HasSession() {
		return adminauth.Account{}, false, nil
	}
	idText, _ := r.Session().Value[string](session.UserIDKey)
	id, _ := strconv.ParseInt(idText, 10, 64)
	if id <= 0 {
		return adminauth.Account{}, false, nil
	}
	account, err := adminauth.Find(r.Context(), id)
	if err != nil && !db.IsNotFound(err) {
		return account, false, err
	}
	version, _ := r.Session().Value[int64](adminVersionKey)
	mfa, _ := r.Session().Value[bool](adminMFAKey)
	if db.IsNotFound(err) || version != account.SecurityVersion || account.NeedsEmail(settings) {
		r.Session().Invalidate()
		return adminauth.Account{}, false, nil
	}
	if !mfa {
		required, err := needsAdminSessionMFA(r, settings, account.ID)
		if err != nil {
			return account, false, err
		}
		if required {
			r.Session().Invalidate()
			return adminauth.Account{}, false, nil
		}
	}
	valid, err := validateSSOSessionWithConfig(r, cfg, account.ID)
	if err != nil {
		return account, false, err
	}
	if !valid {
		r.Session().Invalidate()
		return account, false, nil
	}
	r.Session().Put(adminEmailKey, account.Email)
	return account, true, nil
}

func needsAdminSessionMFA(r *web.Request, settings adminauth.Settings, accountID int64) (bool, error) {
	if proof, ok := r.Session().Value[ssoSession](ssoSessionKey); ok && !proof.Social {
		return settings.MFA == MFARequired, nil
	}
	return adminauth.RequiresSessionMFA(r.Context(), settings, accountID)
}
