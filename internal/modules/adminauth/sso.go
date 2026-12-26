package adminauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/invitations"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/internal/rbacsql"
	"github.com/gratiflow/flint-go/workflows/admininvite"
)

// SSOProvider is the explicit browser identity integration for IndependentAuth.
type SSOProvider interface {
	Validate(origin string, requireMFA bool) error
	Migrations() []db.Migration
	Ready(ctx context.Context) error
	FactorSettingsURL() string
	Prepare(w http.ResponseWriter, r *http.Request) string
	Begin(w http.ResponseWriter, r *http.Request, fresh bool)
	Callback(w http.ResponseWriter, r *http.Request) (SSOProof, error)
	Verify(r *http.Request) (SSOProof, error)
	Check(ctx context.Context, proof SSOProof) error
	Discard(ctx context.Context, proof SSOProof) error
}

// SSOWithCallback is supported by providers that can move their browser
// callback route when the panel is mounted away from /admin.
type SSOWithCallback interface {
	SSOProvider
	ValidateCallback(origin, callbackPath string, requireMFA bool) error
}

// SSOWithLogout is supported by SSO providers that clear browser cookies and/or
// revoke remote provider sessions on sign-out.
type SSOWithLogout interface {
	SSOProvider
	SupportsProviderLogout() bool
	Logout(ctx context.Context, w http.ResponseWriter, r *http.Request, proof SSOProof, remote bool) (redirectURL string, err error)
}

// ValidateSignInConfig checks SignInMode, LogoutMode, and OwnerSSO consistency.
func ValidateSignInConfig(cfg Config) error {
	switch cfg.SignInMode {
	case "", "password_and_sso", SignInSSOOnly:
	default:
		return errors.New("flint: invalid adminauth SignInMode")
	}
	switch cfg.LogoutMode {
	case "", "local", LogoutProvider, LogoutChoice:
	default:
		return errors.New("flint: invalid adminauth LogoutMode")
	}
	hasSSO := false
	for _, p := range cfg.Providers {
		if p.social == nil {
			hasSSO = true
			break
		}
	}
	if cfg.SSOOnly() && !hasSSO {
		return errors.New("flint: SignInSSOOnly requires at least one configured SSO provider")
	}
	return validateOwnerSSOConfig(cfg)
}

func validateOwnerSSOConfig(cfg Config) error {
	if cfg.OwnerSSO == nil {
		return nil
	}
	if strings.TrimSpace(cfg.OwnerSSO.Issuer) == "" || strings.TrimSpace(cfg.OwnerSSO.Subject) == "" {
		return errors.New("flint: OwnerSSO requires non-empty Issuer and Subject")
	}
	key := cfg.OwnerSSO.Provider
	if key == "" {
		key = adminauth.DefaultSSOProvider
	}
	p, ok := cfg.Providers.lookup(key)
	if !ok || p.social != nil {
		return errors.New("flint: OwnerSSO provider must match a configured SSO provider")
	}
	if cfg.OwnerSSO.Email != "" {
		if _, ok := adminauth.NormalizeAdminEmail(cfg.OwnerSSO.Email); !ok {
			return errors.New("flint: OwnerSSO.Email must be a valid email address")
		}
	}
	return nil
}

// AdminSSOCallbackPath returns the browser callback route for this panel.
func (p *Service) AdminSSOCallbackPath() string {
	return panelweb.URL(p.config.BasePath, ssoCallbackRoute)
}

// SSOProof contains verified identity and the provider session ownership fence.
// Transient carries provider-owned callback state and is excluded from sessions.
type SSOProof struct {
	Issuer, Subject, ReturnPath, Login, Binding string
	Transient                                   any `json:"-"`
	MFA                                         bool
	Deadline                                    time.Time
}

var (
	ErrSSOMFA         = errors.New("flint SSO: provider MFA required")
	ErrSSOUnavailable = errors.New("flint SSO: provider unavailable")
)

const (
	ssoIntentKey       = "flint.admin.sso_intent"
	ssoSetupIntentKey  = "flint.admin.sso_setup_intent"
	ssoInviteIntentKey = "flint.admin.sso_invite_intent"
	ssoGuestNoticeKey  = "flint.admin.sso_guest_notice"
	ssoSessionKey      = adminauth.SSOSessionKey
	ssoSignInFlow      = "sign-in"
	ssoCallbackRoute   = "/auth/sso/callback"
	AdminSSOCallback   = panelweb.PanelPath + ssoCallbackRoute
)

