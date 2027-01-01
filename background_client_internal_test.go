package flint

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gratiflow/flint-go/internal/clientbundle"
	"github.com/gratiflow/flint-go/operations"
)

func TestExternalOperationsClientCapability(t *testing.T) {
	t.Parallel()
	source := operations.ExternalSource{
		ID:        "reports",
		Authorize: func(context.Context, operations.ExternalActor) error { return nil },
		List: func(context.Context, operations.ExternalActor, operations.ExternalQuery) (operations.ExternalPage, error) {
			return operations.ExternalPage{}, nil
		},
	}
	for _, client := range []Client{React, Vue} {
		t.Run(string(client), func(t *testing.T) {
			t.Parallel()
			load := func(capability string) clientBundle {
				t.Helper()
				manifest := fmt.Sprintf(`{"client":%q,"contract":9,
					"pages":["Flint/Root","Flint/Error","Flint/Operations"],
					"slots":["flint.operations"]%s}`, client, capability)
				bundle, err := clientbundle.Load(client, fstest.MapFS{
					"flint-manifest.json": {Data: []byte(manifest)},
					"app.js":              {Data: []byte("app")},
					"style.css":           {Data: []byte("style")},
				})
				if err != nil {
					t.Fatal(err)
				}
				return bundle
			}
			cfg := Config{Client: client, Authorize: func(context.Context, Principal) error { return nil }}
			legacy := load("")
			native := New(cfg, operations.Module(operations.Config{}))
			if _, err := native.compile(legacy, nil); err != nil {
				t.Fatalf("native operations must still load on a legacy client: %v", err)
			}
			mixed := New(cfg, operations.Module(operations.Config{ExternalSources: []operations.ExternalSource{source}}))
			if _, err := mixed.compile(legacy, nil); err == nil || !strings.Contains(err.Error(), "externalOperations") {
				t.Errorf("missing externalOperations must prevent startup: %v", err)
			}
			if _, err := mixed.compile(load(`,"externalOperations":true`), nil); err != nil {
				t.Errorf("current client rejected: %v", err)
			}
			legacy.DevHMR = true
			if _, err := mixed.compile(legacy, nil); err != nil {
				t.Errorf("local HMR with a stale manifest rejected: %v", err)
			}
		})
	}
}
