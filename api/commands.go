package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

func (e endpoint) validateCommand() error {
	d, ep := e.model.Definition(), e.ext
	if !ep.readOnly() && (!d.Versioned || d.Snapshot) {
		return errors.New("requires a revision column")
	}
	switch ep.Kind {
	case Action, BulkAction:
		return e.validateAction(ep)
	case CustomRead, CustomUpdate:
		_, err := e.detailPlan()
		if err != nil {
			return err
		}
		if ep.Kind == CustomUpdate {
			return validateWrites(d, Publication{Update: ep.Fields})
		}
	case Trash:
		if !d.SoftDelete {
			return resource.ErrForbidden
		}
		_, err := e.trashPlan()
		return err
	case BulkUpdate:
		return validateWrites(d, Publication{Update: ep.Fields})
	case BulkDelete:
		if d.SoftDelete && !d.BulkTrash {
			return resource.ErrForbidden
		}
	case Restore, BulkRestore, ForceDelete, BulkForceDelete:
		if !d.SoftDelete || ep.Kind == BulkRestore && !d.BulkRestore || ep.Kind == ForceDelete && !d.ForceDelete ||
			ep.Kind == BulkForceDelete && !d.BulkForceDelete {
			return resource.ErrForbidden
		}
	default:
		return resource.ErrForbidden
	}
	return nil
}

type actionModel interface {
	laravelmodel.ActionExecutable
	laravelmodel.CommandModel
}

func (e endpoint) validateAction(ep Endpoint) error {
	exec, ok := e.model.(actionModel)
	if !ok {
		return resource.ErrForbidden
	}
	info, ok := exec.RecordActionInfo(ep.Key)
	if !ok || ep.Kind == BulkAction && (!info.Bulk || info.SideEffectOnly) {
		return errors.New("unknown or incompatible record action")
	}
	keys := exec.APIActionFields(ep.Key)
	if len(keys) != len(ep.Fields) || slices.ContainsFunc(keys, func(k string) bool { return !slices.Contains(ep.Fields, k) }) {
		return errors.New("fields must match all action writes")
	}
	return nil
}

func (e endpoint) detailPlan() (laravelmodel.ReadPlan, error) {
	return laravelmodel.CompileAPIRead(e.model, laravelmodel.ReadSpec{Key: e.publication.Resource, Detail: e.ext.Fields})
}

func (e endpoint) trashPlan() (laravelmodel.ReadPlan, error) {
	return laravelmodel.CompileAPIRead(e.model, laravelmodel.ReadSpec{
		Key: e.publication.Resource, List: e.ext.Fields, PageSize: e.publication.PageSize,
	})
}

func (e endpoint) runCommand(r *web.Request) (result, error) {
	switch e.ext.Kind {
	case CustomRead, CustomUpdate:
		return e.custom(r)
	case Trash:
		return e.readTrash(r)
	case Restore, ForceDelete:
		return e.singleTrash(r)
	case Action, BulkAction:
		return e.executeAction(r)
	case BulkDelete, BulkRestore, BulkForceDelete, BulkUpdate:
		return e.bulk(r)
	default:
		return result{}, resource.ErrForbidden
	}
}

func (e endpoint) readTrash(r *web.Request) (result, error) {
	query, fields, err := parseQuery(r.URL.RawQuery, List)
	if err != nil || len(query.Filters) != 0 || query.Sort.Key != "" {
		return result{}, resource.ErrInvalidQuery
	}
	plan, err := e.trashPlan()
	if err != nil {
		return result{}, resource.ErrForbidden
	}
	page, err := laravelmodel.APITrash(r.Context(), plan, query)
	if err != nil {
		return result{}, err
	}
	for _, k := range fields {
		if !slices.Contains(e.ext.Fields, k) {
			return result{}, resource.ErrInvalidQuery
		}
	}
	for _, row := range page.Items {
		if err = project(row, fields); err != nil {
			return result{}, err
		}
	}
	return result{status: http.StatusOK, body: page}, nil
}

func (e endpoint) singleTrash(r *web.Request) (result, error) {
	var in struct {
		Revision string `json:"revision"`
	}
	if r.URL.RawQuery != "" {
		return result{}, resource.ErrInvalidQuery
	}
	if e.ext.Kind == Restore && r.ContentLength != 0 {
		if err := input(r, &in); err != nil {
			return result{}, err
		}
	}
	revision, err := precondition(r, in.Revision)
	if err != nil || revision == "" {
		return result{}, resource.ErrInvalidQuery
	}
	id := r.PathValue("id")
	if e.ext.Kind == Restore {
		err = e.model.Restore(r.Context(), id, revision)
	} else {
		deletion, ok := e.model.(laravelmodel.ForceDeletable)
		if !ok {
			return result{}, resource.ErrForbidden
		}
		err = deletion.ForceDelete(r.Context(), id, revision)
	}
	return result{status: http.StatusNoContent}, err
}

func (e endpoint) executeAction(r *web.Request) (result, error) {
	var in struct {
		Revision  string                     `json:"revision"`
		Records   []resource.RevisionedID    `json:"records"`
		Confirmed bool                       `json:"confirmed"`
		Values    map[string]json.RawMessage `json:"values"`
	}
	if err := input(r, &in); err != nil {
		return result{}, err
	}
	bulk := e.ext.Kind == BulkAction
	if bulk {
		if in.Revision != "" || len(r.Header.Values("If-Match")) != 0 ||
			len(in.Records) == 0 || len(in.Records) > e.publication.PageSize {
			return result{}, resource.ErrInvalidQuery
		}
	} else {
		revision, err := precondition(r, in.Revision)
		if err != nil || revision == "" || in.Records != nil {
			return result{}, resource.ErrInvalidQuery
		}
		in.Records = []resource.RevisionedID{{ID: r.PathValue("id"), Revision: revision}}
	}
	exec, ok := e.model.(laravelmodel.ActionExecutable)
	if !ok {
		return result{}, resource.ErrForbidden
	}
	out, err := exec.ExecuteAction(r.Context(), laravelmodel.ActionRequest{
		Key: e.ext.Key, Bulk: bulk, Confirmed: in.Confirmed, Records: in.Records, Raw: in.Values, APIFields: e.ext.AccessFields(),
	})
	if err != nil {
		return result{}, err
	}
	return result{status: http.StatusOK, body: map[string]any{"changed": out.Changed, "records": out.Records}}, nil
}

