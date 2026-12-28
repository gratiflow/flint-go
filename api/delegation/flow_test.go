//go:build !flintfast

package delegation_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com/db"
	"golang.org/x/oauth2"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/delegation"
	"github.com/gratiflow/flint-go/api/settings"
	"github.com/gratiflow/flint-go/resource"
)

type attempt struct {
	host      *flowHost
	client    oauth2.Config
	verifier  string
	state     string
	requestID string
}

func (h *flowHost) start(id string) attempt {
	return attempt{
		host: h, verifier: oauth2.GenerateVerifier(), state: oauth2.GenerateVerifier(),
		client: oauth2.Config{
			ClientID: id, RedirectURL: "https://" + id + ".example.test/callback", Scopes: []string{flowScope},
			Endpoint: oauth2.Endpoint{
				AuthURL: h.server.URL + "/oauth/authorize", TokenURL: h.server.URL + "/oauth/token",
				AuthStyle: oauth2.AuthStyleInParams,
			},
		},
	}
}

func (a attempt) path() string {
	raw := a.client.AuthCodeURL(a.state, oauth2.S256ChallengeOption(a.verifier))
	return strings.TrimPrefix(raw, a.host.server.URL)
}

func (h *flowHost) prompt(t *testing.T, id string) attempt {
	t.Helper()
	a := h.start(id)
	header, data := h.request(t, a.path(), nil, http.StatusOK)
	if !strings.Contains(header.Get("Cache-Control"), "no-store") || header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("consent prompt may be cached or used as a referrer")
	}
	var p delegation.Prompt
	if err := json.Unmarshal(data, &p, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	if p.RequestID == "" || p.ClientID != id || p.Name != "App "+id || p.Audience != "library" ||
		!slices.Equal(p.Scopes, a.client.Scopes) {
		t.Fatal("unexpected consent prompt")
	}
	a.requestID = p.RequestID
	return a
}

func (a attempt) decision(allow bool) map[string]any {
	return map[string]any{"requestId": a.requestID, "allow": allow}
}

func (a attempt) decide(t *testing.T, allow bool) url.Values {
	t.Helper()
	header, _ := a.host.request(t, "/oauth/authorize", a.decision(allow), http.StatusSeeOther)
	return a.redirect(t, header)
}

func (a attempt) redirect(t *testing.T, header http.Header) url.Values {
	t.Helper()
	redirect, err := url.Parse(header.Get("Location"))
	if err != nil {
		t.Fatal("invalid consent redirect")
	}
	q := redirect.Query()
	redirect.RawQuery = ""
	if !strings.Contains(header.Get("Cache-Control"), "no-store") || q.Has("access_token") {
		t.Fatal("consent redirect must be private and carry no bearer")
	}
	if redirect.String() != a.client.RedirectURL || q.Get("state") != a.state || q.Get("iss") != a.host.server.URL {
		t.Fatal("redirect did not match the registered client, state and issuer")
	}
	return q
}

func (a attempt) approve(t *testing.T) string {
	t.Helper()
	q := a.decide(t, true)
	if q.Get("code") == "" || q.Has("error") {
		t.Fatal("consent did not produce an authorization code")
	}
	return q.Get("code")
}

func (a attempt) exchange(ctx context.Context, code string) (*oauth2.Token, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, a.host.server.Client())
	return a.client.Exchange(ctx, code, oauth2.VerifierOption(a.verifier))
}

func (a attempt) issue(t *testing.T, code string) string {
	t.Helper()
	token, err := a.exchange(t.Context(), code)
	if err != nil {
		t.Fatal(err)
	}
	if !token.Valid() || token.Type() != "Bearer" || token.RefreshToken != "" ||
		token.ExpiresIn != int64(flowTokenTTL/time.Second) {
		t.Fatal("invalid bearer or advertised lifetime")
	}
	return token.AccessToken
}