type ssoIntent struct {
	ID      string
	Account adminauth.Account
	Expires int64
}

type ssoSetupIntent struct {
	ID       string
	Provider string
	Email    string
	Expires  int64
}

type ssoInviteIntent struct {
	ID           string
	Provider     string
	InvitationID string
	Expires      int64
}

type ssoGuestNotice struct {
	Status  int
	Attempt string
	Link    string
}

const ssoCSRFField = "csrf"

type ssoForm struct {
	CSRF         string `json:"csrf"`
	Fresh        string `json:"fresh"`
	Attempt      string `json:"attempt"`
	Flow         string `json:"flow"`
	LinkIntent   string `json:"linkIntent"`
	SetupIntent  string `json:"setupIntent"`
	InviteIntent string `json:"inviteIntent"`
}

type ssoResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newSSOResponse() *ssoResponse         { return &ssoResponse{header: make(http.Header)} }
func (w *ssoResponse) Header() http.Header { return w.header }
func (w *ssoResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *ssoResponse) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}

func (w *ssoResponse) response(r *web.Response) *web.Response {
	if r == nil {
		status := w.status
		if status == 0 {
			status = http.StatusServiceUnavailable
		}
		r = web.Text(w.body.String()).WithStatus(status)
	}
	for _, key := range []string{
		"Set-Cookie", "Location", "Referrer-Policy",
		"Content-Security-Policy", "X-Content-Type-Options", "Retry-After",
	} {
		if value := w.header.Values(key); len(value) > 0 {
			r.Header[key] = value
		}
	}
	return r
}

func (w *ssoResponse) preparedPage(r *web.Response) *web.Response {
	// A successful prepare supplies the browser cookie to Flint's own page.
	// The provider's response policy applies when serving its own response.
	for _, cookie := range w.header.Values("Set-Cookie") {
		r.Header.Add("Set-Cookie", cookie)
	}
	return r
}

func (h ssoHandler) ssoPage(r *web.Request) *web.Response {
	if notice, ok := r.Session().Pull[ssoGuestNotice](h.noticeKey()); ok {
		return h.renderSSOGuestNotice(r, notice)
	}
	query := r.URL.Query()
	requestedLink := query.Get("linkIntent")
	intent := h.activeSSOLink(r, requestedLink)
	if requestedLink != "" && intent.ID == "" {
		return Redirect(h.authPath("account"))
	}
	requestedSetup := query.Get("setupIntent")
	setupIntent := h.activeSSOSetup(r, requestedSetup)
	if requestedSetup != "" && setupIntent.ID == "" {
		return Redirect(h.url(adminSetupPath))
	}
	requestedInvite := query.Get("inviteIntent")
	inviteIntent := h.activeSSOInvite(r, requestedInvite)
	if requestedInvite != "" && inviteIntent.ID == "" {
		return Redirect(h.config.LoginURL)
	}
	w := newSSOResponse()
	attempt := h.loadAttempt(r, query.Get(attemptQuery))
	csrf := h.provider.Adapter.Prepare(w, r.Request)
	if csrf == "" {
		if w.status == http.StatusServiceUnavailable {
			return h.ssoGuestFailure(r, w, ssoGuestNotice{Status: w.status, Attempt: attempt.ID})
		}
		return w.response(nil)
	}
	return w.preparedPage(authPage(r, providerText(GuestLanguage(r), "Sign in with {provider}", h.provider.Label), map[string]any{
		ssoProviderField: h.provider.Key, "SSOLabel": h.provider.Label,
		"SSO": true, ssoAttemptField: attempt.ID,
		viewAction: h.ssoFormURL("", "", false), "SSOCSRF": csrf,
		"SSOFresh":    query.Get(guestFreshParam) == "1" || setupIntent.ID != "" || inviteIntent.ID != "",
		"SSOSettings": h.provider.Adapter.FactorSettingsURL(), "SSOLinkIntent": intent.ID,
		"SSOSetupIntent": setupIntent.ID, "SSOInviteIntent": inviteIntent.ID, viewLogin: true,
	}, http.StatusOK))
}

