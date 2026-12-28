package delegation

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.laravel.com/web"
	"golang.org/x/oauth2"

	"github.com/gratiflow/flint-go/resource"
)

const formType = "application/x-www-form-urlencoded"

var proofValue = regexp.MustCompile(`^[a-zA-Z0-9._~-]{43,128}$`)

func (h *routes) exchange(r *web.Request) *web.Response {
	return private(h.issue(r))
}

func invalidCode(err error) *web.Response {
	if errors.Is(err, ErrInvalidGrant) || errors.Is(err, resource.ErrForbidden) {
		return problem(http.StatusBadRequest, invalidGrant)
	}
	return failure(err)
}

func (h *routes) issue(r *web.Request) *web.Response {
	data, ok := body(r, formType)
	if !ok || len(r.Header.Values("Authorization")) != 0 {
		return failure(ErrInvalid)
	}
	q, ok := parameters(string(data))
	if !ok || q.Get("grant_type") != "authorization_code" || q.Get("client_secret") != "" ||
		!opaque(q.Get(authCode)) || !proofValue.MatchString(q.Get("code_verifier")) {
		return failure(ErrInvalid)
	}
	code := h.key(authCode, q.Get(authCode))
	in, err := h.ledger.Code(r.Context(), code, h.v.now())
	if err != nil {
		return invalidCode(err)
	}
	if !h.matches(in, q) {
		return invalidCode(ErrInvalidGrant)
	}
	grant, err := h.v.current(r.Context(), in.Grant)
	if err == nil && !slices.Equal(grant.Scopes, in.Grant.Scopes) {
		err = ErrInvalidGrant
	}
	if err != nil {
		// The client proved possession. A replay must still revoke an
		// earlier bearer when live rights have changed or are unavailable.
		return h.rejectExchange(r, code, err)
	}
	token := secret()
	now := h.v.now()
	ttl := h.v.cfg.TokenTTL
	issued, err := h.ledger.Exchange(r.Context(), code, h.key(tokenPurpose, token), now, now.Add(ttl))
	if r.Context().Err() != nil {
		return h.rejectExchange(r, code, r.Context().Err())
	}
	if err != nil {
		return invalidCode(err)
	}
	if !h.matches(issued, q) || issued.Grant.CredentialID != grant.CredentialID || issued.Grant.Owner != grant.Owner ||
		issued.Grant.Epoch != grant.Epoch || !slices.Equal(issued.Grant.Scopes, grant.Scopes) {
		return h.rejectExchange(r, code, ErrInvalidGrant)
	}
	return web.JSON(map[string]any{
		"access_token": token, "token_type": "Bearer",
		"expires_in": int64(ttl / time.Second), scopeParam: strings.Join(grant.Scopes, " "),
	})
}

func (h *routes) matches(in Intent, q url.Values) bool {
	return h.registered(in) && in.Grant.ClientID == q.Get(clientParam) && in.RedirectURI == q.Get(redirectParam) &&
		in.Challenge == oauth2.S256ChallengeFromVerifier(q.Get("code_verifier"))
}

func (h *routes) rejectExchange(r *web.Request, code string, err error) *web.Response {
	if closeErr := h.rejectCode(r.Context(), code); closeErr != nil {
		return failure(closeErr)
	}
	return invalidCode(err)
}
