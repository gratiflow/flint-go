package bootstrap //nolint:testpackage // Exercise the starter's private form and token policies.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/validation"
)

func TestHostPasswordForm(t *testing.T) {
	t.Parallel()
	const current = "a local password"
	for _, tt := range []struct {
		name, action, password, confirmation string
		valid                                bool
	}{
		{"sign out", logoutOtherDevices, "", "", true},
		{"unknown", "update", current, current, false},
		{"empty", changePassword, "", "", false},
		{"reused", changePassword, current, current, false},
		{"short", changePassword, "abc1234", "abc1234", false},
		{"minimum", changePassword, "abc12345", "abc12345", true},
		{"mismatch", changeAndRevoke, "abc12345", "abc12346", false},
		{"maximum bytes", changeAndRevoke, strings.Repeat("я", 36), strings.Repeat("я", 36), true},
		{"too many bytes", changeAndRevoke, strings.Repeat("я", 37), strings.Repeat("я", 37), false},
	} {
		form := hostSecurityForm{Action: tt.action, Current: current, Password: tt.password, Confirmation: tt.confirmation}
		issues, err := validation.Validate(t.Context(), &form)
		if err != nil || (len(issues) == 0) != tt.valid {
			t.Errorf("%s: validation got %d issues and error %v", tt.name, len(issues), err)
		}
		form.Current = ""
		if problems, err := validation.Validate(t.Context(), &form); err != nil || len(problems) == 0 {
			t.Errorf("%s: missing current password, got %d issues and error %v", tt.name, len(problems), err)
		}
	}
}

func TestHostSecurityView(t *testing.T) {
	t.Parallel()
	security := hostSecurity{tokens: true}
	page := security.view(t.Context(), "42", "/office/settings/security", "", "en")
	if len(page.Sections) != 2 || page.Title != "Password and sessions" || len(page.Sections[1].Buttons) != 2 {
		t.Fatal("expected password and session controls without a device directory")
	}
	security.activeDevices = func(ctx context.Context, owner string) ([]string, error) {
		if owner != "42" || ctx != t.Context() {
			t.Fatal("unexpected directory owner or request context")
		}
		return []string{"Desktop", "Laptop"}, nil
	}
	page = security.view(t.Context(), "42", "/office/settings/security", changeAndRevoke, "ru")
	if len(page.Sections) != 3 || page.Title != "Пароль и сеансы" ||
		page.Sections[2].Title != "Активные устройства" || !slices.Equal(page.Sections[2].Text, []string{"Desktop", "Laptop"}) ||
		page.Sections[0].Buttons[0].Label != "Выйти на других устройствах" ||
		page.Message != "Пароль изменён. Все ваши API-токены отозваны." {
		t.Fatal("missing host-provided labels or Russian translation")
	}
	security.activeDevices = func(context.Context, string) ([]string, error) {
		return []string{"Partial listing"}, errors.New("directory unavailable")
	}
	page = security.view(t.Context(), "42", "/office/settings/security", logoutOtherDevices, "ru")
	if len(page.Sections) != 2 || !slices.Contains(page.Sections[0].Text, "Не удалось загрузить список устройств.") ||
		len(page.Sections[0].Buttons) != 1 || !strings.HasPrefix(page.Message, "Сеансы на других устройствах завершены.") {
		t.Fatal("listing failure must preserve controls and the mutation result without showing partial data")
	}
}

func TestHostTokenScopes(t *testing.T) {
	t.Parallel()
	cfg := starterAPITokenConfig(config.NewEnv(nil))
	profile := []string{"profile:read"}
	for _, tt := range []struct {
		requested, want []string
	}{
		{nil, nil},
		{[]string{}, nil},
		{[]string{" "}, nil},
		{[]string{"*", "profile:read"}, nil},
		{[]string{"profile:read", " * "}, nil},
		{[]string{"profile:read", "jobs:read"}, nil},
		{[]string{" profile:read ", "profile:read"}, profile},
	} {
		scopes, ok := normalizeStarterAPIScopes(validation.Sometimes[[]string]{Present: true, Value: tt.requested}, cfg)
		if ok != (tt.want != nil) || !slices.Equal(scopes, tt.want) {
			t.Errorf("selection %v: got %v, %t", tt.requested, scopes, ok)
		}
	}
	var missing validation.Sometimes[[]string]
	if scopes, ok := normalizeStarterAPIScopes(missing, cfg); !ok || !slices.Equal(scopes, profile) {
		t.Fatal("omitting scopes must grant only profile:read")
	}
	cfg.Scopes = nil
	if _, ok := normalizeStarterAPIScopes(missing, cfg); ok {
		t.Fatal("an unavailable default scope cannot be granted")
	}
}
