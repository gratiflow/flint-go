package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/cookie"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

type result struct {
	response *web.Response
	status   int
	body     any
}

type responseObserver struct{}

// ObserveResponses puts the API response observer outside middleware that
// may replace a response. Register installs it automatically. Hosts that
// prepend global middleware or rebuild the stack should call this last.
func ObserveResponses(m *laravel.Middleware) {
	m.Global.Remove(responseObserver{})
	m.Global.Prepend(responseObserver{})
}

// A handler's Then hooks run before outer middleware and can still be
// followed by an error or a replacement response. Remember the response
// that actually left the middleware stack. Multiple API packages share
// one observation. Timed-out handlers must never claim success.
func (key responseObserver) Handle(r *web.Request, next web.Next) *web.Response {
	if r.Context().Value(key) != nil {
		return next(r)
	}
	var final atomic.Pointer[web.Response]
	res := next(r.WithContext(context.WithValue(r.Context(), key, &final)))
	final.Store(res)
	return res
}

func notifySuccess(ctx context.Context, response *web.Response) {
	caller, ok := Current(ctx)
	final, _ := ctx.Value(responseObserver{}).(*atomic.Pointer[web.Response])
	if !ok || caller.AfterSuccess == nil || final == nil || response == nil {
		return
	}
	laravel.OnFinish(ctx, func(done context.Context) error {
		if final.Load() == response && done.Err() == nil && bufferedSuccess(response) {
			caller.AfterSuccess(done)
		}
		return nil
	})
}

// Laravel determines a file or stream status while writing it, after
// OnFinish. Those responses have a nil Body. Oversized cookies can also
// cause the kernel to replace a response after middleware has returned.
func bufferedSuccess(response *web.Response) bool {
	if response.Body == nil || response.Cause() != nil {
		return false
	}
	for _, c := range response.Cookies() {
		if len(c.Name)+1+len(cookie.Escape(c.Value)) > 4096 {
			return false
		}
	}
	return response.Status == 0 || response.Status >= http.StatusOK && response.Status < http.StatusMultipleChoices
}

func (e endpoint) serve(r *web.Request) *web.Response {
	ctx, allowed, err := e.admit(r)
	if err != nil {
		return failure(err)
	}
	out, err := allowed.run(r.WithContext(ctx))
	if err != nil {
		return failure(err)
	}
	var response *web.Response
	switch {
	case out.response != nil:
		response = out.response
	case e.publication.Respond != nil:
		response = e.publication.Respond(ctx, e.operation, out.status, out.body)
	case out.status == http.StatusNoContent:
		response = web.NoContent()
		// Keep a known, buffered 204 distinguishable from a deferred stream.
		response.Body = []byte{}
	default:
		response = web.JSON(out.body).WithStatus(out.status)
	}
	if response == nil {
		return failure(errors.New("api: nil response from publication formatter"))
	}
	notifySuccess(ctx, response)
	return response.WithHeader("Cache-Control", "private, no-store")
}

func failure(err error) *web.Response {
	status := http.StatusInternalServerError
	var invalid *resource.ValidationError
	var conflict *resource.ConflictError
	var batchInvalid *resource.BatchEditValidationError
	var batchConflict *resource.BatchEditConflictError
	switch {
	case errors.Is(err, importing.ErrLimit):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrUnauthenticated), errors.Is(err, auth.ErrUnauthenticated):
		status = http.StatusUnauthorized
	case errors.Is(err, access.ErrUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, resource.ErrForbidden), errors.Is(err, access.ErrDenied):
		status = http.StatusForbidden
	case errors.Is(err, resource.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, laravelmodel.ErrInvalidResolverID):
		status = http.StatusInternalServerError
	case errors.Is(err, resource.ErrInvalidQuery):
		status = http.StatusBadRequest
	case errors.As(err, &invalid), errors.As(err, &batchInvalid):
		status = http.StatusUnprocessableEntity
	case errors.As(err, &conflict), errors.As(err, &batchConflict), errors.Is(err, resource.ErrActionUnavailable),
		errors.Is(err, resource.ErrInvalidConfirmation):
		status = http.StatusConflict
	}
	// Resource errors may contain a complete current record or server-only data.
	response := web.JSON(map[string]string{"error": http.StatusText(status)}).WithStatus(status).
		WithHeader("Cache-Control", "private, no-store")
	if status == http.StatusUnauthorized {
		return response.WithHeader("WWW-Authenticate", "Bearer")
	}
	return response
}

func (e endpoint) run(r *web.Request) (result, error) {
	id := r.PathValue("id")
	switch e.operation {
	case List, Detail:
		return e.read(r.Context(), id, r.URL.RawQuery)
	case Create, Update:
		return e.write(r, id)
	case Delete:
		if r.URL.RawQuery != "" {
			return result{}, resource.ErrInvalidQuery
		}
		revision, err := precondition(r, "")
		if err != nil || strings.TrimSpace(revision) == "" {
			return result{}, resource.ErrInvalidQuery
		}
		return result{status: http.StatusNoContent}, e.model.Delete(r.Context(), id, revision)
	default:
		return e.runEndpoint(r)
	}
}

type payload struct {
	Values   map[string]json.RawMessage `json:"values"`
	Revision json.RawMessage            `json:"revision"`
}

type receipt struct {
	ID       string `json:"id"`
	Revision string `json:"revision,omitempty"`
}

