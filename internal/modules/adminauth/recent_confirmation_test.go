package adminauth //nolint:testpackage // Check the private server-session binding and both clocks.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.laravel.com/middleware"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
)

func TestSecurityPasswordFields(t *testing.T) {
	t.Parallel()
	const form = "application/x-www-form-urlencoded"
	const json = "application/json"
	for _, tc := range []struct {
		name, media, body, current, confirm string
		invalid                             bool
	}{
		{"canonical", form, "current_password=+x+&password_confirmation=+y+", " x ", " y ", false},
		{"legacy", form, "current=+x+&confirm=+y+", " x ", " y ", false},
		{"legacy last value", form, "current=&current=+x+&confirm=&confirm=+y+", " x ", " y ", false},
		{"legacy last blank", form, "current=+x+&current=&confirm=+y+&confirm=", "", "", false},
		{"legacy spaces", form, "current=++&confirm=+", "  ", " ", false},
		{"canonical JSON", json, `{"current_password":" x ","password_confirmation":" y "}`, " x ", " y ", false},
		{"legacy JSON", json, `{"current":" x ","confirm":" y "}`, " x ", " y ", false},
		{"duplicate JSON key", json, `{"current":"x","current":"y"}`, "", "", true},
		{"query ignored", form, "action=confirm", "", "", false},
		{"blank alias", form, "current_password=+x+&current=", "", "", true},
		{"blank canonical", form, "current_password=&current=+x+", "", "", true},
		{"null alias", json, `{"password_confirmation":" y ","confirm":null}`, "", "", true},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/?current=x&confirm=y", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.media)
		r := web.NewRequest(req)
		middleware.TrimStrings{}.Handle(r, func(r *web.Request) *web.Response {
			return middleware.ConvertEmptyStrings{}.Handle(r, func(r *web.Request) *web.Response {
				current, confirm, err := ReadSecurityPasswords(r)
				if (err != nil) != tc.invalid || current != tc.current || confirm != tc.confirm {
					t.Errorf("%s: incorrect password field handling", tc.name)
				}
				return web.NoContent()
			})
		})
	}
}

func TestRecentConfirmationBindingAndWindow(t *testing.T) {
	t.Parallel()
	when := time.Unix(1_800_000_000, 0)
	stamp := confirmationStamp{Account: "7", Version: 0, Binding: "original", At: when}
	policy := confirmationPolicy{within: 15 * time.Minute, Service: New(Config{Enabled: true}, HostHooks{})}
	check := func(age time.Duration, account string, version int64, binding string, want bool) {
		t.Helper()
		if stamp.valid(policy, when.Add(age), account, version, binding, adminauth.SSOConfirmation{}) != want {
			t.Errorf("age %v account %q version %d binding %q, want %v", age, account, version, binding, want)
		}
	}
	for _, age := range []time.Duration{-1, 0, 1, policy.within - 1, policy.within, policy.within + 1} {
		check(age, "7", 0, "original", age >= 0 && age < policy.within)
	}
	check(0, "8", 0, "original", false)
	check(0, "7", 1, "original", false)
	check(0, "7", 0, "rotated", false)
	stamp.Binding = ""
	check(0, "7", 0, "", false)
	stamp.Binding = "original"
	policy.config.Security.MFA = MFARequired
	check(0, "7", 0, "original", false)
	stamp.MFA = true
	check(0, "7", 0, "original", true)
	policy.config.SignInMode = SignInSSOOnly
	check(0, "7", 0, "original", false)
}

func TestRecentConfirmationDoesNotExtendSSO(t *testing.T) {
	t.Parallel()
	when := time.Unix(1_800_000_000, 0)
	policy := confirmationPolicy{Service: New(Config{Enabled: true}, HostHooks{})}
	policy.config.SignInMode = SignInSSOOnly
	policy.config.Security.MFA = MFARequired
	stamp := confirmationStamp{Account: "7", Version: 5, Binding: "original", At: when, Provider: "work", MFA: true}
	fresh := adminauth.SSOConfirmation{Provider: "work", FreshAt: when.Unix(), MFA: true}
	check := func(age time.Duration, proof adminauth.SSOConfirmation, want bool) {
		t.Helper()
		if stamp.valid(policy, when.Add(age), "7", 5, "original", proof) != want {
			t.Errorf("window %v, age %v, want %v", policy.within, age, want)
		}
	}
	for _, within := range []time.Duration{time.Minute, 15 * time.Minute} {
		policy.within = within
		end := min(within, 5*time.Minute)
		check(-1, fresh, false)
		check(0, fresh, true)
		check(end-1, fresh, true)
		check(end, fresh, false)
		check(end+1, fresh, false)
	}
	check(0, adminauth.SSOConfirmation{}, false)
	changed := fresh
	changed.Provider = "other"
	check(0, changed, false)
	changed = fresh
	changed.FreshAt++
	check(0, changed, false)
	changed = fresh
	changed.MFA = false
	check(0, changed, false)
	changed = fresh
	changed.Social = true
	check(0, changed, false)
}
