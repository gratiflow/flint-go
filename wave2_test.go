package flint_test

import (
	"context"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	accessmodule "github.com/gratiflow/flint-go/internal/modules/access"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type wave2SecretRecord struct {
	ID       int64                `db:"id,primary"`
	Name     string               `db:"name"`
	Secret   string               `db:"secret"`
	Amount   int64                `db:"amount"`
	Size     int64                `db:"size"`
	Elapsed  int64                `db:"elapsed"`
	Config   db.JSON[wave2ObjCfg] `db:"config"`
	Revision int64                `db:"revision"`
}

type wave2ObjCfg struct {
	Host string `json:"host"`
	Port int64  `json:"port"`
}

func TestWave2GranularAccessConstantsAndStarterRoles(t *testing.T) {
	registered := map[string]bool{
		access.Manage:               true,
		access.AdministratorsView:   true,
		access.AdministratorsCreate: true,
		access.AdministratorsUpdate: true,
		access.AdministratorsDelete: true,
		access.AssignmentsManage:    true,
		access.RolesView:            true,
		access.RolesManage:          true,
		flint.InspectorView:         true,
		flint.InspectorDebug:        true,
		"resource.orders.list":      true,
		"resource.orders.create":    true,
		"resource.orders.update":    true,
		"resource.orders.delete":    true,
	}
	roles := accessmodule.StarterRoles(registered, map[string]resource.Operation{
		"resource.orders.list": resource.List, "resource.orders.create": resource.Create,
		"resource.orders.update": resource.Update, "resource.orders.delete": resource.Delete,
	})
	if len(roles) != 3 {
		t.Fatalf("expected 3 starter roles, got %d", len(roles))
	}
	byID := map[string]map[string]bool{}
	for _, r := range roles {
		m := map[string]bool{}
		for _, p := range r.Permissions {
			m[p] = true
		}
		byID[r.ID] = m
	}
	if byID["administrator"][access.Manage] || byID["administrator"][access.RolesManage] ||
		byID["administrator"][access.AdministratorsDelete] || byID["administrator"][flint.InspectorDebug] {
		t.Fatalf("administrator starter role must not grant dangerous permissions: %+v", byID["administrator"])
	}
	if !byID["administrator"][access.AdministratorsCreate] || !byID["administrator"][flint.InspectorView] {
		t.Fatalf("administrator starter role missing expected permissions: %+v", byID["administrator"])
	}
	if !byID["editor"]["resource.orders.create"] || byID["editor"]["resource.orders.delete"] {
		t.Fatalf("unexpected editor starter role permissions: %+v", byID["editor"])
	}
	if !byID["viewer"]["resource.orders.list"] || byID["viewer"]["resource.orders.create"] {
		t.Fatalf("unexpected viewer starter role permissions: %+v", byID["viewer"])
	}
}

func TestWave2FieldsCompileAndPasswordRejectsRead(t *testing.T) {
	allowAll := func(context.Context, resource.Operation, *wave2SecretRecord) error { return nil }
	scopeAll := func(_ context.Context, q *model.Builder[wave2SecretRecord]) *model.Builder[wave2SecretRecord] {
		return q
	}

	badDef := resource.Definition[wave2SecretRecord]{
		Key:   "secrets",
		Title: "Secrets",
		Fields: []resource.Field{
			fields.Password("secret", "Secret", func(f *resource.Field) { f.Read = true }),
		},
	}
	if _, err := laravelmodel.Compile(badDef, laravelmodel.Options[wave2SecretRecord]{
		Scope: scopeAll, Authorize: allowAll,
	}); err == nil {
		t.Fatal("expected readable Password field to be rejected at compile time")
	}

	goodDef := resource.Definition[wave2SecretRecord]{
		Key:         "secrets",
		Title:       "Secrets",
		Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{
			fields.Text("name", "Name", fields.Required()),
			fields.Password("secret", "Secret"),
			fields.MoneyMinor("amount", "Amount", fields.Currency("RUB")),
			fields.Integer("size", "Size", fields.Bytes()),
			fields.Integer("elapsed", "Elapsed", fields.DurationMs()),
			fields.JSONObject[wave2ObjCfg]("config", "Config", []resource.Field{
				fields.Text("host", "Host", fields.Required()),
				fields.Integer("port", "Port"),
			}),
		},
	}
	compiled, err := laravelmodel.Compile(goodDef, laravelmodel.Options[wave2SecretRecord]{
		Scope: scopeAll, Authorize: allowAll,
	})
	if err != nil {
		t.Fatalf("expected valid Wave 2.3 fields to compile, got %v", err)
	}
	if compiled.Definition().Key != "secrets" {
		t.Fatalf("unexpected compiled key: %s", compiled.Definition().Key)
	}
}

func TestWave2AuditLogDefaultsAndIcons(t *testing.T) {
	res := flint.AuditLogDefaults(flint.Resource[wave2SecretRecord]{
		Key:   "logs",
		Title: "Logs",
	})
	if !res.ReadOnly || !res.DisableCreate || !res.DisableUpdate || !res.DisableDelete || !res.DirectView {
		t.Fatalf("expected AuditLogDefaults to enforce read-only defaults: %+v", res)
	}
	// Verify flat ReadOnly struct literal compiles and produces a valid registration.
	reg := flint.Model(flint.Resource[wave2SecretRecord]{
		Key:      "readonly-literal",
		Title:    "Read Only Literal",
		ReadOnly: true,
		Fields:   []flint.Field{fields.Text("name", "Name")},
		Scope: func(_ context.Context, q *model.Builder[wave2SecretRecord]) *model.Builder[wave2SecretRecord] {
			return q
		},
		Authorize: func(context.Context, resource.Operation, *wave2SecretRecord) error {
			return nil
		},
	})
	crudMod := flint.CRUD(reg)
	if crudMod.ID == "" {
		t.Fatal("expected valid CRUD module from flat ReadOnly struct literal")
	}
	if !flint.IsBuiltInIcon(flint.IconMail) || !flint.IsBuiltInIcon(flint.IconKey) || !flint.IsBuiltInIcon(flint.IconRefresh) {
		t.Fatal("expected built-in icon constants to be recognized")
	}
	if flint.IsBuiltInIcon("nonexistent-icon-xyz") {
		t.Fatal("unknown icon reported as built-in")
	}
}
