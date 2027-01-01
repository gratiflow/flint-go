//nolint:testpackage // Exercise the internal history and response policies.
package adminauth

import (
	"net/url"
	"testing"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/locale"
)

func TestGuestHistoryURLUsesOnlyValidatedNavigationState(t *testing.T) {
	tests := []struct {
		name, request, want string
		data                map[string]any
		loginPage           bool
	}{
		{
			name:    "a validated lost-phone view keeps its mode and drops credentials",
			request: "/panel/auth/factor?recovery=1&token=secret&code=private",
			want:    "/panel/auth/factor?recovery=1", data: map[string]any{"LostPhone": true},
		},
		{
			name:    "new login attempt replaces raw destination and drops unrelated data",
			request: "/panel/login?lang=en&return_to=%2Fpanel%2Fsettings&attempt=untrusted&code=secret",
			want:    "/panel/login?attempt=saved&lang=en",
			data:    map[string]any{"attempt": "saved"}, loginPage: true,
		},
		{
			name:    "invalid password response keeps its validated form attempt",
			request: "/panel/login", want: "/panel/login?attempt=saved",
			data: map[string]any{"attempt": "saved"}, loginPage: true,
		},
		{
			name:    "unknown attempt is removed",
			request: "/panel/login?lang=ru&attempt=other-session",
			want:    "/panel/login?lang=ru", loginPage: true,
		},
		{
			name:    "SSO retains only identifiers verified for this request",
			request: "/panel/auth/sso?attempt=saved&fresh=1&linkIntent=other-session&code=secret",
			want:    "/panel/auth/sso?attempt=saved&fresh=1",
			data:    map[string]any{"SSOAttempt": "saved", "SSOLinkIntent": "bound"},
		},
		{
			name:    "other responses cannot mint URL state",
			request: "/panel/auth/recover?token=secret",
			want:    "/panel/auth/recover", data: map[string]any{"attempt": "saved"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, err := url.ParseRequestURI(tt.request)
			if err != nil {
				t.Fatal(err)
			}
			if got := guestHistoryURL(target, tt.data, tt.loginPage, locale.Options{}); got != tt.want {
				t.Errorf("page URL = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPrivateAdminResponsePreservesNoReferrer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ supplied, want string }{
		{"", "strict-origin"},
		{"unsafe-url", "strict-origin"},
		{"no-referrer", "no-referrer"},
	} {
		response := privateAdminResponse(nil, func(*web.Request) *web.Response {
			result := web.JSON(true)
			if tc.supplied != "" {
				result.WithHeader("Referrer-Policy", tc.supplied)
			}
			return result
		})
		if got := response.Header.Get("Referrer-Policy"); got != tc.want {
			t.Errorf("handler policy %q: got %q, want %q", tc.supplied, got, tc.want)
		}
		if response.Header.Get("Cache-Control") != "private, no-store" || response.Header.Get("X-Frame-Options") != "DENY" {
			t.Errorf("handler policy %q: missing private response headers", tc.supplied)
		}
	}
}
