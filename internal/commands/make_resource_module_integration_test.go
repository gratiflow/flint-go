//go:build !flintfast

package commands_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
)

func formattedLines(t *testing.T, path string) int {
	t.Helper()
	formatted, err := exec.CommandContext(t.Context(), "gofmt", path).Output()
	if err != nil {
		t.Fatalf("format %s: %v", path, err)
	}
	return bytes.Count(formatted, []byte("\n"))
}

// Compile both generations with the same host models and run the same HTTP contract.
func TestResourceModules(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("full suite")
	}
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{flint.New(flint.Config{}, adminauth.Module(adminauth.Config{}), flint.Dashboard())},
	})
	fixtures := filepath.Join("..", "..", "testdata", "resource-modules")
	baseline := make(map[string]int)
	stageFiles := make(map[string][]string, 2)
	for _, stage := range []string{"before", "after"} {
		dir := t.TempDir()
		for _, folder := range []string{"common", stage} {
			if err := os.CopyFS(dir, os.DirFS(filepath.Join(fixtures, folder))); err != nil {
				t.Fatal(err)
			}
		}
		target := " --pkg=panel --dir=" + dir
		moduleLines := 0
		if stage == "after" {
			app.Command("flint:make:resource Invoice --model=" + modelsPackage +
				".Invoice --revision-column=row_version --fields=subject,amount,paid,issued_on,posted_at,rate,seats" + target).
				AssertSuccessful()
			app.Command("flint:make:resource Sample --model=" + modelsPackage +
				".Product --fields=title" + target).AssertSuccessful()
			app.Command("flint:make:module Inventory --kind=resources" + target).AssertSuccessful()
			moduleLines = formattedLines(t, filepath.Join(dir, "inventory.go"))
			for _, invalid := range []struct{ name, column string }{
				{"Mismatch", "title"}, {"Unknown", "missing"}, {"Primary", "id"},
			} {
				app.Command("flint:make:resource " + invalid.name + " --model=" + modelsPackage +
					".Product --revision-column=" + invalid.column + target).AssertSuccessful()
			}
		}
		for _, host := range []struct{ name, model, revision string }{
			{"shop", "Product", "revision"}, {"warehouse", "Stock", "version"},
		} {
			command := "flint:make:resource " + host.model + " --model=" + modelsPackage + "." + host.model + target
			manual := formattedLines(t, filepath.Join(dir, host.name+".go"))
			if stage == "before" {
				baseline[host.name] = manual
			} else {
				command += " --revision-column=" + host.revision
				if manual >= baseline[host.name] {
					t.Errorf("%s registration did not get shorter: %d -> %d", host.name, baseline[host.name], manual)
				}
			}
			app.Command(command).AssertSuccessful()
			generated := formattedLines(t, filepath.Join(dir, strings.ToLower(host.model)+".go"))
			t.Logf("%s %s: %d manual, %d generated (resource %d + module %d)", stage, host.name, manual,
				generated+moduleLines, generated, moduleLines)
		}
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		stageFiles[stage] = files
	}
	for _, stage := range []string{"before", "after"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"test", "-count=1", "-mod=readonly", "-v"}, stageFiles[stage]...)
			out, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v\n%s", stage, err, out)
			}
			t.Logf("%s\n%s", stage, out)
		})
	}
}
