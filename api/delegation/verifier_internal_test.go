package delegation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

func localConfig() Config {
	return Config{Issuer: "https://login.example", Audience: "catalog", Clients: []Client{{
		ID: "client", Name: "Example", RedirectURIs: []string{"https://app.example/callback"}, Scopes: []string{"read", "write"},
	}}, Rights: func(context.Context, panel.Principal) (Rights, error) {
		return Rights{Epoch: "original", Scopes: []string{"read"}}, nil
	}}
}

func TestInvalidIssuerAndRegistration(t *testing.T) {
	store, err := NewStore("")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.Rights = nil },
		func(c *Config) { c.Clients = nil },
		func(c *Config) { c.Audience = "" },
		func(c *Config) { c.Issuer = "http://local.example" },
		func(c *Config) { c.Issuer += "?issuer=foo" },
		func(c *Config) { c.Clients = append(c.Clients, c.Clients[0]) },
		func(c *Config) { c.Clients[0].Scopes = []string{"read", "read"} },
		func(c *Config) { c.Clients[0].RedirectURIs = nil },
		func(c *Config) { c.CodeTTL = 11 * time.Minute },
		func(c *Config) { c.TokenTTL = -1 },
	} {
		cfg := localConfig()
		change(&cfg)
		if _, err = NewServer(cfg, store); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid server options")
		}
	}
	for _, raw := range []string{"https://app.example/return?tenant=4", "http://127.0.0.1:8070/", "http://[::1]/"} {
		if !validRedirect(raw) {
			t.Error(raw)
		}
	}
	for _, raw := range []string{
		"http://[::1%25eth0]/", "https://[fe80::1%25eth0]/",
		"https://app.example#", "http://app.example", "//example.org", "https://user@app.example",
		"https://app.example?%63ode=inside", "https://app.example?iss", "https://app.example?state=inside",
	} {
		if validRedirect(raw) {
			t.Error(raw)
		}
	}
}

func TestDelegatedVerifierNarrowingAndAccountLifecycle(t *testing.T) {
	cfg := localConfig()
	owner := panel.Principal{Namespace: panel.AdminNamespace, Subject: "41"}
	grant := Grant{
		Issuer: cfg.Issuer, Audience: cfg.Audience, ClientID: "client", CredentialID: "grant", Owner: owner,
		Scopes: []string{"read", "write", "unknown"}, ExpiresAt: time.Now().Add(time.Hour), Epoch: "original",
	}
	rights := Rights{Epoch: "original", Scopes: []string{"read", "unknown"}}
	var offline error
	cfg.Rights = func(context.Context, panel.Principal) (Rights, error) { return rights, offline }
	v, err := NewVerifier(cfg, func(context.Context, string) (Grant, error) { return grant, nil })
	if err != nil {
		t.Fatal(err)
	}
	cfg.Clients[0].Scopes[0] = "unknown"
	r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	r.Header.Set("Authorization", "Bearer approved")
	id, err := v.Authenticate(r)
	if err != nil || id.Principal != owner || id.ApplicationID != "client" || !slices.Equal(id.Scopes, []string{"read"}) ||
		id.CredentialID != Identity(grant).CredentialID || len(grant.Scopes) != 3 {
		t.Fatal("identity or scopes changed", err)
	}
	check := func(want error) {
		t.Helper()
		if result, authErr := v.Authenticate(r); !errors.Is(authErr, want) || result.Principal.Valid() {
			t.Fatalf("accepted invalid delegated access or wrong error %v, want %v", authErr, want)
		}
	}
	offline = errors.New("rights unavailable")
	check(offline)
	offline = nil
	rights.Scopes = nil
	check(resource.ErrForbidden)
	rights.Scopes = []string{"read"}
	rights.Epoch = "replacement"
	check(api.ErrUnauthenticated)
	rights.Epoch = "original"
	grant.Issuer = "https://other.example"
	check(api.ErrUnauthenticated)
	grant.Issuer = cfg.Issuer
	grant.Audience = "elsewhere"
	check(api.ErrUnauthenticated)
	grant.Audience = cfg.Audience
	for _, header := range []string{"", "Basic client", "Bearer raw invalid", "Bearer " + strings.Repeat("z", 8193)} {
		r.Header.Set("Authorization", header)
		check(api.ErrUnauthenticated)
	}
	r.Header.Set("Authorization", "Bearer approved")
	r.Header.Add("Authorization", "Bearer approved")
	check(api.ErrUnauthenticated)
}

func TestPreservesHostContentPolicy(t *testing.T) {
	const header = "Content-Security-Policy"
	const scripts = "default-src 'self'"
	for _, r := range []*web.Response{web.JSON(Prompt{}), web.Redirect("/login")} {
		headers := private(r.WithHeader(header, scripts)).Header
		if !slices.Equal(headers.Values(header), []string{scripts, "frame-ancestors 'none'"}) {
			t.Fatalf("lost application protection: %v", headers)
		}
	}
}

func TestMalformedQueriesAndDecisions(t *testing.T) {
	for _, raw := range []string{"scope=read&scope=write", "a=%xy", "=empty", strings.Repeat("z", maxBytes+1)} {
		if _, ok := parameters(raw); ok {
			t.Error("invalid parameters accepted")
		}
	}
	for _, data := range []string{
		`{"requestId":"id","allow":true,"allow":false}`, `{"requestId":"id","allow":true,"scope":"extra"}`,
		`{"requestId":"id","allow":true} {}`, `{"requestId":"id"}`,
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if readChoice(web.NewRequest(req)).Allow != nil {
			t.Error("invalid decision accepted")
		}
	}
}

type consentLedger struct {
	Ledger
	in       Intent
	grants   []Grant
	closed   string
	closeErr error
}

func (s *consentLedger) Decide(_ context.Context, _ string, _ panel.Principal, _ string, _, _ time.Time) (Intent, error) {
	return s.in, nil
}

func (s *consentLedger) RejectCode(_ context.Context, key string) error {
	s.closed = key
	return s.closeErr
}

func (s *consentLedger) Grants(context.Context, string, string, panel.Principal, time.Time) ([]Grant, error) {
	return s.grants, nil
}

func TestConsentCleanupAndCurrentConnections(t *testing.T) {
	t.Parallel()
	cfg := localConfig()
	owner := panel.Principal{Namespace: "staff", Subject: "1"}
	g := Grant{
		Owner: owner, ClientID: "client", CredentialID: "key", Issuer: cfg.Issuer, Audience: cfg.Audience,
		Epoch: "original", Scopes: []string{"read", "write"}, ExpiresAt: time.Now().Add(time.Hour),
	}
	removed := g
	removed.ClientID = "removed"
	ledger := &consentLedger{in: Intent{Grant: g}, grants: []Grant{g, removed}, closeErr: errors.New("store offline")}
	server, err := NewServer(cfg, ledger)
	if err != nil {
		t.Fatal(err)
	}
	h := routes{Server: server}
	r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/oauth/connections", nil))
	res := h.connections(r, owner)
	if body := string(res.Body); strings.Contains(body, "removed") || !strings.Contains(body, `"scopes":["read"]`) {
		t.Fatalf("connections: %s", body)
	}
	body := `{"requestId":"` + secret() + `","allow":true}`
	r = web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/oauth/authorize", strings.NewReader(body)))
	r.Header.Set("Content-Type", "application/json")
	res = h.decide(r, owner)
	if ledger.closed == "" || res.Status != http.StatusInternalServerError || res.Header.Get("Location") != "" {
		t.Fatalf("failed cleanup should stop confirmation, status %d", res.Status)
	}
}
