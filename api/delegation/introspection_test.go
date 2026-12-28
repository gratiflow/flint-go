package delegation_test

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api/delegation"
)

type introspectionHTTP func(*http.Request) (*http.Response, error)

func (f introspectionHTTP) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return f(r)
}

const activeResponse = `{
	"active":true, "iss":"https://issuer.test", "aud":["other","books"],
	"scope":"read write", "token_type":"Bearer", "exp":4102444800,
	"client_id":"reader", "jti":"device-1", "sub":"9", "generation":"issued"
}`

func introspectionConfig(transport http.RoundTripper) delegation.IntrospectionConfig {
	return delegation.IntrospectionConfig{
		Endpoint: "https://issuer.test/check", ClientID: "resource:id", ClientSecret: "a+b &c",
		Issuer: "https://issuer.test", Audience: "books", Transport: transport,
		Resolve: func(_ context.Context, c delegation.IntrospectionClaims) (delegation.IntrospectionIdentity, error) {
			var epoch string
			if json.Unmarshal(c.Extra["generation"], &epoch) != nil {
				return delegation.IntrospectionIdentity{}, delegation.ErrInvalidGrant
			}
			return delegation.IntrospectionIdentity{
				Owner: flint.Principal{Namespace: "members", Subject: c.Subject}, Epoch: epoch,
			}, nil
		},
	}
}

func introspectionProvider(t *testing.T, cfg delegation.IntrospectionConfig) delegation.Provider {
	t.Helper()
	p, err := delegation.NewIntrospection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func correctIntrospectionCredentials(r *http.Request) bool {
	cfg := introspectionConfig(nil)
	client, secret, ok := r.BasicAuth()
	return ok && client == url.QueryEscape(cfg.ClientID) && secret == url.QueryEscape(cfg.ClientSecret)
}

func introspectionReply(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)),
		Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}},
	}
}

func TestIntrospectionConfiguration(t *testing.T) {
	for _, change := range []func(*delegation.IntrospectionConfig){
		func(c *delegation.IntrospectionConfig) { c.Endpoint = "http://issuer.test/check" },
		func(c *delegation.IntrospectionConfig) { c.Endpoint = "https://user@issuer.test/check" },
		func(c *delegation.IntrospectionConfig) { c.Endpoint += "#fragment" },
		func(c *delegation.IntrospectionConfig) { c.ClientID = "" },
		func(c *delegation.IntrospectionConfig) { c.ClientSecret = "" },
		func(c *delegation.IntrospectionConfig) { c.Timeout = -time.Second },
		func(c *delegation.IntrospectionConfig) { c.Issuer = "https://" },
		func(c *delegation.IntrospectionConfig) { c.Audience = "" },
		func(c *delegation.IntrospectionConfig) { c.Resolve = nil },
	} {
		cfg := introspectionConfig(nil)
		change(&cfg)
		if p, err := delegation.NewIntrospection(cfg); p != nil || !errors.Is(err, delegation.ErrInvalid) {
			t.Fatalf("invalid introspection configuration accepted, got %v", err)
		}
	}
}

func TestIntrospectionRequestAndMapping(t *testing.T) {
	token := rand.Text() + "+value/=="
	cfg := introspectionConfig(introspectionHTTP(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.String() != "https://issuer.test/check" ||
			r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.Header.Get("Accept") != "application/json" {
			t.Fatal("unexpected introspection request")
		}
		if !correctIntrospectionCredentials(r) {
			t.Fatal("missing form-encoded Basic authentication")
		}
		if r.ParseForm() != nil || len(r.PostForm) != 2 || r.PostForm.Get("token") != token ||
			r.PostForm.Get("token_type_hint") != "access_token" {
			t.Fatal("unexpected introspection form")
		}
		if d, ok := r.Context().Deadline(); !ok || time.Until(d) > 5*time.Second {
			t.Fatal("missing default deadline")
		}
		return introspectionReply(activeResponse), nil
	}))
	g, err := introspectionProvider(t, cfg)(t.Context(), token)
	if err != nil || g.Owner != (flint.Principal{Namespace: "members", Subject: "9"}) || g.Epoch != "issued" ||
		g.ClientID != "reader" || g.CredentialID != "device-1" || g.Issuer != cfg.Issuer || g.Audience != cfg.Audience ||
		!slices.Equal(g.Scopes, []string{"read", "write"}) || g.ExpiresAt.Unix() != 4102444800 {
		t.Fatalf("invalid mapped grant %v, %v", g, err)
	}
}

func TestIntrospectionMapsIssuerSpecificCredential(t *testing.T) {
	cfg := introspectionConfig(introspectionHTTP(func(*http.Request) (*http.Response, error) {
		return introspectionReply(strings.Replace(activeResponse, `"jti"`, `"grant_ref"`, 1)), nil
	}))
	resolve := cfg.Resolve
	cfg.Resolve = func(ctx context.Context, c delegation.IntrospectionClaims) (delegation.IntrospectionIdentity, error) {
		if c.TokenID != "" || c.ClientID != "reader" || c.Issuer != "https://issuer.test" {
			t.Fatal("missing issuer or client information")
		}
		identity, err := resolve(ctx, c)
		if err != nil {
			return delegation.IntrospectionIdentity{}, err
		}
		err = json.Unmarshal(c.Extra["grant_ref"], &identity.CredentialID)
		return identity, err
	}
	g, err := introspectionProvider(t, cfg)(t.Context(), "opaque")
	if err != nil || g.CredentialID != "device-1" {
		t.Fatalf("provider-specific credential was not mapped: %v", err)
	}
}

