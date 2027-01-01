package adminauth //nolint:testpackage // Check the private server-session binding and both clocks.

import (
	"testing"
	"time"

	"github.com/gratiflow/flint-go/internal/adminauth"
)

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
