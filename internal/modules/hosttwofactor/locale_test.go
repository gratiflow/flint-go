//nolint:testpackage // Check native authentication errors at the JSON response boundary.
package hosttwofactor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.laravel.com/auth"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

func TestTwoFactorSettingsErrorsTranslateOnce(t *testing.T) {
	ctx := panelweb.WithLocaleOptions(t.Context(), locale.Options{
		Default: "ru", Supported: locale.DefaultSupported(), Messages: map[string]map[string]string{
			"ru": {
				"Error": "Ошибка входа", invalidCodeMsg: "Проверьте код",
				"Too many attempts. Please try again in %d seconds.":  "Повторите через %d сек.",
				"Повторите через 31 сек.":                             "wrong expanded key",
				"Your two-factor settings changed. Please try again.": "Настройки изменились",
				"provider response": "private mapping",
			},
		},
	})
	r := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/settings/two-factor", nil))
	r.Header.Set("Accept", "application/json")
	h := handler[auth.TwoFactorAuthenticatable]{}
	for _, tc := range []struct {
		err            error
		status         int
		message, retry string
	}{
		{
			&web.InputError{Fields: validation.Errors{{Field: "code", Messages: []string{"Already translated"}}}},
			http.StatusUnprocessableEntity, "Проверьте код", "",
		},
		{
			&web.Error{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"31"}}},
			http.StatusTooManyRequests, "Повторите через 31 сек.", "31",
		},
		{
			&web.Error{Status: http.StatusConflict, Message: "Your two-factor settings changed. Please try again."},
			http.StatusConflict, "Настройки изменились", "",
		},
		{
			&web.Error{Status: http.StatusForbidden, Message: "provider response"},
			http.StatusForbidden, "provider response", "",
		},
	} {
		res := h.renderSettingsError(r, nil, tc.err)
		var result panelweb.MutationError
		if err := json.Unmarshal(res.Body, &result); err != nil {
			t.Fatal(err)
		}
		if res.Status != tc.status || res.Header.Get("Retry-After") != tc.retry || result.Message != tc.message ||
			result.Notification == nil || result.Notification.Title != "Ошибка входа" || result.Notification.Message != tc.message {
			t.Errorf("expected %d (%q), got %d: %s", tc.status, tc.message, res.Status, res.Body)
		}
	}
}