func TestIntrospectionRejectsUnusableResponses(t *testing.T) {
	replace := func(from, to string) string { return strings.Replace(activeResponse, from, to, 1) }
	for name, body := range map[string]string{
		"revoked": `{"active":false}`, "missing": `{}`, "unexpected type": replace(`true`, `"true"`),
		"duplicate": replace(`true`, `false, "active":true`), "case": replace(`"active"`, `"ACTIVE"`),
		"trailing": activeResponse + `{}`, "oversize": activeResponse + strings.Repeat(" ", 64<<10),
		"issuer": replace(`issuer.test`, `another.test`), "audience": replace(`"books"`, `"mismatch"`),
		"mixed audience": replace(`"other"`, `null`), "expired": replace("4102444800", "1"),
		"future": replace(`"exp"`, `"nbf":4102444799,"exp"`), "scope": replace("read write", "read  write"),
		"token type": replace("Bearer", "refresh_token"), "subject": replace(`"9"`, `""`),
		"client": replace(`"reader"`, `""`), "credential": replace(`"device-1"`, `""`),
		"unmapped": replace(`"generation"`, `"unknown"`), "epoch": replace(`"issued"`, `""`),
	} {
		t.Run(name, func(t *testing.T) {
			cfg := introspectionConfig(introspectionHTTP(func(*http.Request) (*http.Response, error) {
				return introspectionReply(body), nil
			}))
			g, err := introspectionProvider(t, cfg)(t.Context(), "opaque")
			if err == nil || g.Owner.Valid() || strings.Contains(err.Error(), "device-1") {
				t.Fatal("invalid response allowed access or exposed issuer details")
			}
			if name == "revoked" && !errors.Is(err, delegation.ErrInvalidGrant) {
				t.Fatalf("unexpected inactive token error %v", err)
			}
		})
	}
}

func TestIntrospectionTransportBoundaries(t *testing.T) {
	for _, name := range []string{"redirect", "media", "status", "offline", "mapper", "timeout", "canceled"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			cfg := introspectionConfig(introspectionHTTP(func(r *http.Request) (*http.Response, error) {
				calls++
				res := introspectionReply(activeResponse)
				switch name {
				case "redirect":
					res.StatusCode = http.StatusTemporaryRedirect
					res.Header.Set("Location", "https://other.test/")
				case "media":
					res.Header.Set("Content-Type", "text/html")
				case "status":
					res.StatusCode = http.StatusServiceUnavailable
				case "offline":
					return nil, errors.New("private provider details")
				case "timeout", "canceled":
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return res, nil
			}))
			if name == "mapper" {
				cfg.Resolve = func(context.Context, delegation.IntrospectionClaims) (delegation.IntrospectionIdentity, error) {
					return delegation.IntrospectionIdentity{}, errors.New("private mapper details")
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "timeout" {
				cfg.Timeout = time.Millisecond
			}
			if name == "canceled" {
				cancel()
			}
			_, err := introspectionProvider(t, cfg)(ctx, "opaque")
			if name == "canceled" && (calls != 0 || !errors.Is(err, context.Canceled)) {
				t.Fatal("a canceled request reached the issuer or lost cancellation")
			}
			if name == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("issuer timeout was not propagated")
			}
			if err == nil || calls > 1 || errors.Is(err, delegation.ErrInvalidGrant) || strings.Contains(err.Error(), "private") {
				t.Fatalf("unexpected failure, calls=%d, err=%v", calls, err)
			}
		})
	}
}

func TestIntrospectionRejectsBadBearersLocally(t *testing.T) {
	cfg := introspectionConfig(introspectionHTTP(func(*http.Request) (*http.Response, error) {
		t.Fatal("malformed bearer sent to the provider")
		return nil, errors.New("unexpected request")
	}))
	p := introspectionProvider(t, cfg)
	for _, token := range []string{"", "a b", "a\nb", "a=b", strings.Repeat("x", 8193)} {
		if _, err := p(t.Context(), token); !errors.Is(err, delegation.ErrInvalidGrant) {
			t.Fatalf("unexpected malformed bearer result %v", err)
		}
	}
}

func TestIntrospectionClock(t *testing.T) {
	t.Parallel()
	cfg := introspectionConfig(introspectionHTTP(func(*http.Request) (*http.Response, error) {
		return introspectionReply(activeResponse), nil
	}))
	now := time.Unix(4102444799, 0)
	cfg.Now = func() time.Time { return now }
	provider := introspectionProvider(t, cfg)
	if _, err := provider(t.Context(), "opaque"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, err := provider(t.Context(), "opaque"); !errors.Is(err, delegation.ErrInvalidGrant) {
		t.Fatalf("expiry: %v", err)
	}
}
