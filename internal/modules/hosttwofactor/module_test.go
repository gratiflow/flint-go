package hosttwofactor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/auth"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/modules/hosttwofactor"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

type stubTwoFactorUser struct {
	id    string
	creds *auth.TwoFactorCredentials
}

func (u stubTwoFactorUser) AuthIdentifier() string                           { return u.id }
func (stubTwoFactorUser) AuthPassword() string                               { return "hashed" }
func (stubTwoFactorUser) AuthRememberToken() string                          { return "" }
func (u stubTwoFactorUser) TwoFactorAccount() string                         { return u.id + "@example.test" }
func (u stubTwoFactorUser) TwoFactorCredentials() *auth.TwoFactorCredentials { return u.creds }

func TestNewDeclaresSettingsRequirement(t *testing.T) {
	t.Parallel()

	mod := hosttwofactor.New[stubTwoFactorUser](hosttwofactor.Config{})
	if mod.ID != hosttwofactor.ModuleID {
		t.Fatalf("unexpected module ID %q", mod.ID)
	}
	if !slices.Contains(mod.Requires, panelweb.SettingsID) {
		t.Fatalf("expected module to require %q, got %v", panelweb.SettingsID, mod.Requires)
	}
}

func TestChallengeRecoversWithoutSessionAndRejectsInertiaSubmit(t *testing.T) {
	t.Parallel()

	handlers := hosttwofactor.Challenge[stubTwoFactorUser](hosttwofactor.ChallengeOptions{
		BasePath:   "https://evil.test/admin",
		RedirectTo: "//evil.test/hijack",
		LoginURL:   "javascript:alert(1)",
	})

	// Missing auth.Session must return a 500 error response instead of panicking.
	getReq := web.NewRequest(httptest.NewRequestWithContext(
		context.Background(), http.MethodGet, "/two-factor-challenge", nil,
	))
	getRes := handlers.Show(getReq)
	if getRes.Status != http.StatusInternalServerError {
		t.Fatalf("expected 500 without session guard, got %d", getRes.Status)
	}

	// X-Inertia POST must be rejected immediately with 400 and private, no-store before touching session.
	postHTTP := httptest.NewRequestWithContext(
		context.Background(), http.MethodPost, "/two-factor-challenge", strings.NewReader("code=123456"),
	)
	postHTTP.Header.Set("X-Inertia", "true")
	postRes := handlers.Submit(web.NewRequest(postHTTP))
	if postRes.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 on X-Inertia submit, got %d", postRes.Status)
	}
	if !strings.Contains(postRes.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("expected private, no-store on X-Inertia rejection, got %q", postRes.Header.Get("Cache-Control"))
	}
}
