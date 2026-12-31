package panelweb_test

import (
	"context"
	"testing"
	"testing/fstest"

	laravel "go.laravel.com"
	"go.laravel.com/lang"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

func TestLocalizeDescriptorUsesNativeLaravelLangAndPreservesExplicitOverrides(t *testing.T) {
	translations := fstest.MapFS{
		"ru.json": &fstest.MapFile{
			Data: []byte(`{
				"flint.resources.orders.title": "Заказы (из JSON)",
				"flint.resources.orders.fields.status": "Статус заказа",
				"Fulfillment": "Способ получения",
				"flint.resources.orders.tabs.main": "Основное",
				"flint.resources.orders.sections.shipping": "Доставка",
				"Paid": "Оплачен"
			}`),
		},
	}

	client := laraveltest.New(t, laravel.Options{Translations: translations})
	ctx := lang.WithLocale(client.Context(), "ru")

	desc := resource.Descriptor{
		Key:   "orders",
		Title: "Orders",
		Fields: []resource.Field{
			{
				Key:   "status",
				Label: "Status",
				Badges: map[string]resource.Badge{
					"paid": {Label: "Paid", Tone: "success"},
				},
			},
			{
				Key:   "fulfillment",
				Label: "Fulfillment",
			},
			{
				Key:    "custom",
				Label:  "Custom",
				Labels: map[string]string{"ru": "Явный перевод"},
			},
		},
		Presentation: &resource.Presentation{
			Tabs: []resource.FormTab{{
				Key:   "main",
				Title: "Main",
				Sections: []resource.FormSection{{
					Key:   "shipping",
					Title: "Shipping",
				}},
			}},
		},
	}

	got := panelweb.LocalizeDescriptor(ctx, desc)
	if got.Titles["ru"] != "Заказы (из JSON)" {
		t.Fatalf("unexpected resource title translation: %#v", got.Titles)
	}
	if got.Fields[0].Labels["ru"] != "Статус заказа" {
		t.Fatalf("unexpected structured field translation: %#v", got.Fields[0].Labels)
	}
	if got.Fields[0].Badges["paid"].Labels["ru"] != "Оплачен" {
		t.Fatalf("unexpected badge translation: %#v", got.Fields[0].Badges["paid"].Labels)
	}
	if got.Fields[1].Labels["ru"] != "Способ получения" {
		t.Fatalf("unexpected fallback English key translation: %#v", got.Fields[1].Labels)
	}
	if got.Fields[2].Labels["ru"] != "Явный перевод" {
		t.Fatalf("explicit override was overwritten: %#v", got.Fields[2].Labels)
	}
	if got.Presentation.Tabs[0].Titles["ru"] != "Основное" {
		t.Fatalf("unexpected tab translation: %#v", got.Presentation.Tabs[0].Titles)
	}
	if got.Presentation.Tabs[0].Sections[0].Titles["ru"] != "Доставка" {
		t.Fatalf("unexpected section translation: %#v", got.Presentation.Tabs[0].Sections[0].Titles)
	}
}

func TestLocalizeSafeWithoutLaravelAppScope(t *testing.T) {
	if got := panelweb.TranslateText(t.Context(), "Orders", nil, "flint.resources.orders.title"); got != "Orders" {
		t.Fatalf("expected safe fallback without app scope, got %q", got)
	}
}

func TestLocalizeDescriptorPopulatesSupportedLocalesDuringEnglishRequest(t *testing.T) {
	translations := fstest.MapFS{
		"ru.json": &fstest.MapFile{
			Data: []byte(`{
				"flint.resources.demo-orders.title": "Заказы",
				"flint.resources.demo-orders.fields.status": "Статус"
			}`),
		},
	}

	client := laraveltest.New(t, laravel.Options{Translations: translations})
	ctx := panelweb.WithSupportedLocalesContext(lang.WithLocale(client.Context(), "en"), []string{"en", "ru"})

	desc := panelweb.LocalizeDescriptor(ctx, resource.Descriptor{
		Key:     "demo-orders",
		Title:   "Demo orders",
		Fields:  []resource.Field{{Key: "status", Label: "Status"}},
		Filters: []resource.Filter{{Key: "status", Label: "Status"}},
	})
	if desc.Titles["ru"] != "Заказы" {
		t.Fatalf("expected supported ru title on English request, got %#v", desc.Titles)
	}
	if desc.Fields[0].Labels["ru"] != "Статус" {
		t.Fatalf("expected supported ru field label on English request, got %#v", desc.Fields[0].Labels)
	}
	if desc.Filters[0].Labels["ru"] != "Статус" {
		t.Fatalf("expected supported ru filter label from field key, got %#v", desc.Filters[0].Labels)
	}
}

func TestPanelTranslationPrecedence(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{Translations: fstest.MapFS{
		"ru.json": &fstest.MapFile{Data: []byte(`{
			"Status":"Состояние", "flint.resources.orders.fields.status":"Статус заказа",
			"History":"Журнал", "Access denied.":"Доступ закрыт"
		}`)},
	}})
	const language = "ru-KZ"
	base := lang.WithLocale(client.Context(), language)
	panel := func(value string) context.Context {
		t.Helper()
		options, err := locale.NormalizeOptions(locale.Options{
			Supported: []locale.Spec{
				{Code: "en", Label: "English"}, {Code: "ru", Label: "Русский"}, {Code: language, Label: "Русский KZ"},
			},
			Messages: map[string]map[string]string{
				"ru":    {"Status": "Общий статус", "History": "History", "Access denied.": "Access denied."},
				"ru-KZ": {"Status": value},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return panelweb.WithLocaleOptions(base, options)
	}
	ctx := panel("Статус")
	explicit := map[string]string{"ru": "Этап заказа"}
	if got := panelweb.TranslateText(ctx, "Status", explicit); got != "Этап заказа" {
		t.Fatalf("local label lost to panel translation: got %q", got)
	}
	if got := panelweb.TranslateText(ctx, "Status", map[string]string{"ru": "Этап заказа", language: "Status"}); got != "Status" {
		t.Fatalf("explicit exact label matching the source lost: %q", got)
	}
	if got, ok := panelweb.TranslateMessage(ctx, language, "Access denied."); !ok || got != "Access denied." {
		t.Fatalf("literal override lost: %q, %t", got, ok)
	}
	check := func(ctx context.Context, want string) {
		t.Helper()
		if got := panelweb.TranslateText(ctx, "Status", nil); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check(ctx, "Статус")
	check(panel(""), "Общий статус")
	check(base, "Состояние")
	check(lang.WithLocale(base, "de"), "Status")
	check(panel("Заявка"), "Заявка")
	check(ctx, "Статус")
	desc := resource.Descriptor{Key: "orders", Title: "History", Fields: []resource.Field{
		{Key: "phase", Label: "Status", Labels: explicit},
		{Key: "status", Label: "Status"},
		{Key: "meta", JSONObject: &resource.JSONObjectConfig{Fields: []resource.Field{{Key: "state", Label: "Status"}}}},
	}}
	got := panelweb.LocalizeDescriptor(ctx, desc)
	if got.Fields[2].JSONObject.Fields[0].Labels[language] != "Статус" || desc.Fields[2].JSONObject.Fields[0].Labels != nil {
		t.Fatalf("object field localization: %#v", got.Fields[2].JSONObject.Fields[0].Labels)
	}
	if got.Fields[0].Labels["ru"] != "Этап заказа" || got.Fields[0].Labels[language] != "" ||
		got.Fields[1].Labels["ru"] != "Общий статус" || got.Fields[1].Labels[language] != "Статус" ||
		got.Titles[language] != "History" || got.Titles["ru"] != "History" {
		t.Fatalf("unexpected projection: %#v %#v %#v", got.Titles, got.Fields[0].Labels, got.Fields[1].Labels)
	}
	if len(explicit) != 1 || desc.Fields[1].Labels != nil || desc.Titles != nil {
		t.Fatal("localization modified the shared definition")
	}
	if got := panelweb.LocalizeDescriptor(base, desc); got.Fields[1].Labels[language] != "Статус заказа" {
		t.Fatalf("structured Laravel key lost: %#v", got.Fields[1].Labels)
	}
	if got := panelweb.TranslateText(t.Context(), "No translation", nil); got != "No translation" {
		t.Fatal(got)
	}
}
