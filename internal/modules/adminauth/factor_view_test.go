package adminauth //nolint:testpackage // Check the private account and guest form projections.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestRecoveryCodeWarnings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ lang, count, empty, warning string }{
		{"en", "Unused recovery codes remaining: %d.", "No unused recovery codes remain.", "Regenerate them now."},
		{
			"ru", "Осталось неиспользованных резервных кодов: %d.",
			"Неиспользованных резервных кодов не осталось.", "Перевыпустите их сейчас.",
		},
	} {
		translate := NewTranslator(t.Context(), tc.lang)
		for n := range 4 {
			lines := translate.RecoveryCodeStatus(n)
			notice := strings.Join(lines, " ")
			if !slices.Contains(lines, fmt.Sprintf(tc.count, n)) || strings.Contains(notice, tc.empty) != (n == 0) ||
				strings.Contains(notice, tc.warning) != (n == 1 || n == 2) {
				t.Errorf("wrong recovery notice at %d: %v", n, lines)
			}
		}
	}
}

func TestRecoveryLoginNeverRelaxesOtherAccountActions(t *testing.T) {
	t.Parallel()
	state := accountSecurityState{Section: securitySectionName, Factor: accountFactorView{
		CanConfigure: true, Replace: true, CanDisable: true, CodeLabel: "Verification or recovery code",
	}}
	for _, recent := range []bool{false, true} {
		state.RecoveryLogin = recent
		view := securityAccountView(state, NewTranslator(t.Context(), "en"))
		expected := map[string]bool{"setup_factor": !recent, "regenerate_codes": !recent, "password": true, "disable_factor": true}
		for _, section := range view.Sections {
			for _, button := range section.Buttons {
				wantCode, exists := expected[button.Action]
				password := slices.ContainsFunc(section.Inputs, func(input securityInput) bool {
					return input.Name == "current_password" && input.Type == "password" && input.Autocomplete == "current-password"
				})
				if !exists || !password ||
					slices.ContainsFunc(section.Inputs, func(input securityInput) bool { return input.Name == "code" }) != wantCode {
					t.Fatalf("wrong confirmation for %q", button.Action)
				}
				delete(expected, button.Action)
			}
		}
		if len(expected) != 0 {
			t.Fatalf("missing actions: %v", expected)
		}
	}
}