func (a attempt) rejected(t *testing.T, code string) {
	t.Helper()
	token, err := a.exchange(t.Context(), code)
	var oauthErr *oauth2.RetrieveError
	if token != nil || !errors.As(err, &oauthErr) || oauthErr.Response.StatusCode != http.StatusBadRequest ||
		oauthErr.ErrorCode != "invalid_grant" {
		t.Fatal("expected invalid_grant without a token")
	}
}

func (h *flowHost) connections(t *testing.T, want ...string) {
	t.Helper()
	_, data := h.request(t, "/oauth/connections", nil, http.StatusOK)
	var result struct {
		Connections []struct {
			ClientID  string    `json:"clientId"`
			Name      string    `json:"name"`
			Scopes    []string  `json:"scopes"`
			ExpiresAt time.Time `json:"expiresAt"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(data, &result, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	if result.Connections == nil {
		t.Fatal("missing connections list")
	}
	ids := make([]string, 0, len(result.Connections))
	for _, app := range result.Connections {
		if app.Name != "App "+app.ClientID || !app.ExpiresAt.After(h.now()) {
			t.Fatal("invalid connection metadata")
		}
		if !slices.Equal(app.Scopes, []string{flowScope}) {
			t.Fatal("connection exceeded the scope approved by the owner")
		}
		ids = append(ids, app.ClientID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, want) {
		t.Fatalf("connected applications %v, want %v", ids, want)
	}
}

func TestConsentDenialAndLivePermissions(t *testing.T) {
	h := newFlowHost(t)
	a := h.prompt(t, "reader")
	h.csrf = ""
	header, _ := h.request(t, "/oauth/authorize", a.decision(true), http.StatusForbidden)
	if header.Get("X-CSRF-Error") != "token-mismatch" {
		t.Fatal("consent must run under the host CSRF middleware")
	}
	h.refreshCSRF(t)
	if q := a.decide(t, false); q.Get("error") != "access_denied" || q.Has("code") {
		t.Fatal("denial must not issue a code")
	}
	h.request(t, "/oauth/authorize", a.decision(true), http.StatusBadRequest)

	a = h.prompt(t, "reader")
	flowSQL(t, h.app.Context(t.Context()), "UPDATE flow_users SET can_read = 0")
	if q := a.decide(t, true); q.Get("error") != "access_denied" || q.Has("code") {
		t.Fatal("owner lost access before consent")
	}
	h.request(t, h.start("reader").path(), nil, http.StatusForbidden)
	h.noPendingCodes(t)
	h.connections(t)
}

func TestConsentCodeBindingAndReplay(t *testing.T) {
	h := newFlowHost(t)
	a := h.start("reader")
	h.request(t, strings.Replace(a.path(), "code_challenge_method=S256", "code_challenge_method=plain", 1),
		nil, http.StatusBadRequest)
	a.client.RedirectURL += "/other"
	header, _ := h.request(t, a.path(), nil, http.StatusBadRequest)
	if header.Get("Location") != "" {
		t.Fatal("unregistered callback must not receive a redirect")
	}

	a = h.prompt(t, "reader")
	code := a.approve(t)
	wrong := a
	wrong.verifier = oauth2.GenerateVerifier()
	wrong.rejected(t, code)
	a = h.prompt(t, "reader")
	code = a.approve(t)
	wrong = h.start("archive")
	wrong.verifier = a.verifier
	wrong.rejected(t, code)

	a = h.prompt(t, "reader")
	code = a.approve(t)
	h.request(t, "/oauth/authorize", a.decision(true), http.StatusBadRequest)
	token := a.issue(t, code)
	app := flowAPI(t, h.dsn, h.server.URL, h.now)
	app.WithToken(token).GetJSON("/api/books").AssertOK()
	a.rejected(t, code)
	app.WithToken(token).GetJSON("/api/books").AssertUnauthorized()
	h.connections(t)
}

func TestVerifiedCodeCannotSurvivePermissionLoss(t *testing.T) {
	h := newFlowHost(t)
	first := h.prompt(t, "reader")
	code := first.approve(t)
	token := first.issue(t, code)
	second := h.prompt(t, "reader")
	pending := second.approve(t)
	app := flowAPI(t, h.dsn, h.server.URL, h.now).WithToken(token)
	app.GetJSON("/api/books").AssertOK()
	flowSQL(t, h.app.Context(t.Context()), "UPDATE flow_users SET can_read = 0")
	first.rejected(t, code)
	second.rejected(t, pending)
	flowSQL(t, h.app.Context(t.Context()), "UPDATE flow_users SET can_read = 1")
	app.GetJSON("/api/books").AssertUnauthorized()
	second.rejected(t, pending)
	h.connections(t)
}

func TestConsentAndGrantExpiry(t *testing.T) {
	h := newFlowHost(t)
	a := h.prompt(t, "reader")
	h.clock.Add(int64(flowConsentTTL / time.Second))
	h.request(t, "/oauth/authorize", a.decision(true), http.StatusBadRequest)
	a = h.prompt(t, "reader")
	code := a.approve(t)
	h.clock.Add(int64(flowCodeTTL / time.Second))
	a.rejected(t, code)
	a = h.prompt(t, "reader")
	raw := a.issue(t, a.approve(t))
	app := flowAPI(t, h.dsn, h.server.URL, h.now)
	h.clock.Add(int64(flowTokenTTL/time.Second) - 1)
	app.WithToken(raw).GetJSON("/api/books").AssertOK()
	h.clock.Add(1)
	app.WithToken(raw).GetJSON("/api/books").AssertUnauthorized()
	h.connections(t)
}

func TestConsentAndRevocationBelongToTheOwner(t *testing.T) {
	h := newFlowHost(t)
	owner, csrf := h.browser, h.csrf
	active := h.prompt(t, "reader")
	token := active.issue(t, active.approve(t))
	pending := h.prompt(t, "reader")

	h.signIn(t, "peer@example.test")
	h.connections(t)
	h.request(t, "/oauth/authorize", pending.decision(true), http.StatusBadRequest)
	peer := h.prompt(t, "reader")
	peer.issue(t, peer.approve(t))
	h.connections(t, "reader")
	h.request(t, "/oauth/revoke", map[string]string{"clientId": "reader"}, http.StatusNoContent)
	h.connections(t)

	h.browser, h.csrf = owner, csrf
	h.connections(t, "reader")
	pending.approve(t)
	flowAPI(t, h.dsn, h.server.URL, h.now).WithToken(token).GetJSON("/api/books").AssertOK()
}

func TestConsentFormEnrollsTheIssuedCredential(t *testing.T) {
	cfg := flowResources(nil)
	manager, err := settings.New(settings.Config{
		Publications: cfg.Publications, Editable: map[string][]string{"books": {settings.List}},
		Authorize: func(ctx context.Context, _ resource.Operation) error {
			owner, ok := flint.PrincipalFrom(ctx)
			if !ok || owner.Namespace != "laravel" || owner.Subject != "1" {
				return resource.ErrForbidden
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := flowWithEnrollment(t, func(ctx context.Context, grant delegation.Grant) error {
		id := delegation.Identity(grant)
		id.Restrictions = &api.Restrictions{Fields: map[api.Operation][]string{api.List: {"id"}}}
		return manager.Enroll(flint.WithPrincipal(ctx, grant.Owner), "books", id)
	})
	ctx := h.app.Context(t.Context())
	if err := manager.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	a := h.prompt(t, "reader")
	form := url.Values{"requestId": {a.requestID}, "allow": {"true", "false"}, "_token": {h.csrf}}
	h.request(t, "/oauth/authorize", form, http.StatusBadRequest)
	form.Set("allow", "true")
	header, _ := h.request(t, "/oauth/authorize", form, http.StatusSeeOther)
	token := a.issue(t, a.redirect(t, header).Get("code"))
	verifier, _ := flowServer(t, h.server.URL, h.now, nil)
	cfg.Publications[0].Authenticate = verifier.Authenticate
	cfg.Settings, cfg.Grant = manager.Settings, manager.Grant
	app := startFlowAPI(t, h.dsn, cfg)
	app.WithToken(token).GetJSON("/api/books").AssertOK().
		AssertJSONPath("items.0.id", "1").AssertJSONMissingPath("items.0.name")
}

func TestConsentEnrollmentFailureConsumesPrompt(t *testing.T) {
	var calls atomic.Int32
	h := flowWithEnrollment(t, func(context.Context, delegation.Grant) error {
		calls.Add(1)
		return errors.New("enrollment unavailable")
	})
	a := h.prompt(t, "reader")
	form := url.Values{"requestId": {a.requestID}, "allow": {"false"}, "_token": {h.csrf}}
	header, _ := h.request(t, "/oauth/authorize", form, http.StatusSeeOther)
	if q := a.redirect(t, header); q.Get("error") != "access_denied" || q.Has("code") || calls.Load() != 0 {
		t.Fatal("denial must skip enrollment")
	}
	a = h.prompt(t, "reader")
	form.Set("requestId", a.requestID)
	form.Set("allow", "true")
	header, _ = h.request(t, "/oauth/authorize", form, http.StatusInternalServerError)
	if header.Get("Location") != "" {
		t.Fatal("enrollment failure must not redirect")
	}
	h.request(t, "/oauth/authorize", a.decision(true), http.StatusBadRequest)
	if calls.Load() != 1 {
		t.Fatal("enrollment must be attempted exactly once")
	}
	h.noPendingCodes(t)
	h.connections(t)
}

func (h *flowHost) noPendingCodes(t *testing.T) {
	t.Helper()
	ctx := h.app.Context(t.Context())
	if pending, err := db.Table("flow_oauth_intents").WhereEq("stage", "code").Exists(ctx); err != nil || pending {
		t.Fatalf("code still pending=%v: %v", pending, err)
	}
}

func TestConsentEnrollmentExpiresDuringCallback(t *testing.T) {
	var h *flowHost
	h = flowWithEnrollment(t, func(context.Context, delegation.Grant) error {
		h.clock.Add(int64(flowCodeTTL / time.Second))
		return nil
	})
	a := h.prompt(t, "reader")
	header, _ := h.request(t, "/oauth/authorize", a.decision(true), http.StatusSeeOther)
	if q := a.redirect(t, header); q.Get("error") != "access_denied" || q.Has("code") {
		t.Fatal("returned expired code")
	}
	h.noPendingCodes(t)
}

func TestConfirmedReplayUntilTokenExpiry(t *testing.T) {
	h := newFlowHost(t)
	first := h.prompt(t, "reader")
	code := first.approve(t)
	token := first.issue(t, code)
	second := h.prompt(t, "reader")
	other := second.issue(t, second.approve(t))
	app := flowAPI(t, h.dsn, h.server.URL, h.now)
	h.clock.Add(int64(flowCodeTTL / time.Second))
	wrong := first
	wrong.verifier = oauth2.GenerateVerifier()
	wrong.rejected(t, code)
	h.connections(t, "reader", "reader")
	app.WithToken(token).GetJSON("/api/books").AssertOK()
	first.rejected(t, code)
	app.WithToken(token).GetJSON("/api/books").AssertUnauthorized()
	app.WithToken(other).GetJSON("/api/books").AssertOK()
	h.connections(t, "reader")
	flowSQL(t, h.app.Context(t.Context()), "UPDATE flow_users SET can_read = 0")
	h.connections(t)
}

func TestConsentChangesDuringEnrollment(t *testing.T) {
	var calls atomic.Int32
	h := flowWithEnrollment(t, func(ctx context.Context, _ delegation.Grant) error {
		calls.Add(1)
		_, err := db.Exec(ctx, "UPDATE flow_users SET can_read = 0")
		return err
	})
	a := h.prompt(t, "reader")
	if q := a.decide(t, true); q.Get("error") != "access_denied" || q.Has("code") || calls.Load() != 1 {
		t.Fatal("enrollment must not override withdrawn consent")
	}
	h.noPendingCodes(t)
}
