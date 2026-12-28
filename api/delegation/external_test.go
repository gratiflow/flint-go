//go:build !flintfast

package delegation_test

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api/delegation"
)

// This fixture owns the signed-in user's consent decisions and token state.
// Only its introspection endpoint is visible to the Resource API.
func externalIssuer(t *testing.T, unavailable *atomic.Bool) *httptest.Server {
	t.Helper()
	type grant struct{ client, id string }
	issued := map[string]grant{}
	var mu sync.Mutex
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.ParseForm() != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		client := r.PostForm.Get("client_id")
		switch r.URL.Path {
		case "/consent":
			if r.PostForm.Get("decision") != "allow" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			token := rand.Text()
			issued[token] = grant{client, rand.Text()}
			_, _ = io.WriteString(w, token)
		case "/revoke":
			for token, g := range issued {
				if g.client == client {
					delete(issued, token)
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case "/introspect":
			if unavailable.Load() {
				http.Error(w, "private outage details", http.StatusServiceUnavailable)
				return
			}
			if !correctIntrospectionCredentials(r) || r.PostForm.Get("token_type_hint") != "access_token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			g, active := issued[r.PostForm.Get("token")]
			if !active {
				_, _ = io.WriteString(w, `{"active":false}`)
				return
			}
			err := json.MarshalWrite(w, map[string]any{
				"active": true, "token_type": "Bearer", "iss": "https://" + r.Host, "aud": "library",
				"sub": "1", "generation": "issued", "client_id": g.client, "jti": g.id,
				"scope": flowScope + " write", "exp": time.Now().Add(time.Hour).Unix(),
			})
			if err != nil {
				t.Error(err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func externalDecision(t *testing.T, s *httptest.Server, client, decision string) string {
	t.Helper()
	endpoint, status := "/consent", http.StatusOK
	switch decision {
	case "deny":
		status = http.StatusForbidden
	case "revoke":
		endpoint, status = "/revoke", http.StatusNoContent
	}
	form := url.Values{"client_id": {client}, "decision": {decision}}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status || (decision == "allow") != (len(body) > 0) {
		t.Fatalf("unexpected consent response %d, %v", res.StatusCode, err)
	}
	return string(body)
}

func externalVerifier(t *testing.T, s *httptest.Server, rights *delegation.Rights) *delegation.Verifier {
	t.Helper()
	cfg := introspectionConfig(s.Client().Transport)
	cfg.Issuer, cfg.Audience, cfg.Endpoint = s.URL, "library", s.URL+"/introspect"
	resolve := cfg.Resolve
	cfg.Resolve = func(ctx context.Context, c delegation.IntrospectionClaims) (delegation.IntrospectionIdentity, error) {
		id, err := resolve(ctx, c)
		if err != nil || c.Subject != "1" {
			return delegation.IntrospectionIdentity{}, delegation.ErrInvalidGrant
		}
		id.Owner.Namespace = "laravel"
		return id, nil
	}
	v, err := delegation.NewVerifier(delegation.Config{
		Issuer: s.URL, Audience: cfg.Audience,
		Clients: []delegation.Client{
			{ID: "reader", Name: "Reader", Scopes: []string{flowScope}},
			{ID: "archive", Name: "Archive", Scopes: []string{flowScope}},
		},
		Rights: func(context.Context, flint.Principal) (delegation.Rights, error) { return *rights, nil },
	}, introspectionProvider(t, cfg))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestExternalConsentAndRevocationWithoutIssuerRoutes(t *testing.T) {
	var unavailable atomic.Bool
	s := externalIssuer(t, &unavailable)
	rights := delegation.Rights{Epoch: "issued", Scopes: []string{flowScope, "write"}}
	v := externalVerifier(t, s, &rights)
	app := flowResourceAPI(t, "sqlite::memory:", v.Authenticate)
	flowSQL(t, app.Context(), "CREATE TABLE books (id INTEGER PRIMARY KEY, name TEXT, note TEXT)")
	flowSQL(t, app.Context(), "INSERT INTO books VALUES (1, 'Atlas', 'Internal')")
	app.GetJSON("/oauth/authorize").AssertNotFound()
	app.PostJSON("/oauth/token", struct{}{}).AssertNotFound()
	app.PostJSON("/api/oauth/token", struct{}{}).AssertNotFound()
	app.GetJSON("/oauth/connections").AssertNotFound()

	const path = "/api/books"
	externalDecision(t, s, "reader", "deny")
	app.GetJSON(path).AssertUnauthorized()
	app.WithToken("unknown").GetJSON(path).AssertUnauthorized()
	reader := app.WithToken(externalDecision(t, s, "reader", "allow"))
	archive := app.WithToken(externalDecision(t, s, "archive", "allow"))
	reader.GetJSON(path).AssertOK().AssertJSONPath("items.0.name", "Atlas").AssertDontSee("Internal")
	archive.GetJSON(path).AssertOK()
	externalDecision(t, s, "reader", "revoke")
	reader.GetJSON(path).AssertUnauthorized().AssertDontSee("Atlas")
	archive.GetJSON(path).AssertOK()
	rights.Scopes = []string{"write"}
	archive.GetJSON(path).AssertForbidden().AssertDontSee("Atlas")
	rights.Scopes = []string{flowScope}
	archive.GetJSON(path).AssertOK()
	unavailable.Store(true)
	archive.GetJSON(path).AssertInternalServerError().AssertDontSee("Atlas").AssertDontSee("private outage details")
	unavailable.Store(false)
	archive.GetJSON(path).AssertOK()
	rights.Epoch = "new-account"
	archive.GetJSON(path).AssertUnauthorized()
}