func (e endpoint) bulk(r *web.Request) (result, error) {
	var in struct {
		Records   []resource.RevisionedID    `json:"records"`
		Values    map[string]json.RawMessage `json:"values"`
		Confirmed bool                       `json:"confirmed"`
	}
	if err := input(r, &in); err != nil {
		return result{}, err
	}
	if !in.Confirmed || len(in.Records) == 0 || len(in.Records) > e.publication.PageSize || len(r.Header.Values("If-Match")) != 0 ||
		(e.ext.Kind == BulkUpdate) != (len(in.Values) != 0) {
		return result{}, resource.ErrInvalidQuery
	}
	ctx := r.Context()
	var err error
	switch e.ext.Kind {
	case BulkRestore:
		err = e.model.RestoreMany(ctx, in.Records)
	case BulkForceDelete:
		deletion, ok := e.model.(laravelmodel.ForceDeletable)
		if !ok {
			return result{}, resource.ErrForbidden
		}
		err = deletion.ForceDeleteMany(ctx, in.Records)
	case BulkDelete:
		if e.model.Definition().SoftDelete {
			err = e.model.TrashMany(ctx, in.Records)
		} else {
			err = e.modifyMany(ctx, in.Records, nil)
		}
	case BulkUpdate:
		err = e.modifyMany(ctx, in.Records, in.Values)
	default:
		err = resource.ErrForbidden
	}
	return result{status: http.StatusNoContent}, err
}

func (e endpoint) modifyMany(ctx context.Context, records []resource.RevisionedID, values map[string]json.RawMessage) error {
	op := resource.Delete
	var keys []string
	if len(values) > 0 {
		op = resource.Update
		for k := range values {
			if !slices.Contains(e.ext.Fields, k) {
				return resource.ErrForbidden
			}
			keys = append(keys, k)
		}
	}
	writer, ok := e.model.(laravelmodel.CommandModel)
	if !ok {
		return resource.ErrForbidden
	}
	return writer.APITransaction(ctx, op, records, keys, func(tx context.Context) error {
		for _, row := range records {
			if op == resource.Delete {
				if err := e.model.Delete(tx, row.ID, row.Revision); err != nil {
					return err
				}
			} else {
				if _, err := e.model.Update(tx, row.ID, resource.Mutation{Revision: row.Revision, Values: values}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (e endpoint) custom(r *web.Request) (result, error) {
	plan, err := e.detailPlan()
	if err != nil {
		return result{}, resource.ErrForbidden
	}
	id := r.PathValue("id")
	if r.URL.RawQuery != "" {
		return result{}, resource.ErrInvalidQuery
	}
	if e.ext.Kind == CustomRead {
		return e.customRead(r.Context(), plan, id)
	}
	var in payload
	if err = input(r, &in); err != nil {
		return result{}, err
	}
	revision, err := precondition(r, in.Revision)
	if err != nil || revision == "" {
		return result{}, resource.ErrInvalidQuery
	}
	refs := []resource.RevisionedID{{ID: id, Revision: revision}}
	var out resource.UpdateOutcome
	writer, ok := e.model.(laravelmodel.CommandModel)
	if !ok {
		return result{}, resource.ErrForbidden
	}
	err = writer.APITransaction(r.Context(), resource.Update, refs, e.ext.Fields, func(tx context.Context) error {
		current, err := plan.Read(tx, id)
		if err != nil {
			return err
		}
		patch, err := e.handle(tx, Record{ID: id, Revision: revision, Values: current, Input: in.Values})
		if err != nil {
			return err
		}
		out, err = e.model.UpdateRecord(tx, id, resource.UpdateCommand{Revision: revision, Values: patch})
		return err
	})
	if err != nil {
		return result{}, err
	}
	return result{status: http.StatusOK, body: receipt{ID: out.Record.ID, Revision: out.Record.Revision}}, nil
}

func (e endpoint) customRead(ctx context.Context, plan laravelmodel.ReadPlan, id string) (result, error) {
	row := Record{ID: id}
	var err error
	if e.model.Definition().Versioned {
		row.Values, row.Revision, err = laravelmodel.ReadVersion(ctx, plan, id)
	} else {
		row.Values, err = plan.Read(ctx, id)
	}
	if err != nil {
		return result{}, err
	}
	data, err := e.handle(ctx, row)
	if err != nil {
		return result{}, err
	}
	return result{status: http.StatusOK, body: detail{Data: data, Revision: row.Revision}}, nil
}

func (e endpoint) handle(ctx context.Context, row Record) (map[string]any, error) {
	allowed := make(map[string]bool, len(row.Values))
	for key := range row.Values {
		allowed[key] = true
	}
	for key := range row.Input {
		if !allowed[key] {
			return nil, resource.ErrForbidden
		}
	}
	values, err := e.ext.Handle(ctx, row)
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, resource.ErrInvalidQuery
	}
	for key := range values {
		if !allowed[key] {
			return nil, resource.ErrForbidden
		}
	}
	return values, nil
}
