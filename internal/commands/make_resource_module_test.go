package commands_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gratiflow/flint-go/internal/commands"
)

const modelsPackage = "github.com/gratiflow/flint-go/testdata/resource-modules/models"

func TestMakeResourceRevisionColumn(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "panel")
	model := "--model=" + modelsPackage + ".Product"
	for _, args := range [][]string{
		{"--revision-column=revision"},
		{model, "--revision-column="},
		{model, "--revision-column= "},
		{model, "--revision=revision"},
		{model, "--revision-column=1version"},
		{model, "--revision-column=product.version"},
		{model, "--revision-column= version "},
		{model, "--revision-column=version-1"},
		{model, "--revision-column=version;drop"},
		{model, "--revision-column=version", "--table=table"},
	} {
		args = append(args, "--dir", dir, "Product")
		if _, err := runCommand(t, commands.MakeResourceCommand(), args...); err == nil {
			t.Errorf("accepted invalid flags %q", args)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("invalid options created output: %v", err)
	}
	out, err := runCommand(t, commands.MakeResourceCommand(), "--dir", dir, model, "--revision-column=row_version2", "Product")
	if err != nil || !strings.Contains(out, "ProductResource(options, fields...)") {
		t.Fatalf("versioned resource: %s, %v", out, err)
	}
	assertGeneratedSource(t, filepath.Join(dir, "product.go"),
		"fields ...flint.Field", "configure func(*flint.Resource[models.Product])", `flint.Revision("row_version2")`)
}

func TestMakeModuleResources(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "panel")
	for _, args := range [][]string{
		{"--kind=other"},
		{"--kind=resource"},
		{"--kind=crud"},
		{"--kind=resources", "--auth="},
		{"--kind=resources", "--auth=host"},
		{"--kind=resources", "--auth=rbac"},
		{"--kind=resources", "--id=flint.reserved"},
		{"--kind=resources", "--id=Bad ID"},
	} {
		args = append(args, "--dir", dir, "Inventory")
		if _, err := runCommand(t, commands.MakeModuleCommand(false), args...); err == nil {
			t.Errorf("accepted invalid flags %q", args)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("invalid options created output: %v", err)
	}
	out, err := runCommand(t, commands.MakeModuleCommand(false), "--dir", dir, "--kind=resources", "--id=shop.items", "Inventory")
	if err != nil || !strings.Contains(out, "flint.StandardModules()") || strings.Contains(out, "access.Module") {
		t.Fatalf("resource module: %s, %v", out, err)
	}
	assertGeneratedSource(t, filepath.Join(dir, "inventory.go"), `"shop.items"`, "resources ...flint.Registration")
}