func precondition(r *web.Request, revision string) (string, error) {
	if len(r.Header.Values("If-Match")) == 0 {
		return revision, nil
	}
	tag := r.Header.Get("If-Match")
	if len(r.Header.Values("If-Match")) != 1 || len(tag) < 3 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return "", resource.ErrInvalidQuery
	}
	tag = tag[1 : len(tag)-1]
	if strings.ContainsAny(tag, "\",") || revision != "" && revision != tag {
		return "", resource.ErrInvalidQuery
	}
	return tag, nil
}

func (p payload) revision(r *web.Request) (string, error) {
	var value string
	if p.Revision != nil && (json.Unmarshal(p.Revision, &value) != nil || strings.TrimSpace(value) == "") {
		return "", resource.ErrInvalidQuery
	}
	return precondition(r, value)
}

func mutationInput(r *web.Request, fields []string, create bool) (resource.Mutation, error) {
	var in payload
	if err := input(r, &in); err != nil || len(in.Values) == 0 {
		return resource.Mutation{}, resource.ErrInvalidQuery
	}
	revision, err := in.revision(r)
	if err != nil || create && revision != "" || !create && strings.TrimSpace(revision) == "" {
		return resource.Mutation{}, resource.ErrInvalidQuery
	}
	for key := range in.Values {
		if !slices.Contains(fields, key) {
			return resource.Mutation{}, &resource.ValidationError{}
		}
	}
	return resource.Mutation{Values: in.Values, Revision: revision}, nil
}

func (e endpoint) write(r *web.Request, id string) (result, error) {
	fields := e.publication.Create
	if e.operation == Update {
		fields = e.publication.Update
	}
	mutation, err := mutationInput(r, fields, e.operation == Create)
	if err != nil {
		return result{}, err
	}
	var row resource.Record
	status := http.StatusOK
	if e.operation == Create {
		row, err = e.model.Create(r.Context(), mutation)
		status = http.StatusCreated
	} else {
		row, err = e.model.Update(r.Context(), id, mutation)
	}
	if err != nil {
		return result{}, err
	}
	return result{status: status, body: receipt{ID: row.ID, Revision: row.Revision}}, nil
}

type detail struct {
	Data     map[string]any `json:"data"`
	Revision string         `json:"revision,omitempty"`
}

func (e endpoint) read(ctx context.Context, id, raw string) (result, error) {
	query, fields, err := parseQuery(raw, e.operation)
	if err != nil {
		return result{}, err
	}
	if e.operation == List {
		return e.list(ctx, query, fields)
	}
	var item detail
	if e.model.Definition().Versioned {
		item.Data, item.Revision, err = laravelmodel.ReadVersion(ctx, e.plan, id)
	} else {
		item.Data, err = e.plan.Read(ctx, id)
	}
	if err != nil {
		return result{}, err
	}
	if err = project(item.Data, fields); err != nil {
		return result{}, err
	}
	return result{status: http.StatusOK, body: item}, nil
}

func project(row map[string]any, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	for _, key := range keys {
		if _, ok := row[key]; !ok {
			return resource.ErrInvalidQuery
		}
	}
	for key := range row {
		if !slices.Contains(keys, key) {
			delete(row, key)
		}
	}
	return nil
}

func parseQuery(raw string, op Operation) (resource.Query, []string, error) {
	q := resource.Query{Page: 1, Filters: map[string]string{}}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return q, nil, resource.ErrInvalidQuery
	}
	var fields []string
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" {
			return q, nil, resource.ErrInvalidQuery
		}
		if key == "fields" {
			fields = strings.Split(entries[0], ",")
			if len(fields) > 100 {
				return q, nil, resource.ErrInvalidQuery
			}
			continue
		}
		if op != List || !setOption(&q, key, entries[0]) {
			return q, nil, resource.ErrInvalidQuery
		}
	}
	return q, fields, nil
}

func setOption(q *resource.Query, key, value string) bool {
	switch key {
	case "page", "pageSize":
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 {
			return false
		}
		if key == "page" {
			q.Page = n
		} else {
			q.PageSize = n
		}
	case "sort":
		name, desc := strings.CutPrefix(value, "-")
		if name == "" {
			return false
		}
		q.Sort = resource.Sort{Key: name, Direction: resource.Ascending}
		if desc {
			q.Sort.Direction = resource.Descending
		}
	case "search":
		q.Filters[resource.Search] = value
	default:
		field, ok := strings.CutPrefix(key, "filter[")
		if !ok || !strings.HasSuffix(field, "]") {
			return false
		}
		field = strings.TrimSuffix(field, "]")
		if field == "" || field == resource.Search {
			return false
		}
		q.Filters[field] = value
	}
	return true
}

func (e endpoint) list(ctx context.Context, query resource.Query, fields []string) (result, error) {
	page, err := e.plan.List(ctx, query)
	if err != nil {
		return result{}, err
	}
	if err = projectPage(ctx, e.plan, page, fields); err != nil {
		return result{}, err
	}
	return result{status: http.StatusOK, body: page}, nil
}

func projectPage(ctx context.Context, plan laravelmodel.ReadPlan, page laravelmodel.ReadPage, fields []string) error {
	if len(fields) == 0 {
		return nil
	}
	catalog, err := laravelmodel.ReadCatalogFor(ctx, plan)
	if err != nil {
		return err
	}
	for _, key := range fields {
		if !slices.ContainsFunc(catalog.List, func(f laravelmodel.ReadField) bool { return f.Key == key }) {
			return resource.ErrInvalidQuery
		}
	}
	for _, row := range page.Items {
		if err := project(row, fields); err != nil {
			return err
		}
	}
	return nil
}
