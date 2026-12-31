package flint_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

func TestLocaleOptionsCustomLanguagesAndMessages(t *testing.T) {
	options := flint.LocaleOptions{
		Default: "en",
		Supported: []flint.LocaleSpec{
			{Code: "en", Label: "English", ShortLabel: "EN", Dir: "ltr"},
			{Code: "ru", Label: "Русский", ShortLabel: "RU", Dir: "ltr"},
			{Code: "de", Label: "Deutsch", ShortLabel: "DE", Dir: "ltr"},
			{Code: "pt-BR", Label: "Português (Brasil)", ShortLabel: "PT", Dir: "ltr"},
			{Code: "ar", Label: "العربية", ShortLabel: "AR", Dir: "rtl"},
		},
		Messages: map[string]map[string]string{
			"de": {
				"Save":                                  "Speichern",
				"Error":                                 "Fehler",
				"The operation could not be completed.": "Der Vorgang konnte nicht abgeschlossen werden.",
			},
			"pt": {
				"Save": "Guardar",
			},
			"pt-BR": {
				"Save": "Salvar",
			},
		},
	}
	client := newSettingsClient(t, flint.Dashboard(), flint.Settings(), flint.Locale(options))
	client.Command("migrate --force").AssertSuccessful()

	client.Get("/admin").AssertOK().AssertInertia("Flint/Dashboard").
		AssertProp("locale", "en").
		AssertProp("locales.0.code", "en").
		AssertProp("locales.2.code", "de").
		AssertProp("locales.3.code", "pt-BR").
		AssertProp("locales.4.dir", "rtl")

	// Save a regional BCP-47 locale (tests >2-char storage and custom validation).
	client.PostJSON("/admin/locale", map[string]string{"locale": "pt-BR"}).AssertOK().
		AssertJSONPath("locale", "pt-BR").
		AssertJSONPath("localeRevision", "1")

	client.Get("/admin").AssertOK().AssertInertia("Flint/Dashboard").
		AssertProp("locale", "pt-BR").
		AssertProp("localeMessages.Save", "Salvar")

	// Switch to German and verify server-translated feedback catalog.
	deResp := client.PostJSON("/admin/locale", map[string]string{"locale": "de"}).AssertOK().
		AssertJSONPath("locale", "de")
	var payload struct {
		FeedbackMessages map[string]panelweb.Notification `json:"feedbackMessages"`
	}
	if err := json.Unmarshal([]byte(deResp.Body), &payload); err != nil {
		t.Fatalf("decode locale response: %v", err)
	}
	notice := payload.FeedbackMessages["The operation could not be completed."]
	if notice.Title != "Fehler" || notice.Message != "Der Vorgang konnte nicht abgeschlossen werden." {
		t.Fatalf("unexpected German notice: %+v", notice)
	}

	// Unsupported locale fails with 422 and accurate error wording.
	client.PostJSON("/admin/locale", map[string]string{"locale": "fr"}).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertJSONPath("message", "Choose a supported language.")
}

func TestLocaleOptionsFallbackWhenStoredLocaleRemoved(t *testing.T) {
	first := flint.LocaleOptions{
		Supported: []flint.LocaleSpec{
			{Code: "en", Label: "English"},
			{Code: "de", Label: "Deutsch"},
		},
	}
	client := newSettingsClient(t, flint.Dashboard(), flint.Locale(first))
	client.Command("migrate --force").AssertSuccessful()
	client.PostJSON("/admin/locale", map[string]string{"locale": "de"}).AssertOK()

	// Simulate an installation where a stored locale was later removed from Supported.
	if _, err := db.Table("flint_user_locale").Update(client.Context(), map[string]any{"locale": "es"}); err != nil {
		t.Fatalf("update stored locale: %v", err)
	}
	client.Get("/admin").AssertOK().AssertInertia("Flint/Dashboard").AssertProp("locale", "en")
}

func TestLocaleOptionsValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		wantErr string
		modules []flint.Module
	}{
		{
			name:    "too many options",
			wantErr: "at most one Options value",
			modules: []flint.Module{flint.Locale(flint.LocaleOptions{}, flint.LocaleOptions{})},
		},
		{
			name:    "invalid locale code",
			wantErr: "invalid locale code",
			modules: []flint.Module{flint.Locale(flint.LocaleOptions{
				Supported: []flint.LocaleSpec{{Code: "bad locale!", Label: "Bad"}},
			})},
		},
		{
			name:    "duplicate locale code ignoring case",
			wantErr: "duplicate locale code",
			modules: []flint.Module{flint.Locale(flint.LocaleOptions{
				Supported: []flint.LocaleSpec{
					{Code: "pt-BR", Label: "Portuguese"},
					{Code: "pt-br", Label: "Portuguese duplicate"},
				},
			})},
		},
		{
			name:    "missing label",
			wantErr: "requires a label",
			modules: []flint.Module{flint.Locale(flint.LocaleOptions{
				Supported: []flint.LocaleSpec{{Code: "de", Label: "   "}},
			})},
		},
		{
			name:    "invalid dir",
			wantErr: "invalid dir",
			modules: []flint.Module{flint.Locale(flint.LocaleOptions{
				Supported: []flint.LocaleSpec{{Code: "ar", Label: "Arabic", Dir: "vertical"}},
			})},
		},
		{
			name:    "default not in supported",
			wantErr: "not in supported locales",
			modules: []flint.Module{flint.Locale(flint.LocaleOptions{
				Default:   "fr",
				Supported: []flint.LocaleSpec{{Code: "de", Label: "Deutsch"}},
			})},
		},
		{
			name:    "invalid messages key",
			wantErr: "invalid locale messages key",
			modules: []flint.Module{flint.Locale(flint.LocaleOptions{
				Messages: map[string]map[string]string{"not valid": {"Save": "x"}},
			})},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertStartupError(t, flint.New(panelConfig(), tc.modules...), tc.wantErr)
		})
	}
}

func TestNoticeLocaleAcceptsBCP47Header(t *testing.T) {
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin", http.NoBody)
	httpReq.Header.Set("X-Flint-Locale", "pt-BR")
	req := web.NewRequest(httpReq)
	if got := panelweb.NoticeLocale(req); got != "pt-BR" {
		t.Fatalf("NoticeLocale = %q, want %q", got, "pt-BR")
	}

	badHTTP := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin", http.NoBody)
	badHTTP.Header.Set("X-Flint-Locale", "invalid locale!")
	badReq := web.NewRequest(badHTTP)
	if got := panelweb.NoticeLocale(badReq); got != "en" {
		t.Fatalf("NoticeLocale(invalid) = %q, want %q", got, "en")
	}
}

