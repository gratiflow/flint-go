//go:build !flintfast

package dashboard_test

import (
	"os/exec"
	"strings"
	"testing"
)

// Inspect production imports. Tests themselves use the root package to install a panel.
func TestStandaloneDependencies(t *testing.T) {
	const root = "github.com/gratiflow/flint-go"
	cmd := exec.CommandContext(t.Context(), "go", "list", "-f", `{{.ImportPath}} {{join .Deps " "}}`, ".", "../form", "../datagrid")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{root + "/dashboard": true, root + "/datagrid": true, root + "/form": true}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || !missing[fields[0]] {
			t.Fatalf("unexpected go list result: %q", line)
		}
		pkg := fields[0]
		delete(missing, pkg)
		for _, dep := range fields[1:] {
			if dep != root && !strings.HasPrefix(dep, root+"/") {
				continue
			}
			if pkg == root+"/dashboard" {
				switch dep {
				case root, root + "/internal/panelbridge", root + "/mcp", root + "/internal/modules/mcp", root + "/internal/mcpwire":
				default:
					continue
				}
			}
			t.Errorf("%s depends on %s", pkg, dep)
		}
	}
	if len(missing) != 0 {
		t.Fatalf("missing go list results: %v", missing)
	}
}