func (h ssoHandler) ssoBegin(r *web.Request) *web.Response {
	var f ssoForm
	if err := r.BindInto(&f); err != nil || f.CSRF == "" {
		return authFailure(r, adminauth.ErrInvalid)
	}
	intent := h.activeSSOLink(r, f.LinkIntent)
	setupIntent := h.activeSSOSetup(r, f.SetupIntent)
	inviteIntent := h.activeSSOInvite(r, f.InviteIntent)
	epoch, err := adminauth.SSOEpoch(r.Context(), h.provider.Key)
	if err != nil {
		return web.Abort(http.StatusServiceUnavailable)
	}
	pending := ssoAttempt{Provider: h.provider.Key, Epoch: epoch, Fresh: f.Fresh == "1"}
	var attempt loginAttempt
	switch {
	case f.SetupIntent != "":
		if setupIntent.ID == "" || setupIntent.Provider != h.provider.Key ||
			f.Attempt != "" || f.LinkIntent != "" || f.InviteIntent != "" {
			return authFailure(r, adminauth.ErrInvalid)
		}
		pending.Setup, pending.Fresh = setupIntent.ID, true
	case f.InviteIntent != "":
		if inviteIntent.ID == "" || inviteIntent.Provider != h.provider.Key ||
			f.Attempt != "" || f.LinkIntent != "" || f.SetupIntent != "" {
			return authFailure(r, adminauth.ErrInvalid)
		}
		pending.Invite, pending.Fresh = inviteIntent.ID, true
	case f.LinkIntent != "":
		if intent.ID == "" || f.Flow == ssoSignInFlow || f.Attempt != "" {
			return authFailure(r, adminauth.ErrInvalid)
		}
		pending.Link = intent.ID
	default:
		attempt = h.loadAttempt(r, f.Attempt)
		if f.Attempt != "" && attempt.ID == "" {
			return authFailure(r, adminauth.ErrInvalid)
		}
		pending.Login = attempt.ID
	}
	if err := closeRequestBody(r.Request); err != nil {
		return authFailure(r, err)
	}
	values := url.Values{ssoCSRFField: {f.CSRF}, "return": {pending.target()}}
	httpRequest := r.Clone(r.Context())
	httpRequest.Body = http.NoBody
	httpRequest.Form, httpRequest.PostForm = values, values
	w := newSSOResponse()
	h.provider.Adapter.Begin(w, httpRequest, pending.Fresh)
	if w.status == http.StatusServiceUnavailable {
		return h.ssoGuestFailure(r, w, ssoGuestNotice{Status: w.status, Attempt: attempt.ID})
	}
	if w.status >= http.StatusMultipleChoices && w.status < http.StatusBadRequest {
		if !h.rememberRedirect(r, pending, w.header.Get("Location")) {
			return web.Abort(http.StatusBadGateway)
		}
	}
	return w.response(nil)
}

func (h ssoHandler) activeSSOLink(r *web.Request, id string) ssoIntent {
	intent, _ := r.Session().Value[ssoIntent](h.intentKey())
	if id != "" && id == intent.ID && intent.Expires > date.Now(r).Unix() {
		return intent
	}
	return ssoIntent{}
}

func (h ssoHandler) activeSSOSetup(r *web.Request, id string) ssoSetupIntent {
	intent, _ := r.Session().Value[ssoSetupIntent](ssoSetupIntentKey)
	if id != "" && id == intent.ID && intent.Provider == h.provider.Key && intent.Expires > date.Now(r).Unix() {
		return intent
	}
	return ssoSetupIntent{}
}

func (h ssoHandler) activeSSOInvite(r *web.Request, id string) ssoInviteIntent {
	intent, _ := r.Session().Value[ssoInviteIntent](ssoInviteIntentKey)
	if id != "" && id == intent.ID && intent.Provider == h.provider.Key && intent.Expires > date.Now(r).Unix() {
		return intent
	}
	return ssoInviteIntent{}
}

func closeRequestBody(r *http.Request) error {
	if r.Body != nil {
		return r.Body.Close()
	}
	return nil
}

