package flint_test

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"testing"
	"testing/fstest"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func signInWithPassword(r *web.Request, email, password string) *web.Response {
	if err := auth.Attempt(r, email, password, false); err != nil {
		return web.Fail(err)
	}
	return web.Redirect("/admin")
}

func signInAfterReset[U auth.TwoFactorAuthenticatable](r *web.Request, email, token, password string) *web.Response {
	user, err := auth.ResetPassword[U](r, email, token, password)
	if err != nil {
		return web.Fail(err)
	}
	if err := auth.LoginWithTwoFactor(r, user, false); err != nil {
		return web.Fail(err)
	}
	return web.Redirect("/admin")
}

func TestHostPasswordAndResetSignIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		reset, enrolled bool
	}{
		{"password", false, false},
		{"password and code", false, true},
		{"after reset", true, false},
		{"after reset and code", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app, link := hostLoginExample(t)
			ctx := app.Context()
			const password = "initial-test-password"
			hashed, err := hash.Make(ctx, password)
			if err != nil {
				t.Fatal(err)
			}
			user := twoFactorUser{Email: "owner@example.test", Password: hashed, Admin: true}
			if tc.enrolled {
				credentials, err := auth.GenerateTwoFactorCredentials(ctx)
				if err != nil {
					t.Fatal(err)
				}
				user.TwoFactor = new(crypt.NewEncrypted(credentials))
			}
			if err := model.Create(ctx, &user); err != nil {
				t.Fatal(err)
			}
			login := app.Get("/login").AssertOK()
			form := url.Values{"_token": {login.Request.Session().Token()}, "email": {user.Email}, "password": {password}}
			endpoint := "/login"
			if tc.reset {
				endpoint = "/reset-password"
				app.Post("/forgot-password", form).AssertNoContent().AssertGuest()
				if *link == "" {
					t.Fatal("no password reset link")
				}
				form.Set("password", "replacement-test-password")
				app.PostJSON(endpoint, map[string]string{
					"email": user.Email, "password": form.Get("password"), "token": "invalid",
					"_token": form.Get("_token"),
				}).AssertStatus(http.StatusUnprocessableEntity).AssertGuest()
				form.Set("token", *link)
			}
			submitted := app.Post(endpoint, form)
			if tc.enrolled {
				submitted.AssertRedirect("/two-factor-challenge").AssertGuest()
				app.Get("/admin").AssertRedirect("/login")
				challenge := app.Get("/two-factor-challenge").AssertOK()
				app.Post("/two-factor-challenge", url.Values{
					"_token": {challenge.Request.Session().Token()}, "code": {user.TwoFactorCredentials().CurrentCode(ctx)},
				}).AssertRedirect("/admin").AssertAuthenticatedAs(&user)
			} else {
				submitted.AssertRedirect("/admin").AssertAuthenticatedAs(&user)
			}
			app.Get("/admin").AssertOK()
		})
	}
}

func hostLoginExample(t *testing.T) (*laraveltest.Client, *string) {
	t.Helper()
	var token string
	opts, _ := twoFactorOptions(t, false)
	opts.Env = opts.Env.With(map[string]string{"CACHE_STORE": "memory"})
	original := opts.Routes.Web
	opts.Routes.Web = func(router *routing.Router, c *config.Config) {
		original(router, c)
		router.Get("/reset-password/{token}", func(*web.Request) *web.Response { return web.NoContent() }).Name("password.reset")
		router.Post("/forgot-password", func(r *web.Request) *web.Response {
			err := auth.SendResetLinkWith(r, r.PostFormValue("email"), func(_ context.Context, _ *twoFactorUser, link string) error {
				u, err := url.Parse(link)
				if err == nil {
					token = path.Base(u.Path)
				}
				return err
			})
			if err != nil {
				return web.Fail(err)
			}
			return web.NoContent()
		})
		router.Post("/reset-password", func(r *web.Request) *web.Response {
			var form struct {
				Email    string `json:"email"`
				Token    string `json:"token"`
				Password string `json:"password"`
			}
			if err := r.BindInto(&form); err != nil {
				return web.Fail(err)
			}
			return signInAfterReset[twoFactorUser](r, form.Email, form.Token, form.Password)
		})
	}
	app := laraveltest.New(t, opts)
	app.Command("migrate --force").AssertSuccessful()
	return app.WithoutRedirects(), &token
}

func TestHostAndPanelAssetURLs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	build := filepath.Join(root, "public", "build")
	if err := os.MkdirAll(build, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"resources/js/app.ts":{"file":"assets/app-abc.js","css":["assets/app-def.css"]}}`
	if err := os.WriteFile(filepath.Join(build, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	opts, _ := twoFactorOptions(t, false)
	opts.Env = opts.Env.With(map[string]string{
		"APP_BASE_PATH": root, "APP_URL": "https://app.example.test", "ASSET_URL": "https://cdn.example.test/site/",
	})
	opts.Views = fstest.MapFS{"site.html": {Data: []byte(`{{vite "resources/js/app.ts"}}`)}}
	original := opts.Routes.Web
	opts.Routes.Web = func(router *routing.Router, c *config.Config) {
		original(router, c)
		router.Get("/", func(*web.Request) *web.Response { return web.View("site", nil) })
	}
	app := laraveltest.New(t, opts)
	app.Command("migrate --force").AssertSuccessful()
	app.Get("https://app.example.test/").AssertOK().
		AssertSee(`src="https://cdn.example.test/site/build/assets/app-abc.js"`).
		AssertSee(`href="https://cdn.example.test/site/build/assets/app-def.css"`)
	user := seedTwoFactorUser(t, app.Context(), "staff@example.test", "test-host-password", true)
	app.ActingAs(&user).Get("https://staff.example.test/admin").AssertOK().
		AssertSee(`src="https://staff.example.test/vendor/flint/app.js?id=`).
		AssertSee(`href="https://staff.example.test/vendor/flint/style.css?id=`).
		AssertDontSee("cdn.example.test")
}
