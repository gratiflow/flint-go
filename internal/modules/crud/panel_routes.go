package crud

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

func (h resourceHandler) indexURL(r *web.Request) string {
	return panelweb.ResourceURL(r, cmp.Or(h.targets.List, h.base), "")
}

func (h resourceHandler) page(r *web.Request, def resource.Descriptor, create bool) panelweb.ResourcePage {
	create = create && panelweb.ResourceDocumentAvailable(r, h.targets.CreateForm)
	page := panelweb.ResourcePage{Descriptor: def, URL: h.indexURL(r), CanCreate: create}
	if path := h.collectionURL(r); path != page.URL {
		page.CollectionURL = path
	}
	if create && h.targets.CreateForm != "" && h.targets.CreateForm != h.targets.List+"/create" {
		page.CreateURL = panelweb.ResourceURL(r, h.targets.CreateForm, "")
	}
	return page
}

func (h resourceHandler) isDelete(r *web.Request) bool {
	return h.mutation == resource.Delete || h.mutation == "" && r.Method == http.MethodDelete
}

// Only overlay values for fields that were approved for this form. In
// particular a password input must never contain a prefilled value.
func (h resourceHandler) formValues(
	r *web.Request, record *resource.Record, def resource.Descriptor, op resource.Operation,
) error {
	fn := h.operations.CreateForm
	if op == resource.Update {
		fn = h.operations.EditForm
	}
	if fn == nil {
		return nil
	}
	input := *record
	input.Values = maps.Clone(record.Values)
	values, err := fn(r, input)
	if err != nil {
		return err
	}
	values = maps.Clone(values)
	if record.Values == nil {
		record.Values = make(map[string]any)
	}
	for _, f := range def.Fields {
		value, ok := values[f.Key]
		writable := op == resource.Create && f.Create || op == resource.Update && f.Update
		if ok && f.Read && writable && f.Kind != resource.Password && f.Upload == nil {
			record.Values[f.Key] = value
			delete(values, f.Key)
		}
	}
	if len(values) > 0 {
		return resource.ErrForbidden
	}
	return nil
}

type panelEndpoint struct {
	route             panelweb.Route
	path, method      string
	handler           web.Handler
	typed, record     bool
	page, destination string
	op                resource.Operation
}

func (e panelEndpoint) build(h resourceHandler) (panelweb.Route, error) {
	r := e.route
	r.Path = e.path
	r.Method = e.method
	if r.Handler != nil && e.typed {
		return r, fmt.Errorf("route %q has both HTTP and typed handlers", e.path)
	}
	if r.Destination != "" || panelweb.RouteNavigation(r) != nil {
		return r, errors.New("resource navigation belongs to the resource")
	}
	r = panelweb.BindResourceHandler(r, e.handler, e.page != "")
	if e.page != "" {
		r.Page = cmp.Or(r.Page, e.page)
		r.Destination = e.destination
		return r, panelweb.CheckResourceRoute(r, e.record, http.MethodGet)
	}
	if e.op == resource.Delete {
		return r, panelweb.CheckResourceRoute(r, true, http.MethodDelete, http.MethodPost, http.MethodPut, http.MethodPatch)
	}
	if r.Precognition == nil {
		r.Precognition = h.precognition(e.op)
	}
	return r, panelweb.CheckResourceRoute(r, e.record, http.MethodPost, http.MethodPut, http.MethodPatch)
}

func (h resourceHandler) installPanelRoutes(
	module *panelweb.Module, v panelweb.ResourceRoutes, id, createID, editID string,
) error {
	targets := h.targets
	ops := h.operations
	create, update, remove := h, h, h
	create.mutation, update.mutation, remove.mutation = resource.Create, resource.Update, resource.Delete
	routes := []panelEndpoint{
		{
			route: v.List, path: targets.List, method: cmp.Or(v.List.Method, http.MethodGet),
			handler: h.index, typed: ops.List != nil,
			page: indexPage, destination: id,
		},
		{
			route: v.CreateForm, path: targets.CreateForm, method: cmp.Or(v.CreateForm.Method, http.MethodGet),
			handler: h.createForm, typed: ops.CreateForm != nil,
			page: formComponent, destination: createID,
		},
		{
			route: v.EditForm, path: targets.EditForm, method: cmp.Or(v.EditForm.Method, http.MethodGet),
			handler: h.editForm, typed: ops.EditForm != nil,
			page: formComponent, destination: editID, record: true,
		},
		{
			route: v.Create, path: targets.Create, method: targets.CreateMethod,
			handler: create.create, typed: ops.Create != nil, op: resource.Create,
		},
		{
			route: v.Update, path: targets.Update, method: targets.UpdateMethod,
			handler: update.update, typed: ops.Update != nil, op: resource.Update, record: true,
		},
		{
			route: v.Delete, path: targets.Delete, method: targets.DeleteMethod,
			handler: remove.delete, typed: ops.Delete != nil, op: resource.Delete, record: true,
		},
	}
	def := h.resource.Definition()
	fullPage := def.Presentation != nil && def.Presentation.View == resource.FullPage
	if fullPage || def.DirectView || targets.CustomShow || ops.Show != nil {
		show := panelEndpoint{
			route: v.Show, path: targets.Show, method: cmp.Or(v.Show.Method, http.MethodGet),
			handler: h.show, typed: ops.Show != nil,
			page: showComponent, destination: id + ".view", record: true,
		}
		if !fullPage && def.DirectView {
			show.page, show.destination = indexPage, id
			show.handler = func(r *web.Request) *web.Response { return h.openRecord(r, r.PathValue("id")) }
		} else {
			module.Navigation = append(module.Navigation, panelweb.Navigation{
				ID: show.destination, Title: "View record",
				Titles: map[string]string{"ru": "Просмотр"}, Parent: id, Hidden: true,
			})
		}
		routes = append(routes, show)
	}
	for _, e := range routes {
		route, err := e.build(h)
		if err != nil {
			return fmt.Errorf("resource %q: %w", def.Key, err)
		}
		if h.widget == nil && e.record && e.page == indexPage && e.route.Handler == nil {
			route = panelweb.WithResourceListAccess(route, v.List)
		}
		module.Routes = append(module.Routes, route)
	}
	return nil
}

// POST /tasks/{id}/save and POST /tasks/bulk-actions/{action} overlap in
// Laravel's router. In that case bind the finite set of declared commands
// explicitly, without changing their public URLs or authorization.
func (h resourceHandler) installCommandRoute(module *panelweb.Module, prefix string, keys []string, handler web.Handler) {
	base := h.base + prefix
	conflicts := func(method, path string) bool {
		suffix, ok := strings.CutPrefix(path, h.base+"/{id}/")
		return method == http.MethodPost && ok && !strings.Contains(suffix, "/")
	}
	overlap := conflicts(h.targets.UpdateMethod, h.targets.Update) || conflicts(h.targets.DeleteMethod, h.targets.Delete)
	if len(keys) == 0 || !overlap {
		module.Routes = append(module.Routes, panelweb.Route{Method: http.MethodPost, Path: base + "{action}", Handler: handler})
		return
	}
	for _, key := range keys {
		module.Routes = append(module.Routes, panelweb.Route{
			Method: http.MethodPost, Path: base + key,
			Handler: func(r *web.Request) *web.Response {
				r.SetPathValue("action", key)
				return handler(r)
			},
		})
	}
}
