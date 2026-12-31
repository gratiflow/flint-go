package adminauth_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/internal/flinttest"
)

func TestGuestLoginTranslatesOnlyThePrivateDocument(t *testing.T) {
	const heading = "Войти </script><script>пример</script>"
	const private = "private-catalog-marker"
	options := flint.LocaleOptions{
		Default: "en",
		Messages: map[string]map[string]string{
			"ru": {
				"Sign in to your account": heading,
				"Email":                   "Рабочий адрес",
				"Interface":               "Настройки входа",
				"Set password":            private,
				"Store these codes privately. Each works once.": private,
				"Private account data":                          private,
			},
		},
	}
	const manifest = `{
		"client": "react", "contract": 9,
		"pages": ["Flint/Root", "Flint/Error", "Flint/Guest", "Flint/Settings/Index",
			"Flint/Settings/Profile", "Flint/Settings/Security"],
		"slots": ["flint.profile", "flint.locale", "flint.settings.locale"]
	}`
	assets := fstest.MapFS{
		"flint-manifest.json": {Data: []byte(manifest)},
		"app.js":              {Data: []byte("// stub\n")},
		"style.css":           {Data: []byte("/* stub */\n")},
	}
	panel := flint.New(flint.Config{ClientFS: assets}, adminauth.Module(), flint.Locale(options))
	app := flinttest.New(t, panel)
	app.Command("migrate --force").AssertSuccessful()
	login := app.WithHeader("Accept-Language", "en").Get("/admin/login?lang=ru&code=secret").AssertOK()
	login.AssertInertia("Flint/Guest").AssertPropMissing("localeMessages").AssertPropMissing("feedbackMessages")
	const marker = `<script type="application/json" id="flint-document-data">`
	head, rest, found := strings.Cut(login.Body, marker)
	raw, page, closed := strings.Cut(rest, "</script>")
	if !found || !closed || !strings.Contains(head, "Войти &lt;/script&gt;") ||
		strings.Contains(login.Body, private) || strings.Contains(login.Body, "code=secret") ||
		strings.Contains(login.Body, "<script>пример") || strings.Contains(page, "Рабочий адрес") {
		t.Fatal("guest HTML must escape the title and keep other screens, request codes and translations out of the page")
	}
	var document struct {
		Language string            `json:"language"`
		Labels   map[string]string `json:"labels"`
		View     struct {
			Title string `json:"title"`
			Forms []struct {
				Submit string `json:"submit"`
				Fields []struct {
					Label string `json:"label"`
				} `json:"fields"`
			} `json:"forms"`
		} `json:"view"`
	}
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		t.Fatal(err)
	}
	view := document.View
	if document.Language != "ru" || document.Labels["Interface"] != "Настройки входа" ||
		view.Title != heading || len(view.Forms) != 1 || view.Forms[0].Submit != heading ||
		len(view.Forms[0].Fields) != 2 || view.Forms[0].Fields[0].Label != "Рабочий адрес" {
		t.Fatalf("unexpected guest login document: %+v", document)
	}
}
