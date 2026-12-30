package clientbundle_test

import (
	"context"
	"strings"
	"testing"

	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/clientbundle"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestLazyDetailIsAnOptionalClientCapability(t *testing.T) {
	var b clientbundle.Bundle
	def := resource.Descriptor{Key: "orders", Presentation: &resource.Presentation{}}
	if err := b.CheckComponents(def); err != nil {
		t.Fatal(err)
	}
	def.Presentation.LazyDetail = true
	if err := b.CheckComponents(def); err == nil || !strings.Contains(err.Error(), "orders") {
		t.Fatalf("missing capability: %v", err)
	}
	b.LazyDetail = true
	if err := b.CheckComponents(def); err != nil {
		t.Fatal(err)
	}
}

func TestMissingRegistrationIdentifiesClientRegistry(t *testing.T) {
	t.Parallel()
	var bundle clientbundle.Bundle
	for _, tc := range []struct {
		err      error
		owner    string
		id       string
		registry string
	}{
		{
			bundle.Check(clientbundle.Requirements{Pages: map[string]string{"Host/Report": "app.report"}}),
			"app.report", "Host/Report", "pagesDir or pages",
		},
		{
			bundle.Check(clientbundle.Requirements{Widgets: map[string]string{"app.widget.sales": "app.billing"}}),
			"app.billing", "app.widget.sales", "slots",
		},
		{
			bundle.CheckComponents(resource.Descriptor{
				Key: "inventory", Fields: []resource.Field{{Key: "stock_code", Component: "app.field.stock-code"}},
			}),
			"resource inventory field stock_code", "app.field.stock-code", "fields",
		},
	} {
		for _, part := range []string{tc.owner, tc.id, tc.registry + " in flintBuild", "rebuild"} {
			if tc.err == nil || !strings.Contains(tc.err.Error(), part) {
				t.Errorf("expected %q in registration error, got %v", part, tc.err)
			}
		}
	}
}

func TestMissingBuiltInPageDoesNotSuggestDiscovery(t *testing.T) {
	t.Parallel()
	var bundle clientbundle.Bundle
	err := bundle.Check(clientbundle.Requirements{Pages: map[string]string{"Flint/Settings/ServiceKeys": "app.keys"}})
	if err == nil || strings.Contains(err.Error(), "pagesDir") {
		t.Fatalf("unexpected built-in page diagnostic: %v", err)
	}
	for _, part := range []string{
		`app.keys requires page "Flint/Settings/ServiceKeys" in the selected client`, "SDK", "built-in pages", "rebuild",
	} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("missing %q in diagnostic %v", part, err)
		}
	}
}

func TestSlugEditorCapability(t *testing.T) {
	t.Parallel()
	slug := fields.Slug("address", "Address", fields.SlugFrom("title"))
	slug.Create = true
	def := resource.Descriptor{Key: "articles", Fields: []resource.Field{fields.Text("title", "Title", fields.Editable()), slug}}
	for _, client := range []panelweb.Client{panelweb.React, panelweb.Vue} {
		b := clientbundle.Bundle{Manifest: clientbundle.Manifest{Client: client, Contract: 9}}
		err := b.CheckComponents(def)
		for _, want := range []string{
			"resource articles field address", "slugEditor", "cmd/flint-ui -client " + string(client), "rebuild the client",
		} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("missing %q in startup diagnostic: %v", want, err)
			}
		}
		b.SlugEditor = true
		if err := b.CheckComponents(def); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRC2AdditiveCapabilities(t *testing.T) {
	t.Parallel()

	rc1Bundle := clientbundle.Bundle{Manifest: clientbundle.Manifest{Client: panelweb.Vue, Contract: 9}}
	// An RC.1 descriptor without RC.2 features remains compatible on Contract 9.
	if err := rc1Bundle.CheckComponents(resource.Descriptor{
		Key:    "items",
		Fields: []resource.Field{fields.Text("title", "Title", fields.Editable())},
	}); err != nil {
		t.Fatalf("expected rc.1 descriptor to stay compatible: %v", err)
	}

	cases := []struct {
		name  string
		def   resource.Descriptor
		want  string
		grant func(*clientbundle.Bundle)
	}{
		{
			name: "MoneyMinor",
			def: resource.Descriptor{
				Key:    "ledger",
				Fields: []resource.Field{fields.MoneyMinor("amount", "Amount", fields.CurrencyColumn("currency"))},
			},
			want:  "scaledNumericFields",
			grant: func(b *clientbundle.Bundle) { b.ScaledNumericFields = true },
		},
		{
			name:  "Password",
			def:   resource.Descriptor{Key: "users", Fields: []resource.Field{fields.Password("password", "Password")}},
			want:  "passwordField",
			grant: func(b *clientbundle.Bundle) { b.PasswordField = true },
		},
		{
			name:  "JSONObject",
			def:   resource.Descriptor{Key: "configs", Fields: []resource.Field{{Key: "meta", JSONObject: &resource.JSONObjectConfig{}}}},
			want:  "jsonObjectField",
			grant: func(b *clientbundle.Bundle) { b.JSONObjectField = true },
		},
		{
			name:  "RowClick",
			def:   resource.Descriptor{Key: "orders", Presentation: &resource.Presentation{RowClick: resource.RowClickDrawer}},
			want:  "rowClick",
			grant: func(b *clientbundle.Bundle) { b.RowClick = true },
		},
		{
			name:  "CollectionActionPlans",
			def:   resource.Descriptor{Key: "orders", HasCollectionPlans: true},
			want:  "collectionActionPlans",
			grant: func(b *clientbundle.Bundle) { b.CollectionActionPlans = true },
		},
		{
			name:  "ActionFormState",
			def:   resource.Descriptor{Key: "orders", HasActionFormState: true},
			want:  "actionFormState",
			grant: func(b *clientbundle.Bundle) { b.ActionFormState = true },
		},
		{
			name:  "CollectionActions",
			def:   resource.Descriptor{Key: "orders", HasCollectionActions: true},
			want:  "collectionActions",
			grant: func(b *clientbundle.Bundle) { b.CollectionActions = true },
		},
		{
			name:  "MediaPreviewPDF",
			def:   resource.Descriptor{Key: "docs", Fields: []resource.Field{{Key: "file", Upload: &resource.Upload{Preview: "pdf"}}}},
			want:  "mediaPreview",
			grant: func(b *clientbundle.Bundle) { b.MediaPreview = true },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := rc1Bundle
			if err := b.CheckComponents(tc.def); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected missing capability %q error, got %v", tc.want, err)
			}
			tc.grant(&b)
			if err := b.CheckComponents(tc.def); err != nil {
				t.Fatalf("expected capability %q to satisfy check, got %v", tc.want, err)
			}
		})
	}

	if err := rc1Bundle.Check(clientbundle.Requirements{DashboardTables: true}); err == nil ||
		!strings.Contains(err.Error(), "dashboardTables") {
		t.Fatalf("expected dashboardTables capability error, got %v", err)
	}
	rc2Bundle := rc1Bundle
	rc2Bundle.DashboardTables = true
	if err := rc2Bundle.Check(clientbundle.Requirements{DashboardTables: true}); err != nil {
		t.Fatalf("expected dashboardTables to pass, got %v", err)
	}
}

