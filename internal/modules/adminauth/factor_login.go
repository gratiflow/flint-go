package adminauth

import (
	"net/http"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
)

// RejectNonDocumentPost guards factor actions in both account modes before
// consuming a proof or invalidating existing credentials.
func RejectNonDocumentPost(r *web.Request) *web.Response {
	if r.Header.Get("X-Inertia") != "" {
		return web.Abort(http.StatusBadRequest).WithHeader("Cache-Control", "private, no-store")
	}
	if r.ExpectsJSON() {
		return web.Abort(http.StatusNotAcceptable).WithHeader("Cache-Control", "private, no-store")
	}
	return nil
}

func recoveryCodesPage(r *web.Request, codes []string, target string) *web.Response {
	return guestAuthPage(r, guestSecurity, map[string]any{
		"Codes": codes, viewContinue: target,
	}, "Save your recovery codes", http.StatusOK, true)
}

func (h *Handler) ownerRecoveryAvailable(r *web.Request, a adminauth.Account) bool {
	s := h.config.Security
	_, matches := adminauth.RecoveryProof(s, a, s.RecoveryToken)
	return matches && h.recoveryAvailable(r)
}

func (h *Handler) completeFactorLogin(r *web.Request, p pendingFactor, code string) *web.Response {
	lost := p.Social == nil && r.URL.Query().Get("recovery") == "1"
	if lost && len(code) != adminauth.RecoveryCodeLength {
		code = ""
	}
	if err := adminauth.CompleteLogin(r.Context(), p.Account, h.config.Security, p.ID, code); err != nil {
		return h.factorFailure(r, p, err)
	}
	target := h.finishLogin(r, p.Account, true, p.Remember, p.ReturnAttempt)
	switch {
	case p.Social != nil:
		r.Session().Put(ssoSessionKey, *p.Social)
	case len(code) == adminauth.RecoveryCodeLength:
		if pending, ok := pendingEmail(r); ok {
			pending.RecoveryLogin, pending.LostPhone = true, lost
			r.Session().Put(emailPendingKey, pending)
		} else {
			target = h.afterRecoveryLogin(r, p.Account, lost, target)
		}
	}
	return Redirect(target)
}

func (h *Handler) afterRecoveryLogin(r *web.Request, a adminauth.Account, lost bool, target string) string {
	adminauth.RememberRecoveryLogin(r, a)
	if lost {
		return h.authPath("account") + "?section=security"
	}
	return target
}
