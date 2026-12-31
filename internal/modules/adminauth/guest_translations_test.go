//nolint:testpackage // Check private guest forms and labels before encoding the document.
package adminauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

func TestGuestLanguageAndFormTranslations(t *testing.T) {
	const invalidLogin = "Email or password is incorrect."
	client := laraveltest.New(t, laravel.Options{Translations: fstest.MapFS{
		"ru.json": {Data: []byte(`{"Password":"Пароль приложения","Email":"Адрес приложения"}`)},
	}})
	opts := locale.Options{Default: "ru", Messages: map[string]map[string]string{
		"ru": {"Email": "Адрес панели", invalidLogin: "Проверьте данные для входа"},
		"en": {"Email": "Office email"},
	}}
	for _, tc := range []struct{ query, cookie, browser, email, password, message string }{
		{"ru", "en", "en", "Адрес панели", "Пароль приложения", "Проверьте данные для входа"},
		{"xx", "en", "ru", "Office email", "Password", invalidLogin},
		{"", "xx", "en-US, ru", "Office email", "Password", invalidLogin},
		{"", "", "xx, en", "Адрес панели", "Пароль приложения", "Проверьте данные для входа"},
	} {
		req := httptest.NewRequestWithContext(client.Context(), http.MethodGet, "/admin/login?lang="+tc.query, nil)
		req.Header.Set("Cookie", authLanguageCookie+"="+tc.cookie)
		req.Header.Set("Accept-Language", tc.browser)
		req.Header.Set("X-Flint-Locale", "en")
		r := guestPresentation(web.NewRequest(req).WithContext(client.Context()), false, opts)
		screen := makeGuestScreen(guestScreenParams{
			text: NewTranslator(r.Context(), GuestLanguage(r)), screen: guestLogin,
			data: map[string]any{"message": invalidLogin},
		})
		fields := screen.Forms[0].Fields
		if fields[0].Label != tc.email || fields[1].Label != tc.password || screen.Message != tc.message {
			t.Errorf("query %q, cookie %q, browser %q: %#v", tc.query, tc.cookie, tc.browser, screen)
		}
	}
}

func TestGuestLanguageBeforeGuestPresentation(t *testing.T) {
	opts := locale.Options{Default: "es", Supported: []locale.Spec{{Code: "es"}, {Code: "de"}, {Code: "pt-BR"}}}
	ctx := panelweb.WithLocaleOptions(t.Context(), opts)
	for _, tc := range []struct{ query, cookie, browser, want string }{
		{"pt-br", "de", "es", "pt-BR"},
		{"en", "de", "pt-BR", "de"},
		{"", "ru", "de-DE,es", "de"},
		{"", "", "ru,de", "es"},
	} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin?lang="+tc.query, nil)
		req.Header.Set("Cookie", authLanguageCookie+"="+tc.cookie)
		req.Header.Set("Accept-Language", tc.browser)
		req.Header.Set("X-Flint-Locale", "pt-BR")
		if got := GuestLanguage(web.NewRequest(req)); got != tc.want {
			t.Errorf("query %q, cookie %q, browser %q: early guest locale %q, want %q", tc.query, tc.cookie, tc.browser, got, tc.want)
		}
	}
}

func TestSSOReauthenticationLabels(t *testing.T) {
	view := securityAccountView(accountSecurityState{
		SSOOnly: true, SSOReauthURL: "/login", Section: securitySectionName,
	}, NewTranslator(t.Context(), "ru-KZ"))
	if view.LockedMessage != "Подтвердите личность через SSO, чтобы изменить привязанные провайдеры." ||
		view.LoginLabel != "Войти снова через SSO" {
		t.Fatalf("untranslated SSO prompt: %q, %q", view.LockedMessage, view.LoginLabel)
	}
}