func (h ssoHandler) ssoCallback(r *web.Request) *web.Response {
	ctx := adminauth.WithOperation(r.Context())
	r = r.WithContext(ctx)
	provider := h.provider.Adapter
	w := newSSOResponse()
	pending, err := h.takeAttempt(r)
	if err != nil {
		return web.Abort(http.StatusServiceUnavailable)
	}
	if pending.Provider == "" && !h.singleDefaultSSO() {
		return web.Abort(http.StatusForbidden)
	}
	proof, err := provider.Callback(w, r.Request)
	intent, _ := r.Session().Value[ssoIntent](h.intentKey())
	if err != nil {
		return h.callbackError(r, w, pending, err)
	}
	if pending.Provider == "" || proof.ReturnPath != pending.target() ||
		proof.Issuer == "" || proof.Subject == "" || proof.Login == "" ||
		!proof.Deadline.IsZero() && !date.Now(r).Before(proof.Deadline) {
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "stale_login_attempt")
	}
	linking := intent.ID != "" && proof.ReturnPath == ssoIntentReturn(intent.ID)
	if h.config.Security.MFA == MFARequired && !proof.MFA {
		h.discardCallback(ctx, r, 0, proof)
		h.auditSSO(ctx, r, 0, "mfa_required")
		var linkIntent string
		if linking {
			linkIntent = h.activeSSOLink(r, intent.ID).ID
		}
		return h.ssoGuestFailure(r, w, ssoGuestNotice{
			Status: http.StatusUnauthorized, Attempt: h.ssoAttemptForProof(r, proof).ID, Link: linkIntent,
		})
	}
	// Only a verified callback for this linking attempt can change its intent.
	// The provider consumes OIDC state, including on a rejected callback.
	if linking {
		r.Session().Forget(h.intentKey())
	}
	if pending.Setup != "" {
		return h.completeSSOSetup(r, w, pending.Setup, proof)
	}
	if pending.Invite != "" {
		return h.completeSSOInvitation(r, w, pending.Invite, proof)
	}
	var attempt loginAttempt
	if strings.HasPrefix(proof.ReturnPath, "/?"+ssoLoginQuery+"=") {
		attempt = h.ssoAttemptForProof(r, proof)
		if attempt.ID == "" {
			return h.denySSOCallback(r, w, proof, http.StatusForbidden, "stale_login_attempt")
		}
	} else if proof.ReturnPath != "/" {
		id, err := h.completeSSOLink(r, intent, proof)
		switch {
		case errors.Is(err, adminauth.ErrInvalid):
			return h.denySSOCallback(r, w, proof, http.StatusForbidden, "link_denied")
		case err != nil:
			return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
		default:
			h.discardCallback(ctx, r, id, proof)
			h.auditSSO(ctx, r, id, "linked")
			return w.response(Redirect(h.authPath("account")))
		}
	}

	return h.admitSSO(r, w, proof, attempt, pending.Epoch, pending.Fresh)
}

func (h ssoHandler) callbackError(r *web.Request, w *ssoResponse, pending ssoAttempt, err error) *web.Response {
	notice := ssoGuestNotice{Attempt: h.loadAttempt(r, pending.Login).ID}
	switch {
	case errors.Is(err, ErrSSOMFA):
		h.auditSSO(r.Context(), r, 0, "mfa_required")
		notice.Status = http.StatusUnauthorized
		notice.Link = h.activeSSOLink(r, pending.Link).ID
	case errors.Is(err, ErrSSOUnavailable) || w.status == http.StatusServiceUnavailable:
		h.auditSSO(r.Context(), r, 0, "unavailable")
		notice.Status = http.StatusServiceUnavailable
	default:
		h.auditSSO(r.Context(), r, 0, "denied")
		return w.response(nil)
	}
	return h.ssoGuestFailure(r, w, notice)
}

func (h ssoHandler) checkAuthorizeSSO(ctx context.Context, proof SSOProof) (int, error) {
	if h.config.AuthorizeSSO == nil {
		return 0, nil
	}
	if err := h.config.AuthorizeSSO(ctx, proof); err != nil {
		if errors.Is(err, ErrSSOUnavailable) {
			return http.StatusServiceUnavailable, err
		}
		return http.StatusForbidden, err
	}
	return 0, nil
}

func (h ssoHandler) matchesOwnerSSO(proof SSOProof) bool {
	pin := h.config.OwnerSSO
	if pin == nil {
		return false
	}
	key := pin.Provider
	if key == "" {
		key = adminauth.DefaultSSOProvider
	}
	return h.provider.Key == key && proof.Issuer == pin.Issuer && proof.Subject == pin.Subject
}

func ownerSSOEmail(pin *SSOIdentity, proof SSOProof) string {
	if pin != nil && pin.Email != "" {
		if email, ok := adminauth.NormalizeAdminEmail(pin.Email); ok {
			return email
		}
	}
	digest := sha256.Sum256([]byte(proof.Issuer + "\x00" + proof.Subject))
	return "owner+" + hex.EncodeToString(digest[:6]) + "@sso.invalid"
}

