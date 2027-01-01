//go:build !flintfast

package authhub_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/integrations/authhub"
)

const panelOrigin = "https://staff.example.test"

// The SDK validates the actual store and issuer before handing back a client.
// Only discovery is needed to exercise session creation and local logout.
func discoveryFixture(t *testing.T) (authhub.Config, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewUnstartedServer(nil)
	origin := "https://" + server.Listener.Addr().String()
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]string{
			"issuer": origin, "jwks_uri": origin + "/keys", "authorization_endpoint": origin + "/authorize",
			"token_endpoint": origin + "/token", "revocation_endpoint": origin + "/revoke",
		}); err != nil {
			t.Error(err)
		}
	})
	server.StartTLS()
	t.Cleanup(server.Close)
	ca := filepath.Join(t.TempDir(), "issuer.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	return authhub.Config{
		Issuer: origin, ClientID: "example", ClientSecret: rand.Text(), CAFile: ca,
		StorageKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	}, &hits
}

func namedStoreApp(t *testing.T, dsn string, driver db.Driver, engine string) *laraveltest.Client {
	t.Helper()
	drivers := []db.Driver{sqlite.Driver}
	if engine != "sqlite" {
		drivers = append(drivers, driver)
	}
	second := "sqlite:" + filepath.Join(t.TempDir(), "other.sqlite")
	app := laraveltest.New(t, laravel.Options{
		Drivers: drivers,
		Configure: func(cfg *config.Config, _ *config.Env) {
			cfg.Database.Connections = map[string]config.Connection{
				"staff": {URL: dsn, MaxConnections: 3},
				"other": {URL: second, MaxConnections: 3},
			}
		},
		Routes: laravel.Routes{Web: func(router *routing.Router, _ *config.Config) {
			router.Get("/site", func(r *web.Request) *web.Response {
				account := r.Session().Get("account")
				r.Session().Put("account", "site-user")
				return web.JSON(map[string]any{"account": account})
			})
		}},
	}, laraveltest.Env(map[string]string{"APP_URL": panelOrigin, "DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "database"}))
	if err := session.CreateTable(app.Context()); err != nil {
		t.Fatal(err)
	}
	app.Get(panelOrigin + "/site").AssertOK()
	return app
}

func checkNamedStores(t *testing.T, dsn string, driver db.Driver, engine string) {
	t.Helper()
	app := namedStoreApp(t, dsn, driver, engine)
	ctx := app.Context()
	cfg, hits := discoveryFixture(t)
	cfg.Connection = "staff"
	table := "sso_example_sessions"
	if engine == "postgres" {
		cfg.PostgresSchema = "SSO_" + rand.Text()[:12]
		table = `"` + cfg.PostgresSchema + `".` + table
	}
	first := authhub.New(cfg)
	cfg.Connection, cfg.PostgresSchema = "other", ""
	second := authhub.New(cfg)
	cfg.Connection = "unconfigured"
	missing := authhub.New(cfg)
	for key, p := range map[string]*authhub.Provider{"staff": first, "other": second, "missing": missing} {
		if err := p.ValidateCallback(panelOrigin, "/admin/"+key+"/callback", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := missing.Migrations()[0].Run(ctx); err == nil || !errors.Is(missing.Ready(ctx), adminauth.ErrSSOUnavailable) {
		t.Fatal("unconfigured store did not fail closed")
	}
	migrator := db.Migrator{DB: db.From(ctx), Migrations: append(first.Migrations(), second.Migrations()...)}
	for _, want := range []int{2, 0} {
		if n, err := migrator.Migrate(ctx); err != nil || n != want {
			t.Fatalf("migrations %d, want %d: %v", n, want, err)
		}
	}
	checkSQLCount(t, ctx, 2, "SELECT count(*) FROM migrations")
	checkSQLCount(t, ctx, 0, "SELECT count(*) FROM sqlite_master WHERE name LIKE 'sso_example_%'")
	if hits.Load() != 0 {
		t.Fatal("validation or migration contacted the issuer")
	}
	if err := first.Ready(ctx); !errors.Is(err, adminauth.ErrSSOUnavailable) || hits.Load() != 1 {
		t.Fatalf("first discovery: %v, calls %d", err, hits.Load())
	}
	staff := db.Connection(ctx, "staff")
	before, err := db.SelectOne[int](staff, "SELECT count(*) FROM "+table)
	if err != nil {
		t.Fatal(err)
	}
	a := prepareNamed(t, ctx, first)
	checkSQLCount(t, staff, before+1, "SELECT count(*) FROM "+table)
	checkSQLCount(t, db.Connection(ctx, "other"), 0, "SELECT count(*) FROM sso_example_sessions")
	b := prepareNamed(t, ctx, second, a)
	checkSQLCount(t, db.Connection(ctx, "other"), 1, "SELECT count(*) FROM sso_example_sessions")
	if a.Name == b.Name || a.Name == "__Host-flint-sso" || b.Name == "__Host-flint-sso" {
		t.Fatal("shared provider cookies")
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, panelOrigin+"/logout", nil)
	req.AddCookie(a)
	req.AddCookie(b)
	out := httptest.NewRecorder()
	if _, err := first.Logout(ctx, out, req, adminauth.SSOProof{}, false); err != nil {
		t.Fatal(err)
	}
	cookies := out.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != a.Name || cookies[0].MaxAge >= 0 {
		t.Fatal("logout did not remove only the first cookie")
	}
	remaining := httptest.NewRequestWithContext(ctx, http.MethodGet, panelOrigin+"/admin", nil)
	remaining.AddCookie(b)
	if second.Prepare(httptest.NewRecorder(), remaining) == "" {
		t.Fatal("lost the second provider")
	}
	checkSQLCount(t, db.Connection(ctx, "other"), 1, "SELECT count(*) FROM sso_example_sessions")
	if hits.Load() != 3 {
		t.Fatalf("expected one failure and two initialized clients, got %d calls", hits.Load())
	}
	app.Get(panelOrigin+"/site").AssertOK().AssertJSONPath("account", "site-user")
}

func prepareNamed(t *testing.T, ctx context.Context, p *authhub.Provider, others ...*http.Cookie) *http.Cookie {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, panelOrigin+"/admin", nil)
	for _, cookie := range others {
		req.AddCookie(cookie)
	}
	out := httptest.NewRecorder()
	if p.Prepare(out, req) == "" || len(out.Result().Cookies()) != 1 {
		t.Fatalf("prepare returned %d and %d cookies", out.Code, len(out.Result().Cookies()))
	}
	return out.Result().Cookies()[0]
}
