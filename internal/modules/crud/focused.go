package crud

import (
	"context"
	"net/http"

	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// OpenRecord renders the normal index and its existing detail component, or the
// full-page Show view when Presentation.View is resource.FullPage.
func OpenRecord(r *web.Request, resources map[string]laravelmodel.Compiled, key, id string) *web.Response {
	source := resources[key]
	if source == nil {
		return web.Abort(http.StatusNotFound)
	}
	h := handlerFor(source, resources, source.Definition(), "/"+key)
	if h.targets.CustomShow {
		// Follow the registered route so all of its middleware and policies run.
		return web.Redirect(panelweb.ResourceURL(r, h.targets.Show, id))
	}
	if def := source.Definition(); def.Presentation != nil && def.Presentation.View == resource.FullPage {
		return h.showRecord(r, id)
	}
	return h.openRecord(r, id)
}

func (h resourceHandler) focusedRecord(ctx context.Context, id string) (resource.Record, error) {
	if h.operations.Show != nil {
		return h.operations.Show(ctx, id)
	}
	return h.resource.FocusedRecord(ctx, id)
}

func (h resourceHandler) openRecord(r *web.Request, id string) *web.Response {
	record, err := h.focusedRecord(r, id)
	if err != nil {
		return h.resourceError(r, err)
	}
	h.focused = &record
	return h.index(r)
}

func (h resourceHandler) show(r *web.Request) *web.Response {
	return h.showRecord(r, r.PathValue("id"))
}

func (h resourceHandler) showRecord(r *web.Request, id string) *web.Response {
	record, err := h.focusedRecord(r, id)
	if err != nil {
		return h.resourceError(r, err)
	}
	definition, err := h.descriptorFor(r, id, resource.List)
	if err != nil {
		return h.resourceError(r, err)
	}
	rows, _ := h.indexRows(r, []resource.Record{record}, definition, false, false)
	rows[0].RichTextDocs = record.RichTextDocs
	h.putRelationLinks(r, rows, nil)
	collection := h.indexURL(r)
	canCreate := h.resource.Authorize(r, resource.Create) == nil
	query, _ := listQuery(r)
	selection := panelweb.ListSelection(query)
	backURL := collection
	if selection != "" {
		backURL += "?" + selection
	}
	if h.widget != nil {
		backURL = h.widgetBack(r)
	}
	props := inertia.Props{
		resourceProp: h.page(r, definition, canCreate),
		recordProp:   rows[0],
		"backUrl":    backURL,
	}
	if selection != "" {
		props["formQuery"] = selection
	}
	h.putRecordActions(r, props, rows)
	if h.hasDetailAttachments(r) {
		props["detailAttachments"] = true
	}
	panelweb.DeliverFormFeedback(r, props)
	return inertia.Render(showComponent, props)
}
