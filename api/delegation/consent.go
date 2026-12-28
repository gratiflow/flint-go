package delegation

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

const (
	stateParam    = "state"
	promptPurpose = "prompt"
	maxBytes      = 32768
)

var stateValue = regexp.MustCompile(`^[\x21-\x7e]{8,1000}$`)

func private(res *web.Response) *web.Response {
	if res == nil {
		res = problem(http.StatusInternalServerError, "server_error")
	}
	res.WithHeader("Cache-Control", "private, no-store").WithHeader("Pragma", "no-cache").
		WithHeader("Referrer-Policy", "no-referrer").WithHeader("X-Frame-Options", "DENY")
	res.Header.Add("Content-Security-Policy", "frame-ancestors 'none'")
	return res
}

func problem(status int, reason string) *web.Response {
	return web.JSON(map[string]string{"error": reason}).WithStatus(status)
}

func failure(err error) *web.Response {
	switch {
	case errors.Is(err, ErrInvalidGrant), errors.Is(err, ErrInvalid):
		return problem(http.StatusBadRequest, invalidRequest)
	case errors.Is(err, api.ErrUnauthenticated), errors.Is(err, auth.ErrUnauthenticated):
		return problem(http.StatusUnauthorized, accessDenied)
	case errors.Is(err, resource.ErrForbidden):
		return problem(http.StatusForbidden, accessDenied)
	default:
		return problem(http.StatusInternalServerError, "server_error")
	}
}

type ownerHandler func(*web.Request, panel.Principal) *web.Response

func (h *routes) withOwner(next ownerHandler) web.Handler {
	return func(r *web.Request) *web.Response {
		owner, err := currentOwner(r, h.options)
		if err != nil {
			if r.Method == http.MethodGet && h.options.Login != nil &&
				(errors.Is(err, api.ErrUnauthenticated) || errors.Is(err, auth.ErrUnauthenticated)) {
				return private(h.options.Login(r))
			}
			return private(failure(err))
		}
		return private(next(r, owner))
	}
}