func TestGuestSSOTemplatesTranslateBeforeSubstitution(t *testing.T) {
	const provider = "One <SSO> {provider}"
	ctx := panelweb.WithLocaleOptions(t.Context(), locale.Options{Messages: map[string]map[string]string{
		"ru": {
			"Sign in with {provider}": "Вход · {provider}", "{provider} MFA required": "Подтвердите вход · {provider}",
			"Accept invitation with {provider}":          "Приглашение · {provider}",
			"Set up two-step verification in {provider}": "Настроить · {provider}",
			"Start a fresh {provider} sign-in":           "Ещё раз · {provider}",
			"Вход · " + provider:                         "private expanded login",
			provider:                                     "private provider", "private token": "private mapping",
		},
	}})
	params := guestScreenParams{
		screen: guestLogin, text: NewTranslator(ctx, "ru"),
		data: map[string]any{"providers": []ssoLoginOption{
			{Label: provider, URL: "/start"}, {Label: provider, Action: "/sso", CSRF: "private token"},
		}},
	}
	login := makeGuestScreen(params)
	if login.Forms[0].Submit != "Вход · "+provider || login.Links[0].Label != "Вход · "+provider ||
		login.Forms[0].Hidden[ssoCSRFField] != "private token" {
		t.Fatal("login translated the provider, expanded label or private field")
	}
	params.screen, params.title = guestSecurity, "Sign in with {provider}"
	params.data = map[string]any{"SSOLabel": provider, "SSO": true, "SSOInviteIntent": "private token"}
	invite := makeGuestScreen(params)
	if invite.Title != "Вход · "+provider || invite.Forms[0].Submit != "Приглашение · "+provider ||
		invite.Forms[0].Hidden["inviteIntent"] != "private token" {
		t.Fatal("SSO invitation title, submit label or intent was changed after substitution")
	}
	params.title = "{provider} MFA required"
	params.data = map[string]any{"SSOLabel": provider, "SSODenied": true, "SSOSettings": "/settings", "SSORetryURL": "/retry"}
	denied := makeGuestScreen(params)
	if denied.Title != "Подтвердите вход · "+provider || denied.Links[0].Label != "Настроить · "+provider ||
		denied.Links[1].Label != "Ещё раз · "+provider || denied.Links[1].URL != "/retry" {
		t.Fatalf("unexpected SSO denial: %+v", denied)
	}
}

func TestGuestSecurityTranslationsAndParameters(t *testing.T) {
	const retry = "Too many attempts. Please try again in %d seconds."
	const provider = "Sign in with {provider}"
	const keyHint = "Enter this setup key in your authenticator and choose a time-based code."
	const codeHint = "Store these codes privately. Each works once."
	for _, tc := range []struct{ delay, signIn, wantDelay, wantSignIn string }{
		{"Через %d сек.", "Вход · {provider}", "Через 13 сек.", "Вход · One"},
		{"Без времени", "Без имени", "Слишком много попыток. Повторите через 13 с.", "Войти через One"},
		{"%s", "{other}", "Слишком много попыток. Повторите через 13 с.", "Войти через One"},
		{"%d %d", "{provider} {provider}", "Слишком много попыток. Повторите через 13 с.", "Войти через One"},
		{"%d %s", "{provider} {other}", "Слишком много попыток. Повторите через 13 с.", "Войти через One"},
	} {
		ctx := panelweb.WithLocaleOptions(t.Context(), locale.Options{Messages: map[string]map[string]string{
			"ru": {
				retry: tc.delay, provider: tc.signIn, "Verify": "Проверить код", "Verification code": "Код входа",
				keyHint: "Сохраните ключ", codeHint: "Сохраните коды", "secret": "private data",
				"host notice": "private notice", "host error": "private error",
			},
		}})
		translate := NewTranslator(ctx, "ru")
		opts := GuestDocumentOptions{
			RetryAfterSeconds: 13, Key: "secret", Notice: "host notice",
			Forms: []GuestDocumentForm{{Submit: "Verify", Fields: []GuestDocumentField{{Label: "Verification code", Value: "secret"}}}},
		}
		screen := buildGuestDocumentScreen(translate, "/admin", authAppearance{}, opts)
		labels := guestDocumentLabels(translate, screen)
		if screen.Message != tc.wantDelay || translate.provider(provider, "One") != tc.wantSignIn ||
			screen.Forms[0].Submit != "Проверить код" || screen.Forms[0].Fields[0].Label != "Код входа" ||
			screen.Forms[0].Fields[0].Value != "secret" || screen.Key != "secret" || screen.Notice != "host notice" ||
			len(labels) != 1 || labels[keyHint] != "Сохраните ключ" {
			t.Errorf("failed to translate or validate %q, %q", tc.delay, tc.signIn)
		}
		recovery := buildGuestDocumentScreen(translate, "/admin", authAppearance{}, GuestDocumentOptions{
			Codes: []string{"secret"}, Message: "host error",
		})
		labels = guestDocumentLabels(translate, recovery)
		if recovery.Codes[0] != "secret" || recovery.Message != "host error" ||
			len(labels) != 1 || labels[codeHint] != "Сохраните коды" {
			t.Fatal("recovery code display must keep external text and translate only its own labels")
		}
	}
}
