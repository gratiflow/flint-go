package adminauth //nolint:testpackage // Check the private guest screen before rendering.

import (
	"slices"
	"testing"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

func TestInvitationSubmitLocale(t *testing.T) {
	providers := []guestChoice{{Value: "one", Label: "One"}, {Value: "two", Label: "Two"}}
	for _, tc := range []struct{ lang, password, sso, provider string }{
		{"en", "Set password", "Continue with SSO", "SSO provider"},
		{"ru", "Задать пароль", "Продолжить через SSO", "Провайдер SSO"},
	} {
		for _, sso := range []bool{false, true} {
			b := guestScreenBuilder{
				text: NewTranslator(t.Context(), tc.lang), data: map[string]any{guestSSOOnlyKey: sso, "ssoChoices": providers},
			}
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

func TestInvitationOverridesOnlyLabels(t *testing.T) {
	const proof = "private-invitation-code"
	const submit, mismatch = "Set password", "The passwords do not match."
	providers := []guestChoice{{Value: "one", Label: "One"}, {Value: "two", Label: "Two"}}
	ctx := panelweb.WithLocaleOptions(t.Context(), locale.Options{Messages: map[string]map[string]string{
		"ru": {
			submit: "Придумайте пароль", "Continue with SSO": "Выбрать способ входа",
			"SSO provider": "Служба входа", mismatch: "Проверьте пароль",
			"One": "private provider mapping", proof: "private proof mapping",
		},
		"ru-kz": {"Invitation code": "Ваш код", "Password": "Password"},
	}})
	params := guestScreenParams{
		text: NewTranslator(ctx, "ru-KZ"), screen: guestInvitation, title: "Accept administrator invitation",
		data: map[string]any{guestProofField: proof, "feedback": mismatch, "ssoChoices": providers},
	}
	view := makeGuestScreen(params)
	form := view.Forms[0]
	if view.Message != "Проверьте пароль" || form.Submit != "Придумайте пароль" ||
		form.Fields[0].Label != "Ваш код" || form.Fields[0].Value != proof || !form.Fields[0].Concealed ||
		form.Fields[1].Label != "Password" || form.Fields[2].Label != "Повторите пароль" {
		t.Fatal("invitation did not preserve the proof or resolve exact, base and built-in translations")
	}
	params.data[guestSSOOnlyKey] = true
	sso := makeGuestScreen(params).Forms[0]
	if sso.Submit != "Выбрать способ входа" || sso.Fields[1].Label != "Служба входа" ||
		!slices.Equal(sso.Fields[1].Choices, providers) || sso.Fields[1].Choices[0].Label != "One" {
		t.Fatal("SSO invitation must translate the controls without translating provider names")
	}
}
