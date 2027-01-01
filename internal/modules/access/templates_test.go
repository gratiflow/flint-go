package access_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/modules/access"
	"github.com/gratiflow/flint-go/resource"
)

type templateResource struct {
	laravelmodel.Compiled
	laravelmodel.ActionExecutable
	laravelmodel.Exportable
	laravelmodel.Importable
}

func (templateResource) Definition() resource.Descriptor {
	return resource.Descriptor{SoftDelete: true}
}

func (templateResource) ActionPermissions() []string {
	return []string{"orders.create", "resource.reports.update"}
}

func (templateResource) ExportFormats() []excel.Format { return []excel.Format{excel.CSV} }
func (templateResource) ImportFormats() []excel.Format { return []excel.Format{excel.CSV} }

func TestPermissionTemplatesUseOnlyCompiledOperationsAndExplicitGrants(t *testing.T) {
	t.Parallel()
	cfg := &access.Config{Permissions: []string{
		"reports.list", "reports.update", "reports.delete", "reports.restore", "reports.import", "reports.export",
		"resource.other.list", "resource.orders.custom.create", "resource.orders.force_delete", "resource.orders.list",
		"flint.appearance.update", "flint.inspector.debug", "flint.inspector.view", "health:view", "queues:view",
		"workflows:view", "audit.view", "access.preview",
	}}
	state := &access.State{}
	if err := state.Compile(cfg, access.CompileInput{
		Appearance: true, Resources: map[string]laravelmodel.Compiled{"orders": templateResource{}},
	}); err != nil {
		t.Fatal(err)
	}
	svc := &access.Service{State: state, Config: cfg}
	admin := []string{
		"access.administrators.create", "access.administrators.update", "access.administrators.view",
		"access.assignments.manage", "access.preview", "access.roles.view", "appearance.update",
		"audit.view", "flint.inspector.view", "health:view", "queues:view", "resource.orders.create",
		"resource.orders.delete", "resource.orders.export", "resource.orders.import", "resource.orders.list",
		"resource.orders.restore", "resource.orders.update", "workflows:view",
	}
	editor := []string{"resource.orders.create", "resource.orders.export", "resource.orders.list", "resource.orders.update"}
	viewer := []string{"resource.orders.list"}
	wantRoles := []access.Role{
		{ID: "administrator", Name: "Administrator", Permissions: admin},
		{ID: "editor", Name: "Editor", Permissions: editor},
		{ID: "viewer", Name: "Viewer", Permissions: viewer},
	}
	if !reflect.DeepEqual(state.StarterRoles, wantRoles) {
		t.Fatalf("starter roles = %+v, want %+v", state.StarterRoles, wantRoles)
	}
	want := []access.PermissionTemplate{
		{ID: "readonly", Label: "Read-only", Keys: viewer},
		{ID: "editor", Label: "Resource editor", Keys: editor},
		{ID: "team-admin", Label: "Team administrator", Keys: admin},
	}
	registered := svc.AccessPermissions()
	for _, key := range []string{"orders.create", "reports.list", "resource.reports.update", "resource.other.list"} {
		if !slices.Contains(registered, key) {
			t.Fatalf("manual permission %q missing", key)
		}
	}
	if got := svc.PermissionTemplates(registered); !reflect.DeepEqual(got, want) {
		t.Fatalf("templates = %+v, want %+v", got, want)
	}
	narrow := []string{"resource.orders.update", "appearance.update", "reports.update"}
	wantNarrow := []access.PermissionTemplate{
		{ID: "editor", Label: "Resource editor", Keys: []string{"resource.orders.update"}},
		{ID: "team-admin", Label: "Team administrator", Keys: []string{"appearance.update", "resource.orders.update"}},
	}
	if got := svc.PermissionTemplates(narrow); !reflect.DeepEqual(got, wantNarrow) {
		t.Fatalf("limited templates = %+v", got)
	}
	if got := svc.PermissionTemplates(nil); len(got) != 0 {
		t.Fatalf("no grants, got %+v", got)
	}
	if got := svc.PermissionTemplates(registered); !reflect.DeepEqual(got, want) {
		t.Fatalf("narrowing affected another operator: %+v", got)
	}
}

func TestPermissionTemplateRegistrationAndRevocation(t *testing.T) {
	t.Parallel()
	editorial := access.PermissionTemplate{ID: "publish", Label: "Review articles", Keys: []string{"posts.review", "posts.update"}}
	operations := access.PermissionTemplate{ID: "support", Label: "Support", Keys: []string{"tickets.list"}}
	cfg := &access.Config{
		Permissions:         []string{"posts.review", "posts.update", "tickets.list"},
		PermissionTemplates: []access.PermissionTemplate{editorial, operations},
	}
	svc := &access.Service{State: &access.State{}, Config: cfg}
	if err := svc.State.Compile(cfg, access.CompileInput{}); err != nil {
		t.Fatal(err)
	}
	if got := svc.PermissionTemplates(cfg.Permissions); !reflect.DeepEqual(got, cfg.PermissionTemplates) {
		t.Fatalf("unexpected application templates: %+v", got)
	}
	got := svc.PermissionTemplates([]string{"posts.review", "tickets.list"})
	if !reflect.DeepEqual(got, []access.PermissionTemplate{operations}) {
		t.Fatalf("partial template after revocation: %+v", got)
	}
	if got := svc.PermissionTemplates(nil); len(got) != 0 {
		t.Fatalf("empty catalogue returned %+v", got)
	}
	for _, role := range svc.State.StarterRoles {
		if role.ID != "administrator" && len(role.Permissions) != 0 {
			t.Errorf("host permissions seeded into %+v", role)
		}
	}
}

func TestInvalidPermissionTemplatesFailCompilation(t *testing.T) {
	t.Parallel()
	valid := access.PermissionTemplate{ID: "reports", Label: "Reports", Keys: []string{"reports.update"}}
	for name, templates := range map[string][]access.PermissionTemplate{
		"empty ID":       {{Label: valid.Label, Keys: valid.Keys}},
		"bad ID":         {{ID: "bad id", Label: valid.Label, Keys: valid.Keys}},
		"duplicate ID":   {valid, valid},
		"reserved ID":    {{ID: "readonly", Label: valid.Label, Keys: valid.Keys}},
		"blank label":    {{ID: valid.ID, Label: "  ", Keys: valid.Keys}},
		"empty keys":     {{ID: valid.ID, Label: valid.Label}},
		"duplicate keys": {{ID: valid.ID, Label: valid.Label, Keys: []string{"reports.update", "reports.update"}}},
		"unknown key":    {{ID: valid.ID, Label: valid.Label, Keys: []string{"reports.update", "posts.list"}}},
	} {
		cfg := &access.Config{Permissions: valid.Keys, PermissionTemplates: templates}
		err := (&access.State{}).Compile(cfg, access.CompileInput{})
		if err == nil || !strings.Contains(err.Error(), "permission template") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
