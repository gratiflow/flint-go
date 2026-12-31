package crud

import (
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// List state is an optional hint. A stale or malformed selection must not
// prevent opening a record or turn a committed write into a failed visit.
func (h resourceHandler) formSelection(r *web.Request) resource.Query {
	if r.URL.RawQuery == "" {
		return resource.Query{}
	}
	query, err := listQuery(r)
	if err != nil {
		return resource.Query{}
	}
	if scoped, ok := h.fieldScoped(); ok && scoped.HasFieldPolicy() {
		if scoped.ValidateListQueryFor(r, query) != nil {
			return resource.Query{}
		}
		return query
	}
	if h.resource.ValidateListQuery(query) != nil {
		return resource.Query{}
	}
	return query
}

func (h resourceHandler) listLocation(r *web.Request) string {
	if h.widget != nil {
		// JSON form submissions also navigate to this destination. The
		// widget's own list URL only serves data, never an Inertia page.
		return h.widgetBack(r)
	}
	return panelweb.ListLocation(h.indexURL(r), h.formSelection(r))
}