func (h ssoHandler) completeSSOSetup(r *web.Request, w *ssoResponse, intentID string, proof SSOProof) *web.Response {
	ctx := r.Context()
	intent := h.activeSSOSetup(r, intentID)
	r.Session().Forget(ssoSetupIntentKey)
	if intent.ID == "" || proof.ReturnPath != ssoSetupReturn(intent.ID) {
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "setup_denied")
	}
	if err := h.provider.Adapter.Check(ctx, proof); err != nil {
		if errors.Is(err, ErrSSOUnavailable) {
			return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
		}
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "stale_proof")
	}
	if status, err := h.checkAuthorizeSSO(ctx, proof); err != nil {
		return h.denySSOCallback(r, w, proof, status, "policy_denied")
	}
	const action = "admin.setup.sso"
	_, generation, err := rbacsql.ProvisionSSOAdmin(ctx, h.host.UsesBuiltInAccess(), true, intent.Email,
		func(tx context.Context, accountID int64) error {
			if err := adminauth.InsertSSOLinkTx(tx, accountID, h.provider.Key, proof.Issuer, proof.Subject); err != nil {
				return err
			}
			return auditAdminProvision(action, h.config.Security)(tx, accountID)
		})
	if errors.Is(err, rbacsql.ErrAdminSetupClosed) || errors.Is(err, adminauth.ErrInvalid) {
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "setup_closed")
	}
	if err != nil {
		return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
	}
	adminauth.LogSecurity(ctx, action, "succeeded")
	if h.host.UsesBuiltInAccess() && h.host.SeedStarterRoles != nil {
		if seededGen := h.host.SeedStarterRoles(context.WithoutCancel(ctx), h.config.TablePrefix); seededGen > generation {
			generation = seededGen
		}
	}
	h.host.PublishOwnerChange(context.WithoutCancel(ctx), h.config.TablePrefix, generation)
	h.discardCallback(ctx, r, 0, proof)
	r.Session().Invalidate()
	return w.response(Redirect(h.config.LoginURL))
}

func (h ssoHandler) completeSSOInvitation(r *web.Request, w *ssoResponse, intentID string, proof SSOProof) *web.Response {
	ctx := r.Context()
	intent := h.activeSSOInvite(r, intentID)
	r.Session().Forget(ssoInviteIntentKey)
	if intent.ID == "" || h.invitation == nil || proof.ReturnPath != ssoInviteReturn(intent.ID) {
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "invitation_denied")
	}
	if err := h.provider.Adapter.Check(ctx, proof); err != nil {
		if errors.Is(err, ErrSSOUnavailable) {
			return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
		}
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "stale_proof")
	}
	generation, err := h.invitation.service.AcceptSSO(ctx, intent.InvitationID, h.provider.Key, proof.Issuer, proof.Subject,
		func(checkCtx context.Context) error {
			if h.config.AuthorizeSSO != nil {
				return h.config.AuthorizeSSO(checkCtx, proof)
			}
			return nil
		})
	switch {
	case errors.Is(err, ErrSSOUnavailable):
		return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
	case errors.Is(err, invitations.ErrUnavailable), errors.Is(err, rbac.ErrDenied):
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "invitation_denied")
	case err != nil:
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "policy_denied")
	}
	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := h.host.NotifyAccessChange(bgCtx, generation); err != nil {
		slog.WarnContext(bgCtx, "Flint SSO invitation accepted; access catalog will refresh on schedule")
	}
	if _, err := admininvite.NotifyDecided(bgCtx, intent.InvitationID); err != nil {
		slog.WarnContext(bgCtx, "Flint SSO invitation accepted; workflow will reconcile at its next wake")
	}
	h.discardCallback(ctx, r, 0, proof)
	// Invariant #4: invitation acceptance never opens a browser session.
	r.Session().Invalidate()
	return w.response(Redirect(h.config.LoginURL))
}

