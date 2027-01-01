package authhub_test

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/integrations/authhub"
)

func TestNamedStoreIdentity(t *testing.T) {
	const legacy = "2026_12_04_010009_flint_authhub_store"
	config := authhub.Config{
		Issuer: "https://identity.example.test", ClientID: "staff", ClientSecret: "fixture",
		StorageKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	}
	seen := map[string]bool{legacy: true}
	for _, store := range []struct{ connection, schema string }{
		{"staff", ""}, {"staff", "sales"}, {"Staff", "sales"}, {"staff_sales", ""}, {"ops", "sales"},
	} {
		config.Connection, config.PostgresSchema = store.connection, store.schema
		p := authhub.New(config)
		if err := p.Validate("https://staff.example.test", true); err != nil {
			t.Fatal(err)
		}
		m := p.Migrations()[0]
		if m.Name == "" || seen[m.Name] || authhub.New(config).Migrations()[0].Name != m.Name {
			t.Fatalf("unstable or shared migration for %+v", store)
		}
		seen[m.Name] = true
		if err := m.Run(t.Context()); err == nil {
			t.Fatal("migration used a missing application")
		}
		if !errors.Is(p.Ready(t.Context()), adminauth.ErrSSOUnavailable) {
			t.Fatal("named store unavailable without the configured application")
		}
	}
	config.Connection = ""
	if authhub.New(config).Migrations()[0].Name != legacy {
		t.Fatal("schema-only users would repeat the migration")
	}
	for _, bad := range []string{" ", " staff", "staff ", "x\x00y", "x\ny"} {
		config.Connection = bad
		if authhub.New(config).Validate("https://staff.example.test", false) == nil {
			t.Errorf("accepted name %q", bad)
		}
	}
}

func TestProviderBindsConfiguredCallback(t *testing.T) {
	p := authhub.New(authhub.Config{
		Issuer: "https://identity.example.test", ClientID: "test-client",
		ClientSecret: "fixture", StorageKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	const origin = "https://panel.example.test"
	for _, candidate := range []string{"//outside.example.test/callback", "/staff/../auth/sso/callback", "/fresh?next=x"} {
		if err := p.ValidateCallback(origin, candidate, false); err == nil {
			t.Fatalf("accepted invalid callback path %q", candidate)
		}
	}
	if err := p.ValidateCallback(origin, "/staff/auth/sso/callback", false); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(origin, false); err == nil {
		t.Fatal("reused provider with a different callback")
	}
}

func TestProviderSchemaCAAndLogout(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	badSchema := authhub.New(authhub.Config{
		Issuer: "https://identity.example.test", ClientID: "c", ClientSecret: "s", StorageKey: key,
		PostgresSchema: "bad-schema;drop",
	})
	if err := badSchema.Validate("https://panel.example.test", false); err == nil {
		t.Fatal("accepted invalid PostgreSQL schema identifier")
	}
	badLogout := authhub.New(authhub.Config{
		Issuer: "https://identity.example.test", ClientID: "c", ClientSecret: "s", StorageKey: key,
		LogoutURL: "http://insecure.example.test/logout",
	})
	if err := badLogout.Validate("https://panel.example.test", false); err == nil {
		t.Fatal("accepted non-HTTPS LogoutURL")
	}
	p := authhub.New(authhub.Config{
		Issuer: "https://identity.example.test", ClientID: "c", ClientSecret: "s", StorageKey: key,
		PostgresSchema: "flint_sso",
		CAFile:         "/etc/ssl/certs/custom-ca.pem",
		LogoutURL:      "https://identity.example.test/sso/logout",
	})
	if err := p.Validate("https://panel.example.test", false); err != nil {
		t.Fatalf("expected valid config with schema/CAFile/LogoutURL, got %v", err)
	}
	if !p.SupportsProviderLogout() {
		t.Fatal("expected AuthHub provider to support provider logout")
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://panel.example.test/admin/logout", nil)
	target, err := p.Logout(t.Context(), w, req, adminauth.SSOProof{}, false)
	if err != nil || target != "" {
		t.Fatalf("local logout unexpected result: target=%q err=%v", target, err)
	}
	cookies := w.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "__Host-flint-sso" || cookies[0].MaxAge >= 0 {
		t.Fatalf("expected __Host-flint-sso cookie cleared, got %+v", cookies)
	}
	w2 := httptest.NewRecorder()
	target, err = p.Logout(t.Context(), w2, req, adminauth.SSOProof{}, true)
	if err != nil || target != "https://identity.example.test/sso/logout" {
		t.Fatalf("remote logout unexpected result: target=%q err=%v", target, err)
	}
}
