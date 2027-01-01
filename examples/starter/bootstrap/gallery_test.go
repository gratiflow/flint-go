package bootstrap //nolint:testpackage // Exercise the gallery's private in-memory receipt store directly.

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
)

func TestGalleryStockReceipts(t *testing.T) {
	var stock galleryStockState
	var anonymous flint.Principal
	owner := flint.Principal{Namespace: "staff", Subject: "owner"}
	other := flint.Principal{Namespace: "staff", Subject: "other"}
	const id = "0123456789abcdef0123456789abcdef"

	request := func(actor flint.Principal, method, path, body string) *web.Request {
		ctx := t.Context()
		if actor != anonymous {
			ctx = flint.WithPrincipal(ctx, actor)
		}
		return web.NewRequest(httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
	}
	apply := func(actor flint.Principal, requestID, version string, quantity int) *web.Response {
		body := fmt.Sprintf(`{"requestId":%q,"version":%q,"quantity":%d}`, requestID, version, quantity)
		return stock.apply(request(actor, http.MethodPost, "/", body))
	}
	lookup := func(actor flint.Principal, requestID, version string) *web.Response {
		query := url.Values{"requestId": {requestID}, "version": {version}}
		return stock.lookup(request(actor, http.MethodGet, "/?"+query.Encode(), ""))
	}
	check := func(res *web.Response, status int, want map[string]any) {
		t.Helper()
		if res.Status != status {
			t.Fatalf("got HTTP %d (%s), want %d", res.Status, res.Body, status)
		}
		if want != nil {
			var body map[string]any
			if err := json.Unmarshal(res.Body, &body); err != nil || !maps.Equal(body, want) {
				t.Fatalf("got %s, want %v (decode error %v)", res.Body, want, err)
			}
		}
	}
	tag := regexp.MustCompile(`^v1:[0-9a-f]{32}$`)
	preview := func(actor flint.Principal, quantity int) string {
		t.Helper()
		res := stock.preview(request(actor, http.MethodPost, "/", fmt.Sprintf(`{"quantity":%d}`, quantity)))
		check(res, http.StatusOK, nil)
		var plan map[string]string
		if err := json.Unmarshal(res.Body, &plan); err != nil {
			t.Fatal(err)
		}
		if !tag.MatchString(plan["version"]) {
			t.Fatalf("expected an opaque stock version, got %q", plan["version"])
		}
		return plan["version"]
	}

	check(stock.preview(request(anonymous, http.MethodPost, "/", `{"quantity":42}`)), http.StatusForbidden, nil)
	version := preview(owner, 42)
	// This fixed key and actor produce a tag without even a coincidental "42".
	if strings.Contains(version, "42") {
		t.Fatalf("unexpected literal quantity in version %q", version)
	}
	check(apply(anonymous, id, version, 42), http.StatusForbidden, nil)
	rejected := map[string]any{"applied": false}
	check(apply(owner, id, version, 43), http.StatusConflict, rejected)
	check(apply(other, id, version, 42), http.StatusConflict, rejected)
	applied := map[string]any{"applied": true, "quantity": 42.0}
	check(apply(owner, id, version, 42), http.StatusOK, applied)
	check(apply(owner, id, version, 42), http.StatusOK, applied)

	// Valid fresh previews cannot authorize reuse of an existing request ID.
	changed := preview(owner, 43)
	check(apply(owner, id, version, 43), http.StatusConflict, rejected)
	check(apply(owner, id, changed, 43), http.StatusConflict, rejected)
	check(apply(owner, id, changed, 42), http.StatusConflict, rejected)
	check(apply(other, id, version, 42), http.StatusConflict, rejected)
	check(apply(other, id, preview(other, 42), 42), http.StatusConflict, rejected)

	committed := map[string]any{"status": "committed", "quantity": 42.0}
	check(lookup(anonymous, id, version), http.StatusForbidden, nil)
	check(lookup(other, id, version), http.StatusForbidden, nil)
	check(lookup(owner, id, changed), http.StatusConflict, nil)
	check(lookup(owner, "bad", version), http.StatusBadRequest, nil)
	check(lookup(owner, id, " "), http.StatusBadRequest, nil)
	check(lookup(owner, id, version), http.StatusOK, committed)

	for i := range 63 {
		check(apply(owner, fmt.Sprintf("%032x", i), version, 42), http.StatusOK, applied)
	}
	check(lookup(owner, id, version), http.StatusOK, committed)
	// A replay must not refresh the original receipt's place in the ring.
	check(apply(owner, id, version, 42), http.StatusOK, applied)
	check(apply(owner, fmt.Sprintf("%032x", 63), version, 42), http.StatusOK, applied)
	check(lookup(owner, id, version), http.StatusOK, map[string]any{"status": "unknown", "quantity": 0.0})
}