func (h ssoHandler) admitSSO(
	r *web.Request, w *ssoResponse, proof SSOProof, attempt loginAttempt, epoch string, fresh bool,
) *web.Response {
	ctx := r.Context()
	if err := h.provider.Adapter.Check(ctx, proof); err != nil {
		if errors.Is(err, ErrSSOUnavailable) {
			return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
		}
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "stale_proof")
	}
	if status, err := h.checkAuthorizeSSO(ctx, proof); err != nil {
		return h.denySSOCallback(r, w, proof, status, "policy_denied")
	}
	link, err := adminauth.FindSSOLink(ctx, proof.Issuer, proof.Subject)
	if db.IsNotFound(err) && h.matchesOwnerSSO(proof) {
		link, err = h.tryProvisionOwnerSSO(ctx, proof, err)
	}
	if db.IsNotFound(err) || err == nil && link.ProviderKey != h.provider.Key {
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "unlinked")
	}
	if err != nil {
		return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
	}
	account, err := adminauth.Find(ctx, link.AccountID)
	if db.IsNotFound(err) {
		return h.denySSOCallback(r, w, proof, http.StatusForbidden, "invalid_account")
	}
	if err != nil {
		return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
	}
	if err := h.independentAdmission(r, account.ID); err != nil {
		if adminAdmissionStatus(err) == http.StatusForbidden {
			return h.denySSOCallback(r, w, proof, http.StatusForbidden, "access_denied")
		}
		return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
	}
	if err := adminauth.Audit(ctx, account.ID, "sso_login", "accepted"); err != nil {
		return h.denySSOCallback(r, w, proof, http.StatusServiceUnavailable, "unavailable")
	}
	adminauth.LogSecurity(ctx, "sso_login", "accepted")
	target := h.finishLogin(r, account, proof.MFA, false, attempt)
	proof.Transient = nil
	r.Session().Put(ssoSessionKey, ssoSession{SSOProof: proof, Provider: h.provider.Key, Epoch: epoch})
	if fresh {
		r.Session().Put(adminauth.SSOFreshAtKey, date.Now(r).Unix())
	}
	return w.response(Redirect(target))
}

func (h ssoHandler) tryProvisionOwnerSSO(
	ctx context.Context, proof SSOProof, lookupErr error,
) (adminauth.SSOLink, error) {
	available, availErr := rbacsql.AdminSetupAvailable(ctx)
	if availErr != nil {
		return adminauth.SSOLink{}, availErr
	}
	if !available {
		return adminauth.SSOLink{}, lookupErr
	}
	const action = "admin.setup.owner_sso"
	email := ownerSSOEmail(h.config.OwnerSSO, proof)
	createdID, generation, provErr := rbacsql.ProvisionSSOAdmin(ctx, h.host.UsesBuiltInAccess(), false, email,
		func(tx context.Context, accountID int64) error {
			if err := adminauth.InsertSSOLinkTx(tx, accountID, h.provider.Key, proof.Issuer, proof.Subject); err != nil {
				return err
			}
			return auditAdminProvision(action, h.config.Security)(tx, accountID)
		})
	if errors.Is(provErr, rbacsql.ErrAdminSetupClosed) {
		return adminauth.SSOLink{}, lookupErr
	}
	if provErr != nil {
		return adminauth.SSOLink{}, provErr
	}
	adminauth.LogSecurity(ctx, action, "succeeded")
	if h.host.UsesBuiltInAccess() && h.host.SeedStarterRoles != nil {
		if seededGen := h.host.SeedStarterRoles(context.WithoutCancel(ctx), h.config.TablePrefix); seededGen > generation {
			generation = seededGen
		}
	}
	h.host.PublishOwnerChange(context.WithoutCancel(ctx), h.config.TablePrefix, generation)
	return adminauth.SSOLink{AccountID: createdID, ProviderKey: h.provider.Key, Issuer: proof.Issuer, Subject: proof.Subject}, nil
}

func (h ssoHandler) denySSOCallback(r *web.Request, w *ssoResponse, proof SSOProof, status int, outcome string) *web.Response {
	ctx := r.Context()
	h.discardCallback(ctx, r, 0, proof)
	h.auditSSO(ctx, r, 0, outcome)
	return h.ssoGuestFailure(r, w, ssoGuestNotice{Status: status})
}

func (h ssoHandler) discardCallback(ctx context.Context, r *web.Request, id int64, proof SSOProof) {
	if err := h.provider.Adapter.Discard(ctx, proof); err != nil {
		h.auditSSO(ctx, r, id, "cleanup_failed")
	}
}

