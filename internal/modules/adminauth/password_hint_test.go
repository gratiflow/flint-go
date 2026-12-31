//nolint:testpackage // Exercise private form descriptions before they are handed to the client.
package adminauth

import (
	"strings"
	"testing"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

func TestNewPasswordGuidance(t *testing.T) {
	ru := NewTranslator(t.Context(), "ru")
	b := guestScreenBuilder{text: ru}
	want := "Используйте не менее 12 символов и не более 72 байт."
	if b.password(accountPasswordField, "Password").Hint != want || b.password(securityConfirmField, "Confirm password").Hint != "" {
		t.Fatal("the new password field alone should describe both limits")
	}
	view := securityAccountView(accountSecurityState{Section: securitySectionName}, ru)
	count := 0
	for _, section := range view.Sections {
		for _, input := range section.Inputs {
			if input.Hint != "" {
				count++
				if input.Name != accountPasswordField || input.Hint != want {
					t.Fatalf("unexpected guidance for %s", input.Name)
				}
			}
		}
	}
	if count != 1 {
		t.Fatalf("expected one new password hint, got %d", count)
	}

	// Custom Argon2id max-byte limit must reflect dynamically in both EN and RU hints.
	wantEN256 := "Use at least 12 characters and at most 256 bytes."
	wantRU256 := "Используйте не менее 12 символов и не более 256 байт."
	customGuestEN := guestScreenBuilder{text: NewTranslator(t.Context(), "en"), maxPasswordBytes: 256}
	if got := customGuestEN.password(accountPasswordField, "Password").Hint; got != wantEN256 {
		t.Fatalf("unexpected EN 256-byte guest hint: %q", got)
	}
	customGuestRU := guestScreenBuilder{text: ru, maxPasswordBytes: 256}
	if got := customGuestRU.password(accountPasswordField, "Password").Hint; got != wantRU256 {
		t.Fatalf("unexpected RU 256-byte guest hint: %q", got)
	}
	customView := securityAccountView(accountSecurityState{Section: securitySectionName, MaxPasswordBytes: 256}, ru)
	found256 := false
	for _, section := range customView.Sections {
		for _, input := range section.Inputs {
			if input.Name == accountPasswordField && input.Hint == wantRU256 {
				found256 = true
			}
		}
	}
	if !found256 {
		t.Fatal("expected 256-byte RU hint in account security view")
	}
}

func TestNewPasswordIssue(t *testing.T) {
	limit := strings.Repeat("Ф", 36)
	if passwordIssue(limit, limit) != "" || passwordIssue(limit+"x", limit+"x") != lengthRequirementHint {
		t.Fatal("the upper limit is measured in UTF-8 bytes")
	}
	short := strings.Repeat("Ф", 11)
	if passwordIssue(short, short) != lengthRequirementHint || passwordIssue(limit, short) != "Passwords do not match." {
		t.Fatal("show a distinct message for mismatches and short passwords")
	}
}

func TestPasswordLengthErrorsUseTheSameTemplateAsHints(t *testing.T) {
	const setupLabel, resetSubmit = "Setup token", "Save new password"
	hasher, err := adminauth.NewPasswordHasher(adminauth.PasswordHasherConfig{Algorithm: adminauth.HashArgon2id, MaxBytes: 240})
	if err != nil {
		t.Fatal(err)
	}
	ctx := adminauth.WithPasswordHasher(t.Context(), hasher)
	ctx = panelweb.WithLocaleOptions(ctx, locale.Options{Messages: map[string]map[string]string{
		"ru": {
			lengthRequirementHintFmt:                            "Лимит пароля · %d байт",
			"Use at least 12 characters and at most 240 bytes.": "wrong expanded key",
			setupLabel: "Код установки", "Create administrator": "Создать аккаунт",
			"Reset code": "Код для сброса", resetSubmit: "Сохранить новый пароль",
		},
	}})
	translate := NewTranslator(ctx, "ru")
	tooLong := strings.Repeat("x", 241)
	issue := passwordIssueFor(ctx, tooLong, tooLong)
	params := guestScreenParams{
		screen: guestSecurity, text: translate, maxPasswordBytes: hasher.MaxPasswordBytes(),
		data: map[string]any{"Reset": true, viewMessage: issue},
	}
	reset := makeGuestScreen(params)
	const want = "Лимит пароля · 240 байт"
	if reset.Message != want || reset.Forms[0].Fields[1].Hint != want ||
		reset.Forms[0].Fields[0].Label != "Код для сброса" || reset.Forms[0].Submit != "Сохранить новый пароль" {
		t.Fatalf("reset form: %+v", reset)
	}
	params.screen, params.data = guestSetup, nil
	setup := makeGuestScreen(params).Forms[0]
	if setup.Submit != "Создать аккаунт" || setup.Fields[1].Hint != want || setup.Fields[3].Label != "Код установки" {
		t.Fatalf("setup form: %+v", setup)
	}
	account := securityAccountView(accountSecurityState{Message: issue, MaxPasswordBytes: hasher.MaxPasswordBytes()}, translate)
	if account.Message != want {
		t.Fatalf("account message = %q", account.Message)
	}
}
