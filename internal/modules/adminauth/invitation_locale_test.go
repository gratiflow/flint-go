package adminauth //nolint:testpackage // Check the private guest screen before rendering.

import (
	"slices"
	"testing"
)

func TestInvitationSubmitLocale(t *testing.T) {
	providers := []guestChoice{{Value: "one", Label: "One"}, {Value: "two", Label: "Two"}}
	for _, tc := range []struct{ lang, password, sso, provider string }{
		{"en", "Set password", "Continue with SSO", "SSO provider"},
		{"ru", "Задать пароль", "Продолжить через SSO", "Провайдер SSO"},
	} {
		for _, sso := range []bool{false, true} {
			b := guestScreenBuilder{lang: tc.lang, data: map[string]any{guestSSOOnlyKey: sso, "ssoChoices": providers}}
			b.invitation()
			f := b.Forms[0]
			if len(f.Fields) == 0 || f.Fields[0].Name != guestProofField {
				t.Fatalf("%s missing invitation code", tc.lang)
			}
			if sso {
				if f.Submit != tc.sso || f.Variant != guestSSOVariant || len(f.Fields) != 2 ||
					f.Fields[1].Name != providerQuery || f.Fields[1].Label != tc.provider || !slices.Equal(f.Fields[1].Choices, providers) {
					t.Fatalf("%s SSO invitation: %+v", tc.lang, f)
				}
			} else if f.Submit != tc.password || len(f.Fields) != 3 || f.Fields[1].Name != accountPasswordField ||
				f.Fields[2].Name != "confirmation" || f.Fields[1].Type != accountPasswordField || f.Fields[2].Type != accountPasswordField {
				t.Fatalf("%s local invitation: %+v", tc.lang, f)
			}
		}
	}
}