func (h ssoHandler) completeSSOLink(r *web.Request, intent ssoIntent, proof SSOProof) (int64, error) {
	s, provider := h.config.Security, h.provider.Adapter
	_, account, ok, err := h.securityAccount(r)
	if adminAdmissionStatus(err) == http.StatusForbidden {
		return 0, adminauth.ErrInvalid
	}
	if err != nil {
		return 0, err
	}
	if !ok || account != intent.Account || intent.ID == "" || intent.Expires <= date.Now(r).Unix() ||
		proof.ReturnPath != ssoIntentReturn(intent.ID) {
		return 0, adminauth.ErrInvalid
	}
	revalidate := func(ctx context.Context) error {
		if date.Now(ctx).Unix() >= intent.Expires {
			return adminauth.ErrInvalid
		}
		if err := h.checkLinkSession(ctx, r.Session().ID(), intent); err != nil {
			return err
		}
		if h.provider.social != nil {
			return nil
		}
		if err := provider.Check(ctx, proof); err != nil {
			if errors.Is(err, ErrSSOUnavailable) {
				return ErrSSOUnavailable
			}
			return adminauth.ErrInvalid
		}
		if h.config.AuthorizeSSO != nil {
			if err := h.config.AuthorizeSSO(ctx, proof); err != nil {
				if errors.Is(err, ErrSSOUnavailable) {
					return ErrSSOUnavailable
				}
				return adminauth.ErrInvalid
			}
		}
		return nil
	}
	err = adminauth.LinkSSO(r.Context(), s, account, intent.ID, h.provider.Key, proof.Issuer, proof.Subject, revalidate)
	if adminauth.IsDenied(err) {
		return 0, adminauth.ErrInvalid
	}
	return account.ID, err
}

func (h ssoHandler) checkLinkSession(ctx context.Context, id string, intent ssoIntent) error {
	current, err := adminauth.LockLinkSession(ctx, id)
	if err != nil {
		return err
	}
	saved, ok := current.Value[ssoIntent](h.intentKey())
	subject, _ := current.Value[string](session.UserIDKey)
	version, _ := current.Value[int64](adminVersionKey)
	if !ok || saved != intent || subject != strconv.FormatInt(intent.Account.ID, 10) || version != intent.Account.SecurityVersion {
		return adminauth.ErrInvalid
	}
	return nil
}

func (h ssoHandler) ssoAttemptForProof(r *web.Request, proof SSOProof) loginAttempt {
	if id, ok := strings.CutPrefix(proof.ReturnPath, "/?"+ssoLoginQuery+"="); ok {
		attempt := h.loadAttempt(r, id)
		if attempt.ID != "" && proof.ReturnPath == ssoLoginReturn(attempt.ID) {
			return attempt
		}
	}
	return loginAttempt{}
}

// Keep the provider's callback policy on its response, not on the document
// that needs to boot Flint's guest client.
func (h ssoHandler) ssoGuestFailure(r *web.Request, w *ssoResponse, notice ssoGuestNotice) *web.Response {
	if w.header.Get("Content-Security-Policy") == "" {
		return w.response(h.renderSSOGuestNotice(r, notice))
	}
	r.Session().Flash(h.noticeKey(), notice)
	target := h.ssoFormURL("", "", false)
	return w.response(Redirect(target)).WithHeader("Location", target)
}

func (h ssoHandler) renderSSOGuestNotice(r *web.Request, notice ssoGuestNotice) *web.Response {
	if notice.Status == http.StatusServiceUnavailable {
		title := providerText(GuestLanguage(r), "{provider} sign-in is unavailable", h.provider.Label)
		return authPage(r, title, map[string]any{
			viewMessage: "Try again later or choose another sign-in method.",
			viewLogin:   true, ssoAttemptField: notice.Attempt,
		}, notice.Status)
	}
	if notice.Status == http.StatusUnauthorized {
		return authPage(r, providerText(GuestLanguage(r), "{provider} MFA required", h.provider.Label), map[string]any{
			"SSOLabel": h.provider.Label, ssoProviderField: h.provider.Key,
			"SSODenied": true, "SSOSettings": h.provider.Adapter.FactorSettingsURL(),
			"SSORetryURL": h.ssoFormURL(notice.Attempt, notice.Link, true), viewLogin: true,
		}, notice.Status)
	}
	return authPage(r, providerText(GuestLanguage(r), "{provider} access denied", h.provider.Label), map[string]any{
		viewMessage: "Return to Flint to link an account or start a fresh sign-in.", viewLogin: true,
	}, notice.Status)
}

func (h ssoHandler) auditSSO(ctx context.Context, r *web.Request, id int64, outcome string) {
	if err := adminauth.Audit(ctx, id, "sso_login", outcome); err != nil {
		r.Report(errors.New("flint SSO audit failed"))
		return
	}
	adminauth.LogSecurity(ctx, "sso_login", outcome)
}

