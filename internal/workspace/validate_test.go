package workspace_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gratiflow/flint-go/internal/workspace"
)

func TestNormalizeGrid(t *testing.T) {
	for _, value := range []string{
		`{"views":[{"id":"user:","name":"Test"}]}`,
		`{"views":[{"id":"user:a","name":"Same"},{"id":"user:b","name":" same "}]}`,
		`{"views":[{"id":"user:a","name":"` + strings.Repeat("Я", 81) + `"}]}`,
		`{"views":[{"id":"user:a","name":"One","names":{"en":"Two"}}]}`,
		`{"layout":{"columns":[{"key":"id","pin":"top"}]}}`,
		`{"layout":{"columns":[{"key":"id"},{"key":"id"}]}}`,
		`{"views":[{"id":"user:a","name":"Test","unknown":true}]}`,
		`{"narrowMode":"compact"}`,
		`null`,
	} {
		if _, ok := workspace.Normalize("grid:products", workspace.Entry{Revision: "0", Value: json.RawMessage(value)}); ok {
			t.Errorf("accepted invalid grid %s", value)
		}
	}
}

func TestNormalizeWorkspaceSections(t *testing.T) {
	for _, tc := range []struct{ key, input, want string }{
		{workspace.DisplayKey, `{"Density":"compact","textSize":null}`, `{"density":"compact"}`},
		{workspace.NavigationKey, `{"favoriteids":["products"],"Recent":[]}`, `{"favoriteIDs":["products"],"recent":[]}`},
		{workspace.DashboardKey, `{"Order":["a"],"hidden":[]}`, `{"order":["a"],"hidden":[]}`},
		{"grid:products", `{"narrowMode":"summary"}`, `{"narrowMode":"summary"}`},
		{"grid:products", `{"narrowMode":"table"}`, `{"narrowMode":"table"}`},
		{"grid:products", `{"Views":[{"ID":"user:a","Name":"One","sort":null}]}`, `{"views":[{"id":"user:a","name":"One"}]}`},
	} {
		got, ok := workspace.Normalize(tc.key, workspace.Entry{Revision: "2", Value: json.RawMessage(tc.input)})
		if !ok || got.Revision != "2" || string(got.Value) != tc.want {
			t.Errorf("normalize %s returned %s at revision %s, ok=%v", tc.key, got.Value, got.Revision, ok)
		}
	}
}

func TestProjectGridKeepsLockedFiltersOutOfPersonalViews(t *testing.T) {
	ctx := workspace.Enable(t.Context(), nil, nil, func(grid string) func(string) bool {
		if grid != "widget:desk:queue" {
			return nil
		}
		return func(key string) bool { return key == "status" }
	})
	const saved = `{"views":[{"id":"user:a","name":"Morning","filters":{"status":"draft","search":"Jane"}}]}`
	const want = `{"views":[{"id":"user:a","name":"Morning","filters":{"search":"Jane"}}]}`
	original := workspace.Entry{Revision: "3", Value: json.RawMessage(saved)}
	view, err := workspace.ProjectGrid(ctx, "grid:widget:desk:queue", original)
	if err != nil || view.Revision != "3" || string(view.Value) != want {
		t.Fatalf("widget view: %s (%s), %v", view.Value, view.Revision, err)
	}
	for _, key := range []string{"grid:orders", "grid:widget:desk:other"} {
		other, err := workspace.ProjectGrid(ctx, key, original)
		if err != nil || string(other.Value) != string(original.Value) {
			t.Fatalf("unrelated view %s: %s, %v", key, other.Value, err)
		}
	}
}
