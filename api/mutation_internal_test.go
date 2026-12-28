package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/resource"
)

func TestStrictWriteInput(t *testing.T) {
	t.Parallel()
	const body = `{"values":{"name":"Test"}}`
	const update = `{"values":{"name":"Test"},"revision":"1"}`
	limit := body + strings.Repeat(" ", (1<<20)-len(body))
	for _, tc := range []struct {
		name, body, tag         string
		create, repeated, valid bool
	}{
		{"create", limit, "", true, false, true},
		{"too large", limit + " ", "", true, false, false},
		{"repeated header", body, "", true, true, false},
		{"repeated value", `{"values":{"name":"A","name":"B"}}`, "", true, false, false},
		{"case", `{"Values":{"name":"B"}}`, "", true, false, false},
		{"unknown", `{"values":{"name":"B"},"extra":false}`, "", true, false, false},
		{"create revision", update, "", true, false, false},
		{"create null revision", `{"values":{"name":"Test"},"revision":null}`, "", true, false, false},
		{"create If-Match", body, `"1"`, true, false, false},
		{"update missing revision", body, "", false, false, false},
		{"update body", update, "", false, false, true},
		{"update header", body, `"1"`, false, false, true},
		{"update both", update, `"1"`, false, false, true},
		{"update conflict", update, `"2"`, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(tc.body)))
			r.Header.Set("Content-Type", "application/json")
			if tc.repeated {
				r.Header.Add("Content-Type", "application/json")
			}
			if tc.tag != "" {
				r.Header.Set("If-Match", tc.tag)
			}
			value, err := mutationInput(r, []string{"name"}, tc.create)
			if !tc.valid {
				if !errors.Is(err, resource.ErrInvalidQuery) {
					t.Fatalf("expected invalid input, got %v", err)
				}
				return
			}
			if err != nil || string(value.Values["name"]) != `"Test"` || !tc.create && value.Revision != "1" {
				t.Fatalf("mutation=%v, err=%v", value, err)
			}
		})
	}
}

func TestUnsupportedWriteDeclarations(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{resource.Gallery, resource.ActionFile} {
		d := resource.Descriptor{Versioned: true, Fields: []resource.Field{{Key: "asset", Kind: kind, Create: true, Update: true}}}
		for _, p := range []Publication{{Update: []string{"asset"}}, {Create: []string{"asset"}}} {
			if err := validateWrites(d, p); err == nil {
				t.Errorf("accepted %s field", kind)
			}
		}
	}
}