func TestLocalizedConflictPreservesCode(t *testing.T) {
	const text = "Record changed"
	cfg, err := locale.NormalizeOptions(locale.Options{Default: "ru", Messages: map[string]map[string]string{
		"ru": {"Error": "Ошибка изменения", text: "Заказ уже изменён"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/admin/orders/1", nil))
	r = r.WithContext(panelweb.WithLocaleOptions(r.Context(), cfg))
	res := panelweb.CodedResponseError(r, http.StatusConflict, "revision_conflict", text)
	var body panelweb.MutationError
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatal(err)
	}
	if res.Status != http.StatusConflict || body.Code != "revision_conflict" || body.Message != text ||
		body.Notification == nil || body.Notification.Title != "Ошибка изменения" || body.Notification.Message != "Заказ уже изменён" {
		t.Fatalf("unexpected conflict %d: %+v", res.Status, body)
	}
}

func TestNavigationCopiesUseNativeTitles(t *testing.T) {
	menu, report := protectedNavigation()
	detail := flint.Page(flint.PageOptions{
		ID: "detail", Title: "Receipt", Path: "/receipt", Parent: "host.report", Component: "Host/Dashboard",
	})
	p := flint.New(panelConfig(), menu, report, detail, flint.Search(), flint.Breadcrumbs(), flint.Locale())
	options := appearanceAppOptions(t, p, "native_")
	options.Translations = fstest.MapFS{"ru.json": &fstest.MapFile{
		Data: []byte(`{"flint.nav.host.report":"Отчёт","flint.nav.host.private":"Скрытый раздел"}`),
	}}
	c := laraveltest.New(t, options)
	c.Command("migrate --force").AssertSuccessful()
	page := c.Get("/admin/receipt").AssertOK().AssertInertia("Host/Dashboard")
	page.AssertProp("breadcrumbs.1.titles.ru", "Отчёт").AssertProp("page.back.titles.ru", "Отчёт")
	for _, prop := range []string{"navigation", "searchItems"} {
		found := false
		for _, item := range page.Prop[[]flint.NavigationItem](prop) {
			if item.ID == "host.private" {
				t.Fatalf("private destination in %s", prop)
			}
			if item.ID == "host.report" {
				found = item.Titles["ru"] == "Отчёт"
			}
		}
		if !found {
			t.Errorf("missing report translation in %s", prop)
		}
	}
}

func TestPanelNativeClientCatalog(t *testing.T) {
	p := flint.New(panelConfig(), flint.Dashboard(), flint.Locale())
	options := appearanceAppOptions(t, p, "native_")
	options.Translations = fstest.MapFS{"ru.json": &fstest.MapFile{
		Data: []byte(`{
			"Save":"Записать", "Could not refresh the list.":"Обновите список", "Internal":"private-laravel-key",
			"Record changed":"Запись уже обновлена",
			"Compare your changes with the current record.":"Сверьте изменения перед записью",
			"Review the current record before deleting it.":"Проверьте запись перед удалением"
		}`),
	}}
	c := laraveltest.New(t, options)
	c.Command("migrate --force").AssertSuccessful()
	c.Get("/admin").AssertOK().AssertProp("localeMessages", map[string]any{}).AssertDontSee("private-laravel-key")
	c.PostJSON("/admin/locale", map[string]string{"locale": "ru"}).AssertOK().AssertSee("Обновите список")
	c.Get("/admin").AssertOK().AssertProp("localeMessages.Save", "Записать").AssertDontSee("private-laravel-key").
		AssertProp("localeMessages.Record changed", "Запись уже обновлена").
		AssertSee("Сверьте изменения перед записью").AssertSee("Проверьте запись перед удалением")
	c.PostJSON("/admin/locale", map[string]string{"locale": "en"}).AssertOK()
	c.Get("/admin").AssertOK().AssertProp("localeMessages", map[string]any{}).AssertDontSee("Записать")
}

func TestFailurePageUsesResolvedLocale(t *testing.T) {
	fail := flint.Module{
		ID: "host.failures",
		Share: func(r *web.Request, state *flint.PanelState) error {
			state.Props["hostOnly"] = "private shared value"
			if r.Header.Get("X-Test-Fail-Share") != "" {
				return resource.ErrInvalidQuery
			}
			return nil
		},
		Routes: []flint.Route{{
			Method: http.MethodGet, Path: "/fail",
			Handler: func(*web.Request) *web.Response { return web.Abort(http.StatusInternalServerError) },
		}},
	}
	locale := flint.Locale(flint.LocaleOptions{Messages: map[string]map[string]string{
		"ru": {"Return to dashboard": "Назад на главную", "Save": "Закрытое сообщение"},
	}})
	c := newSettingsClient(t, flint.Dashboard(), locale, fail)
	c.Command("migrate --force").AssertSuccessful()
	c.PostJSON("/admin/locale", map[string]string{"locale": "ru"}).AssertOK()
	c.Get("/admin").AssertOK().AssertProp("locale", "ru").AssertProp("hostOnly", "private shared value")
	version := c.WithHeader("X-Inertia", "true").Get("/admin").AssertStatus(http.StatusConflict).Header.Get("X-Inertia-Version")
	visit := c.WithHeader("X-Inertia", "true").WithHeader("X-Inertia-Version", version)
	for _, client := range []*laraveltest.Client{c, visit, c.WithHeader("X-Test-Fail-Share", "yes")} {
		client.Get("/admin/fail").AssertStatus(http.StatusInternalServerError).AssertInertia("Flint/Error").
			AssertProp("locale", "ru").AssertProp("localeMessages.Return to dashboard", "Назад на главную").
			AssertPropMissing("hostOnly").AssertPropMissing("localeMessages.Save")
	}
	c.PostJSON("/admin/locale", map[string]string{"locale": "en"}).AssertOK()
	c.Get("/admin/fail").AssertStatus(http.StatusInternalServerError).AssertProp("locale", "en").AssertDontSee("Назад на главную")
}