func TestSlugEditorNotRequired(t *testing.T) {
	t.Parallel()
	b := clientbundle.Bundle{Manifest: clientbundle.Manifest{Components: []string{"host.address"}}}
	def := resource.Descriptor{Key: "articles", Fields: []resource.Field{
		fields.Text("slug", "Slug", fields.Editable()),
		fields.Slug("read_only", "Read only", fields.SlugFrom("slug")),
		fields.Slug("custom", "Custom", fields.SlugFrom("slug"), fields.Editable(), fields.Component("host.address")),
	}}
	if err := b.CheckComponents(def); err != nil {
		t.Fatal(err)
	}
	b.Components = nil
	if err := b.CheckCapabilities(def); err != nil {
		t.Fatalf("a missing host component is not a missing SDK capability: %v", err)
	}
	if err := b.CheckComponents(def); err == nil || !strings.Contains(err.Error(), "host.address") {
		t.Fatalf("custom renderer must still be registered: %v", err)
	}
}

func TestSlugEditorInIndependentSection(t *testing.T) {
	t.Parallel()
	type article struct {
		ID       int64
		Revision int64
		Title    string
		Address  string
	}
	slug := fields.Slug("address", "Address", fields.SlugFrom("title"))
	slug.Update = true
	modelResource, err := laravelmodel.Compile(resource.Definition[article]{
		Key: "articles", Title: "Articles", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{fields.Text("title", "Title"), slug},
		Presentation: resource.Presentation{EditLayout: &resource.FormLayout{Tabs: []resource.FormTab{{
			Key: "details", Title: "Details", Sections: []resource.FormSection{{
				Key: "link", Title: "Link", Fields: []string{"address"}, SaveIndependently: true,
			}},
		}}}},
	}, laravelmodel.Options[article]{
		Scope:     func(_ context.Context, q *model.Builder[article]) *model.Builder[article] { return q },
		Authorize: func(context.Context, resource.Operation, *article) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	b := clientbundle.Bundle{Manifest: clientbundle.Manifest{Client: panelweb.Vue, IndependentSections: true}}
	if err := b.CheckComponents(modelResource.Definition()); err == nil || !strings.Contains(err.Error(), "slugEditor") {
		t.Fatalf("missing editor for update-only field in section: %v", err)
	}
	b.SlugEditor = true
	if err := b.CheckComponents(modelResource.Definition()); err != nil {
		t.Fatal(err)
	}
}

func TestActionComponentRequiresRegistration(t *testing.T) {
	def := resource.Descriptor{Key: "tasks", ActionComponents: []string{"CustomInput"}}
	var b clientbundle.Bundle
	if err := b.CheckComponents(def); err == nil || !strings.Contains(err.Error(), "CustomInput") {
		t.Fatalf("missing action component: %v", err)
	}
	b.Components = []string{"CustomInput"}
	if err := b.CheckComponents(def); err != nil {
		t.Fatal(err)
	}
}
