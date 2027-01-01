package main_test

import (
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- RFC 6238 TOTP uses HMAC-SHA1.
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
)

var starterGuestDocRE = regexp.MustCompile(`<script type="application/json" id="flint-document-data">(.*?)</script>`)

func starterTOTP(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatalf("decode totp secret: %v", err)
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, raw)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

func TestStarterHostTwoFactorFlow(t *testing.T) {
	t.Parallel()
	const recovery = "/account/verified-recovery"
	env := databaseEnv(t, "memory").With(map[string]string{
		"FLINT_INDEPENDENT_AUTH":      "false",
		"FLINT_HOST_2FA_RECOVERY_URL": recovery,
		"FLINT_CONFIRMATION_WINDOW":   "15m",
	})
	app := laraveltest.New(t, bootstrap.Options(env))
	app.Command("migrate --force").AssertSuccessful()
	app.Command("db:seed demo --force").AssertSuccessful()

	client := app.WithoutRedirects()
	csrf := client.Get("/login").AssertOK().Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {seeders.DemoEmail}, "password": {seeders.DemoPassword},
	}).AssertRedirect("/")

	settings := client.Get("/admin/settings/two-factor").AssertOK()
	settings.AssertInertia("Flint/Settings/Security")
	csrf = settings.Request.Session().Token()

	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {seeders.DemoPassword},
	}).AssertRedirect("/admin/settings/two-factor/setup")

	setupRes := client.Get("/admin/settings/two-factor/setup").AssertOK()
	match := starterGuestDocRE.FindStringSubmatch(setupRes.Body)
	if len(match) != 2 {
		t.Fatalf("missing guest setup document")
	}
	var doc struct {
		View struct {
			QR    string   `json:"qr"`
			Key   string   `json:"key"`
			Codes []string `json:"codes"`
		} `json:"view"`
	}
	if err := json.Unmarshal([]byte(match[1]), &doc); err != nil {
		t.Fatalf("parse setup doc: %v", err)
	}
	if !strings.HasPrefix(doc.View.QR, "data:image/png;base64,") || doc.View.Key == "" {
		t.Fatal("expected a PNG QR code and a setup key")
	}
	csrf = setupRes.Request.Session().Token()

	code := starterTOTP(t, doc.View.Key, time.Now())
	confirmRes := client.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {csrf}, "action": {"confirm"}, "code": {code},
	}).AssertOK()
	confirmMatch := starterGuestDocRE.FindStringSubmatch(confirmRes.Body)
	if len(confirmMatch) != 2 {
		t.Fatalf("missing recovery codes document")
	}
	if err := json.Unmarshal([]byte(confirmMatch[1]), &doc); err != nil {
		t.Fatalf("parse recovery codes doc: %v", err)
	}
	if len(doc.View.Codes) != 8 {
		t.Fatalf("expected 8 recovery codes, got %d", len(doc.View.Codes))
	}
	csrf = confirmRes.Request.Session().Token()
	// All three settings routes use one client page with different policies.
	client.Get("/admin/settings/security").AssertOK().AssertInertia("Flint/Settings/Security")
	client.Get("/admin/settings/confirm").AssertOK().AssertInertia("Flint/Settings/Security")
	client.Get("/admin/settings/two-factor").AssertOK().AssertProp("accountSecurity.sections.0.links.0.url", recovery)
	const notices = "/admin/notifications/items"
	client.GetJSON(notices).AssertOK().AssertJSONPath("unread", 1).
		AssertJSONPath("items.0.title", "New recovery codes generated")

	// Sign out and verify host login redirects to /two-factor-challenge.
	client.Post("/logout", url.Values{"_token": {csrf}}).AssertRedirect("/login")
	csrf = client.Get("/login").AssertOK().Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {seeders.DemoEmail}, "password": {seeders.DemoPassword},
	}).AssertRedirect("/two-factor-challenge")

	chPage := client.Get("/two-factor-challenge").AssertOK()
	chPage.AssertSee(recovery)
	csrf = chPage.Request.Session().Token()
	client.Post("/two-factor-challenge", url.Values{
		"_token": {csrf}, "code": {doc.View.Codes[0]},
	}).AssertRedirect("/")

	// Disable 2FA cleanly.
	csrf = client.Get("/admin/settings/two-factor").AssertOK().Request.Session().Token()
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"disable"}, "current": {seeders.DemoPassword},
	}).AssertRedirect("/admin/settings/two-factor")
	client.GetJSON(notices).AssertOK().AssertJSONPath("unread", 2).
		AssertJSONPath("items.0.title", "Two-factor authentication disabled")
}

func TestStarterHostTwoFactorRequiredMode(t *testing.T) {
	t.Parallel()
	env := databaseEnv(t, "memory").With(map[string]string{
		"FLINT_INDEPENDENT_AUTH":  "false",
		"FLINT_HOST_2FA_REQUIRED": "true",
	})
	app := laraveltest.New(t, bootstrap.Options(env))
	app.Command("migrate --force").AssertSuccessful()
	app.Command("db:seed demo --force").AssertSuccessful()

	client := app.WithoutRedirects()
	csrf := client.Get("/login").AssertOK().Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {seeders.DemoEmail}, "password": {seeders.DemoPassword},
	}).AssertRedirect("/")

	// Visiting /admin redirects to /admin/settings/two-factor until enrolled.
	client.Get("/admin").AssertRedirect("/admin/settings/two-factor")
	client.WithHeader("Accept", "application/json").Get("/admin").AssertStatus(http.StatusForbidden)
}
