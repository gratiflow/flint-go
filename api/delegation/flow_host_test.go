//go:build !flintfast

package delegation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/hash"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api/delegation"
	"github.com/gratiflow/flint-go/resource"
)

const (
	flowScope      = "books:read"
	flowPassword   = "fixture-owner-password"
	flowConsentTTL = 2 * time.Minute
	flowCodeTTL    = 30 * time.Second
	flowTokenTTL   = 10 * time.Minute
)

type flowUser struct {
	ID            string
	Email         string
	Password      string
	RememberToken *string
	CanRead       bool
	Epoch         string
}

func (flowUser) TableName() string         { return "flow_users" }
func (u flowUser) AuthIdentifier() string  { return u.ID }
func (u flowUser) AuthPassword() string    { return u.Password }
func (flowUser) AuthRememberToken() string { return "" }

func flowLogin(router *routing.Router, _ *config.Config) {
	router.Get("/login", func(r *web.Request) *web.Response { return web.JSON(r.Session().Token()) })
	router.Post("/login", func(r *web.Request) *web.Response {
		var login struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := r.BindInto(&login); err != nil {
			return web.Fail(err)
		}
		if err := auth.Attempt(r, login.Email, login.Password, false); err != nil {
			return web.Fail(err)
		}
		return web.NoContent()
	})
}

func flowRights(ctx context.Context, owner flint.Principal) (delegation.Rights, error) {
	if owner.Namespace != "laravel" {
		return delegation.Rights{}, resource.ErrForbidden
	}
	user, err := db.Table("flow_users").WhereEq("id", owner.Subject).First[flowUser](db.Writer(ctx))
	if err != nil {
		return delegation.Rights{}, err
	}
	rights := delegation.Rights{Epoch: user.Epoch, Scopes: []string{"profile"}}
	if user.CanRead {
		rights.Scopes = append(rights.Scopes, flowScope)
	}
	return rights, nil
}

type enrollment func(context.Context, delegation.Grant) error

func flowServer(t *testing.T, issuer string, now func() time.Time, enroll enrollment) (*delegation.Server, *delegation.Store) {
	t.Helper()
	store, err := delegation.NewStore("flow_")
	if err != nil {
		t.Fatal(err)
	}
	cfg := delegation.Config{
		Issuer: issuer, Audience: "library", Now: now, Rights: flowRights, OnConsent: enroll,
		ConsentTTL: flowConsentTTL, CodeTTL: flowCodeTTL, TokenTTL: flowTokenTTL,
	}
	for _, id := range []string{"reader", "archive"} {
		cfg.Clients = append(cfg.Clients, delegation.Client{
			ID: id, Name: "App " + id, Scopes: []string{flowScope, "profile"},
			RedirectURIs: []string{"https://" + id + ".example.test/callback"},
		})
	}
	s, err := delegation.NewServer(cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	return s, store
}

type flowHost struct {
	app     *laravel.App
	server  *httptest.Server
	browser *http.Client
	dsn     string
	csrf    string
	clock   atomic.Int64
}

func (h *flowHost) now() time.Time { return time.Unix(h.clock.Load(), 0).UTC() }

func newFlowHost(t *testing.T) *flowHost {
	t.Helper()
	return flowWithEnrollment(t, nil)
}

func flowWithEnrollment(t *testing.T, enroll enrollment) *flowHost {
	t.Helper()
	h := &flowHost{server: httptest.NewUnstartedServer(nil), dsn: "sqlite://" + filepath.Join(t.TempDir(), "oauth.sqlite")}
	h.clock.Store(time.Now().Unix())
	issuer := "https://" + h.server.Listener.Addr().String()
	s, store := flowServer(t, issuer, h.now, enroll)
	app, err := laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_URL": issuer, "APP_BASE_PATH": t.TempDir(),
			"APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "DATABASE_URL": h.dsn, "SESSION_DRIVER": "memory", "BCRYPT_ROUNDS": "4",
		}),
		Drivers: []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{s.Routes(delegation.Authorization{
			Owner: func(r *web.Request) (flint.Principal, error) {
				return flint.Principal{Namespace: "laravel", Subject: auth.ID(r)}, nil
			},
			Render: func(_ *web.Request, p delegation.Prompt) *web.Response { return web.JSON(p) },
		})},
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[flowUser]{}) },
		Routes:     laravel.Routes{Web: flowLogin},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	h.app = app
	ctx := app.Context(t.Context())
	if err := store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	password, err := hash.From(ctx).Make(flowPassword)
	if err != nil {
		t.Fatal(err)
	}
	flowSQL(t, ctx, `CREATE TABLE flow_users (id TEXT PRIMARY KEY, email TEXT, password TEXT,
		remember_token TEXT, can_read BOOLEAN, epoch TEXT)`)
	flowSQL(t, ctx, `INSERT INTO flow_users VALUES ('1','owner@example.test',?,NULL,1,'1'),
		('2','peer@example.test',?,NULL,1,'1')`, password, password)
	flowSQL(t, ctx, "CREATE TABLE books (id INTEGER PRIMARY KEY, name TEXT, note TEXT)")
	flowSQL(t, ctx, "INSERT INTO books VALUES (1, 'Atlas', 'Internal')")
	h.server.Config.Handler = app
	h.server.StartTLS()
	t.Cleanup(h.server.Close)
	h.signIn(t, "owner@example.test")
	return h
}

func (h *flowHost) signIn(t *testing.T, email string) {
	t.Helper()
	// The public OAuth client uses the TLS transport but never receives browser cookies.
	browser := *h.server.Client()
	browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	browser.Jar = jar
	h.browser = &browser
	h.request(t, "/oauth/connections", nil, http.StatusUnauthorized)
	h.refreshCSRF(t)
	h.request(t, "/login", map[string]string{"email": email, "password": flowPassword}, http.StatusNoContent)
	h.refreshCSRF(t)
}

func flowSQL(t *testing.T, ctx context.Context, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func (h *flowHost) refreshCSRF(t *testing.T) {
	t.Helper()
	_, data := h.request(t, "/login", nil, http.StatusOK)
	if err := json.Unmarshal(data, &h.csrf); err != nil || h.csrf == "" {
		t.Fatal("host session did not supply a CSRF token")
	}
}

func (h *flowHost) request(t *testing.T, path string, input any, want int) (http.Header, []byte) {
	t.Helper()
	method := http.MethodGet
	var body io.Reader
	form, isForm := input.(url.Values)
	if isForm {
		method = http.MethodPost
		body = strings.NewReader(form.Encode())
	} else if input != nil {
		method = http.MethodPost
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, h.server.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json")
	if isForm {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "text/html")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-TOKEN", h.csrf)
	}
	res, err := h.browser.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d", method, req.URL.Path, res.StatusCode, want)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.Header, data
}
