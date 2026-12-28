package api

import (
	"fmt"
	"net/http"
	"slices"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

func (e endpoint) relation() (laravelmodel.APIManager, error) {
	if host, ok := e.model.(laravelmodel.ManagerHost); ok {
		for _, m := range host.Managers() {
			if manager, ok := m.(laravelmodel.APIManager); ok && m.Key() == e.ext.Key {
				return manager, nil
			}
		}
	}
	return nil, fmt.Errorf("unknown relation manager %q", e.ext.Key)
}

func (e endpoint) validateRelation() error {
	m, err := e.relation()
	if err != nil {
		return err
	}
	if e.ext.Kind == RelationAttach || e.ext.Kind == RelationDetach {
		return m.ValidateLink(e.ext.Kind == RelationAttach)
	}
	if e.ext.Kind == RelationList {
		_, err = m.CompileAPIList(e.ext.Fields, e.publication.PageSize)
		return err
	}
	for _, key := range m.ParentFields() {
		if slices.Contains(e.ext.Fields, key) {
			return fmt.Errorf("parent field %q is set by the relation", key)
		}
	}
	var p Publication
	switch {
	case e.ext.Kind == RelationCreate && m.AllowsWrite(resource.Create):
		p.Create = e.ext.Fields
	case e.ext.Kind == RelationUpdate && m.AllowsWrite(resource.Update):
		p.Update = e.ext.Fields
	default:
		return fmt.Errorf("relation %q does not allow %s", m.Key(), e.ext.Kind)
	}
	return validateWrites(m.Target().Definition(), p)
}

func (e endpoint) runRelation(r *web.Request) (result, error) {
	m, err := e.relation()
	if err != nil {
		return result{}, err
	}
	if laravelmodel.RequiresAccessDecision(m.Target()) && accesscheck.From(r.Context()) == nil {
		return result{}, resource.ErrForbidden
	}
	switch e.ext.Kind {
	case RelationList:
		return e.listRelation(r, m)
	case RelationAttach, RelationDetach:
		return e.linkRelation(r, m)
	default:
		return e.writeRelation(r, m)
	}
}

func (e endpoint) listRelation(r *web.Request, m laravelmodel.APIManager) (result, error) {
	q, fields, err := parseQuery(r.URL.RawQuery, List)
	if err != nil || q.PageSize > e.publication.PageSize {
		return result{}, resource.ErrInvalidQuery
	}
	if q.PageSize == 0 {
		q.PageSize = e.publication.PageSize
	}
	read, err := m.CompileAPIList(e.ext.Fields, q.PageSize)
	if err != nil {
		return result{}, err
	}
	page, err := read(r.Context(), r.PathValue("id"), q, fields)
	if err != nil {
		return result{}, err
	}
	for _, item := range page.Items {
		if err := project(item, fields); err != nil {
			return result{}, err
		}
	}
	return result{status: http.StatusOK, body: page}, nil
}

func (e endpoint) writeRelation(r *web.Request, m laravelmodel.Manager) (result, error) {
	var in payload
	if err := input(r, &in); err != nil || len(in.Values) == 0 {
		return result{}, resource.ErrInvalidQuery
	}
	for key := range in.Values {
		if !slices.Contains(e.ext.Fields, key) {
			return result{}, &resource.ValidationError{}
		}
	}
	revision, err := precondition(r, in.Revision)
	if err != nil || e.ext.Kind == RelationUpdate && revision == "" {
		return result{}, resource.ErrInvalidQuery
	}
	mutation := resource.Mutation{Values: in.Values, Revision: revision}
	id := r.PathValue("id")
	var row resource.Record
	status := http.StatusOK
	switch e.ext.Kind {
	case RelationCreate:
		if revision != "" {
			return result{}, resource.ErrInvalidQuery
		}
		row, err = m.Create(r.Context(), id, mutation)
		status = http.StatusCreated
	case RelationUpdate:
		var out resource.UpdateOutcome
		out, err = m.Update(r.Context(), id, r.PathValue("child"), mutation)
		row = out.Record
	default:
		return result{}, resource.ErrForbidden
	}
	if err != nil {
		return result{}, err
	}
	return result{status: status, body: receipt{ID: row.ID, Revision: row.Revision}}, nil
}

func (e endpoint) linkRelation(r *web.Request, m laravelmodel.APIManager) (result, error) {
	var in struct {
		Revision      string `json:"revision"`
		ChildRevision string `json:"childRevision"`
	}
	if err := input(r, &in); err != nil || in.Revision == "" || in.ChildRevision == "" || len(r.Header.Values("If-Match")) != 0 {
		return result{}, resource.ErrInvalidQuery
	}
	parent := resource.RevisionedID{ID: r.PathValue("id"), Revision: in.Revision}
	child := resource.RevisionedID{ID: r.PathValue("child"), Revision: in.ChildRevision}
	return result{status: http.StatusNoContent}, m.ChangeLink(r.Context(), parent, child, e.ext.Kind == RelationAttach)
}