type ssoSession struct {
	SSOProof
	Provider, Epoch string
	Social          bool
}

func validateSSOSessionWithConfig(r *web.Request, cfg Config, id int64) (bool, error) {
	binding, ok := r.Session().Value[ssoSession](ssoSessionKey)
	if !ok {
		if cfg.SSOOnly() {
			return false, nil
		}
		return !r.Session().Exists(ssoSessionKey), nil
	}
	proof, valid, err := verifySSOProofWithPolicy(r, cfg.Providers, cfg.Security.MFA, cfg.AuthorizeSSO, id, binding)
	if valid {
		r.Session().Put(ssoSessionKey, proof)
	}
	return valid, err
}

func verifySSOProofWithPolicy(
	r *web.Request,
	providers Providers,
	policy MFAPolicy,
	authorize func(context.Context, SSOProof) error,
	id int64,
	binding ssoSession,
) (ssoSession, bool, error) {
	provider, ok := providers.lookup(binding.Provider)
	if !ok {
		return ssoSession{}, false, nil
	}
	active, err := adminauth.ActiveSSOEpoch(r.Context(), binding.Provider, binding.Epoch)
	if err != nil || !active {
		return ssoSession{}, false, err
	}
	if binding.Social || provider.social != nil {
		valid, err := provider.socialValid(r.Context(), binding, id)
		return binding, valid, err
	}
	p, err := provider.Adapter.Verify(r.Request)
	switch {
	case errors.Is(err, ErrSSOUnavailable):
		return ssoSession{}, false, err
	case err != nil:
		return ssoSession{}, false, nil //nolint:nilerr // Provider denial is ordinary unauthenticated state.
	}
	if p.Login != binding.Login || p.Issuer != binding.Issuer || p.Subject != binding.Subject ||
		policy == MFARequired && !p.MFA || !p.Deadline.IsZero() && !date.Now(r).Before(p.Deadline) {
		return ssoSession{}, false, nil
	}
	if authorize != nil {
		if err := authorize(r.Context(), p); err != nil {
			if errors.Is(err, ErrSSOUnavailable) {
				return ssoSession{}, false, err
			}
			return ssoSession{}, false, nil
		}
	}
	link, err := adminauth.FindSSOLink(r.Context(), p.Issuer, p.Subject)
	if db.IsNotFound(err) {
		return ssoSession{}, false, nil
	}
	if err == nil && link.AccountID == id && link.ProviderKey == binding.Provider {
		p.ReturnPath, p.Transient = "", nil
		binding.SSOProof = p
		return binding, true, nil
	}
	return ssoSession{}, false, err
}

func (h ssoHandler) startSSOLink(r *web.Request, account adminauth.Account, f securityForm) *web.Response {
	ssoOnly := h.config.SSOOnly()
	if !ssoOnly {
		if hasPwd, err := adminauth.HasPassword(r.Context(), account.ID); err == nil && !hasPwd {
			ssoOnly = true
		}
	}
	if ssoOnly {
		freshAt, _ := r.Session().Value[int64](adminauth.SSOFreshAtKey)
		if err := adminauth.AuthorizeFreshSSO(r.Context(), freshAt); err != nil {
			return h.accountFailure(r, account, err)
		}
	} else if err := adminauth.AuthorizeLink(r.Context(), h.config.Security, account, f.Current, f.Code); err != nil {
		return h.accountFailure(r, account, err)
	}
	intent := ssoIntent{ID: rand.Text(), Account: account, Expires: date.Now(r).Add(5 * time.Minute).Unix()}
	r.Session().Put(h.intentKey(), intent)
	return Redirect(h.ssoFormURL("", intent.ID, false))
}

// The SDK accepts only its root landing path. The query identifies the exact
// server-side intent and is never used as a response destination.
func ssoIntentReturn(id string) string {
	return "/?" + url.Values{"flint_sso_intent": {id}}.Encode()
}

func ssoSetupReturn(id string) string {
	return "/?" + url.Values{"flint_sso_setup": {id}}.Encode()
}

func ssoInviteReturn(id string) string {
	return "/?" + url.Values{"flint_sso_invite": {id}}.Encode()
}

func ssoLoginReturn(id string) string {
	return "/?" + url.Values{ssoLoginQuery: {id}}.Encode()
}