func parameters(raw string) (url.Values, bool) {
	if len(raw) > maxBytes {
		return nil, false
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	for k, v := range values {
		if k == "" || len(v) != 1 {
			return nil, false
		}
	}
	return values, true
}

func (h *routes) requestConsent(r *web.Request, owner panel.Principal) *web.Response {
	q, ok := parameters(r.URL.RawQuery)
	c := h.v.clients[q.Get(clientParam)]
	scopes := strings.Split(q.Get(scopeParam), " ")
	if !ok || c.ID == "" || q.Get("response_type") != authCode || !slices.Contains(c.RedirectURIs, q.Get(redirectParam)) ||
		!stateValue.MatchString(q.Get(stateParam)) || q.Get("code_challenge_method") != challengeMethod ||
		!opaque(q.Get("code_challenge")) || !scopesValid(scopes) {
		return failure(ErrInvalid)
	}
	cfg := h.v.cfg
	rights, err := cfg.Rights(r.Context(), owner)
	if err != nil {
		return failure(err)
	}
	if !identifier(rights.Epoch) || len(effective(scopes, c, rights)) != len(scopes) {
		return failure(resource.ErrForbidden)
	}
	grant := Grant{
		Issuer: cfg.Issuer, Audience: cfg.Audience, ClientID: c.ID, CredentialID: secret(), Owner: owner,
		Epoch: rights.Epoch, Scopes: scopes, ExpiresAt: h.v.now().Add(cfg.ConsentTTL),
	}
	in := Intent{
		Grant: grant, RedirectURI: q.Get(redirectParam), State: q.Get(stateParam),
		Challenge: q.Get("code_challenge"), Registration: registration(c),
	}
	id := secret()
	if err = h.ledger.Begin(r.Context(), h.key(promptPurpose, id), in); err != nil {
		return failure(err)
	}
	prompt := Prompt{RequestID: id, ClientID: c.ID, Name: c.Name, Audience: cfg.Audience, Scopes: slices.Clone(scopes)}
	if h.options.Render != nil {
		return h.options.Render(r, prompt)
	}
	return web.JSON(prompt)
}

func body(r *web.Request, format string) ([]byte, bool) {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != format || r.URL.RawQuery != "" || r.Body == nil || len(r.Header.Values("Content-Type")) != 1 {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	return data, err == nil && len(data) <= maxBytes
}

func readDecision(r *web.Request, target any) bool {
	data, ok := body(r, "application/json")
	return ok && json.Unmarshal(data, target, json.RejectUnknownMembers(true)) == nil
}

type choice struct {
	ID    string `json:"requestId"`
	Allow *bool  `json:"allow"`
}

// A top-level HTML form lets the browser follow the 303 to a different
// origin. The web stack verifies _token or the same-origin request first.
func readChoice(r *web.Request) choice {
	var decision choice
	if data, ok := body(r, formType); ok {
		q, valid := parameters(string(data))
		if !valid || (q.Get("allow") != "true" && q.Get("allow") != "false") {
			return choice{}
		}
		q.Del("_token")
		if len(q) != 2 {
			return choice{}
		}
		allow := q.Get("allow") == "true"
		return choice{ID: q.Get("requestId"), Allow: &allow}
	}
	if !readDecision(r, &decision) {
		return choice{}
	}
	return decision
}

func (h *routes) decide(r *web.Request, owner panel.Principal) *web.Response {
	decision := readChoice(r)
	if !opaque(decision.ID) || decision.Allow == nil {
		return failure(ErrInvalid)
	}
	var code, key string
	if *decision.Allow {
		code = secret()
		key = h.key(authCode, code)
	}
	now := h.v.now()
	in, err := h.ledger.Decide(r.Context(), h.key(promptPurpose, decision.ID), owner, key, now, now.Add(h.v.cfg.CodeTTL))
	if err != nil {
		return failure(err)
	}
	approved := false
	if !h.registered(in) || in.Grant.Owner != owner {
		err = ErrInvalid
	} else if key != "" {
		approved, err = h.completeConsent(r.Context(), in.Grant)
	}
	if !approved && key != "" {
		if closeErr := h.rejectCode(r.Context(), key); closeErr != nil {
			return failure(closeErr)
		}
		code = ""
	}
	if err != nil {
		return failure(err)
	}
	return redirect(in, code)
}

// Only cleanup may outlive a canceled request. Keep the host database
// context and bound the wait even when the caller has disconnected.
func (h *routes) rejectCode(ctx context.Context, key string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return h.ledger.RejectCode(cleanup, key)
}

func (h *routes) completeConsent(ctx context.Context, original Grant) (bool, error) {
	granted := func() (bool, error) {
		grant, err := h.v.current(ctx, original)
		if errors.Is(err, ErrInvalidGrant) || errors.Is(err, resource.ErrForbidden) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if err = ctx.Err(); err != nil {
			return false, err
		}
		return slices.Equal(original.Scopes, grant.Scopes), nil
	}
	ok, err := granted()
	enroll := h.v.cfg.OnConsent
	if !ok || enroll == nil {
		return ok, err
	}
	grant := original
	grant.Scopes = slices.Clone(original.Scopes)
	if err = enroll(ctx, grant); err != nil {
		return false, err
	}
	return granted()
}

func redirect(in Intent, code string) *web.Response {
	q := url.Values{stateParam: {in.State}, "iss": {in.Grant.Issuer}}
	if code == "" {
		q.Set("error", accessDenied)
	} else {
		q.Set(authCode, code)
	}
	sep := "?"
	if strings.Contains(in.RedirectURI, "?") {
		sep = "&"
	}
	return web.Redirect(in.RedirectURI + sep + q.Encode()).WithStatus(http.StatusSeeOther)
}

type connection struct {
	ClientID  string    `json:"clientId"`
	Name      string    `json:"name"`
	Scopes    []string  `json:"scopes"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (h *routes) currentGrants(ctx context.Context, owner panel.Principal) ([]Grant, error) {
	cfg := h.v.cfg
	if store, ok := h.ledger.(*Store); ok {
		return store.grants(ctx, cfg.Issuer, cfg.Audience, owner, h.v.now(), h.registered)
	}
	return h.ledger.Grants(ctx, cfg.Issuer, cfg.Audience, owner, h.v.now())
}

func (h *routes) connections(r *web.Request, owner panel.Principal) *web.Response {
	cfg := h.v.cfg
	grants, err := h.currentGrants(r.Context(), owner)
	if err != nil {
		return failure(err)
	}
	rights, err := cfg.Rights(r.Context(), owner)
	if err != nil {
		return failure(err)
	}
	if !identifier(rights.Epoch) {
		return failure(resource.ErrForbidden)
	}
	out := make([]connection, 0, len(grants))
	for _, g := range grants {
		if g.Owner != owner || g.Issuer != cfg.Issuer || g.Audience != cfg.Audience {
			return failure(ErrInvalidGrant)
		}
		client, active := h.v.clients[g.ClientID]
		if !active || g.Epoch != rights.Epoch || !h.v.now().Before(g.ExpiresAt) {
			continue
		}
		if scopes := effective(g.Scopes, client, rights); len(scopes) > 0 {
			out = append(out, connection{g.ClientID, client.Name, scopes, g.ExpiresAt})
		}
	}
	return web.JSON(map[string][]connection{"connections": out})
}

func (h *routes) revoke(r *web.Request, owner panel.Principal) *web.Response {
	var input struct {
		ClientID string `json:"clientId"`
	}
	if !readDecision(r, &input) {
		return failure(ErrInvalid)
	}
	if err := h.Revoke(r.Context(), owner, input.ClientID); err != nil {
		return failure(err)
	}
	return web.NoContent()
}
