//nolint:testpackage // Exercise private form descriptions before they are handed to the client.
package adminauth

import (
	"strings"
	"testing"
)

func TestNewPasswordGuidance(t *testing.T) {
	b := guestScreenBuilder{lang: "ru"}
	want := "Используйте не менее 12 символов и не более 72 байт."
	if b.password(accountPasswordField, "Password").Hint != want || b.password(securityConfirmField, "Confirm password").Hint != "" {
		t.Fatal("the new password field alone should describe both limits")
	}
	view := securityAccountView(accountSecurityState{Section: securitySectionName}, "ru")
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
	customGuestEN := guestScreenBuilder{lang: "en", maxPasswordBytes: 256}
	if got := customGuestEN.password(accountPasswordField, "Password").Hint; got != wantEN256 {
		t.Fatalf("unexpected EN 256-byte guest hint: %q", got)
	}
	customGuestRU := guestScreenBuilder{lang: "ru", maxPasswordBytes: 256}
	if got := customGuestRU.password(accountPasswordField, "Password").Hint; got != wantRU256 {
		t.Fatalf("unexpected RU 256-byte guest hint: %q", got)
	}
	customView := securityAccountView(accountSecurityState{Section: securitySectionName, MaxPasswordBytes: 256}, "ru")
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
