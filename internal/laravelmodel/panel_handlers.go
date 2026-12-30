package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
)

// PanelTargets keeps auxiliary operations separate from configurable CRUD paths.
type PanelTargets struct {
	CustomList                                               bool
	CustomShow                                               bool
	List, Show, CreateForm, EditForm, Create, Update, Delete string
	CreateMethod, UpdateMethod, DeleteMethod                 string
}

func (s *store[T]) PanelTargets() PanelTargets { return s.options.Targets }

// ResourceUpdate supplies the validated candidate, submitted changes and hook adjustments.
// Values uses public field keys. The service must compare Revision at write time.
type ResourceUpdate[T any] struct {
	Original  T
	Candidate T
	Values    map[string]any
	Revision  string
}

// ResourceHandlers supplies panel-only business operations. A service owns its
// writes, including checking the revision atomically. No ORM write follows.
// List is responsible for filtering its own data source by the current principal.
// Show receives a visible row. Form handlers customize already projected values.
type ResourceHandlers[T any] struct {
	List       func(context.Context, resource.Query) (datagrid.Page[T], error)
	Show       func(context.Context, T) (T, error)
	CreateForm func(context.Context, resource.Record) (map[string]any, error)
	EditForm   func(context.Context, resource.Record) (map[string]any, error)
	Create     func(context.Context, T) error
	Update     func(context.Context, ResourceUpdate[T]) error
	Delete     func(context.Context, T) error
}

// PanelOperations binds callbacks to the compiled resource without changing
// REST, actions, imports or direct Records callers.
type PanelOperations struct {
	FormKeys                             []string
	ResolveActionForm                    func(context.Context, string, ActionFormRequest) (ActionFormState, error)
	BulkKeys, CollectionKeys, UpdateKeys []string
	List                                 func(context.Context, resource.Query) (resource.Page, error)
	Show                                 func(context.Context, string) (resource.Record, error)
	CreateForm, EditForm                 func(context.Context, resource.Record) (map[string]any, error)
	Create                               func(context.Context, resource.Mutation) (resource.Record, error)
	Update                               func(context.Context, string, resource.Mutation) (resource.UpdateOutcome, error)
	Delete                               func(context.Context, string, string) error
}

func (s *store[T]) PanelOperations() PanelOperations {
	h := s.options.Handlers
	ops := PanelOperations{CreateForm: h.CreateForm, EditForm: h.EditForm}
	for _, a := range s.recordActions {
		if a.resolve != nil {
			ops.FormKeys = append(ops.FormKeys, a.info.Key)
			ops.ResolveActionForm = s.resolveActionForm
		}
		if a.info.Bulk {
			ops.BulkKeys = append(ops.BulkKeys, a.info.Key)
		}
	}
	for _, a := range s.collectionActions {
		ops.CollectionKeys = append(ops.CollectionKeys, a.spec.Key)
	}
	for _, a := range s.bulkUpdates {
		ops.UpdateKeys = append(ops.UpdateKeys, a.Key)
	}
	if h.List != nil {
		ops.List = s.panelList
	}
	if h.Show != nil {
		ops.Show = s.panelShow
	}
	if h.Create != nil {
		ops.Create = s.panelCreate
	}
	if h.Update != nil {
		ops.Update = s.panelUpdate
	}
	if h.Delete != nil {
		ops.Delete = s.panelDelete
	}
	return ops
}

func (s *store[T]) panelList(ctx context.Context, query resource.Query) (resource.Page, error) {
	if err := s.Authorize(ctx, resource.List); err != nil {
		return resource.Page{}, err
	}
	if err := s.ValidateListQueryFor(ctx, query); err != nil {
		return resource.Page{}, err
	}
	page, err := s.options.Handlers.List(ctx, query)
	if err != nil {
		return resource.Page{}, err
	}
	fp, err := s.schemaFieldPolicy(ctx)
	if err != nil {
		return resource.Page{}, err
	}
	filters, mode, err := s.trashFilter(query.Filters)
	if err != nil {
		return resource.Page{}, err
	}
	rows, err := s.panelRows(ctx, page.Rows, filters, mode, fp)
	if err != nil {
		return resource.Page{}, err
	}
	canCreate, err := s.permission(ctx, resource.Create, nil)
	if err != nil {
		return resource.Page{}, err
	}
	return resource.Page{
		Records: rows, Page: page.Page, PageSize: page.PageSize, Total: page.Total,
		Navigation: page.Navigation, CanCreate: canCreate && mode != resource.TrashedOnly,
	}, nil
}

// Permissions, actions, revisions and edit buffers come from stored models.
func (s *store[T]) panelRows(
	ctx context.Context, rows []T, filters map[string]string, mode resource.TrashedMode, fp resolvedFieldPolicy,
) ([]resource.Record, error) {
	if len(rows) == 0 {
		return []resource.Record{}, nil
	}
	q, err := s.listQueryForMode(ctx, filters, mode, fp)
	if err != nil {
		return nil, err
	}
	refs := make([]resource.RevisionedID, len(rows))
	for i, row := range rows {
		id, err := s.id(reflect.ValueOf(row))
		if err != nil {
			return nil, err
		}
		refs[i].ID = id
	}
	scoped, err := s.selectionRows(ctx, q, refs)
	if err != nil {
		return nil, err
	}
	originals := make([]T, len(rows))
	for i, ref := range refs {
		row, ok := scoped[ref.ID]
		if !ok {
			return nil, resource.ErrNotFound
		}
		if err := s.authorize(ctx, resource.List, &row); err != nil {
			return nil, err
		}
		originals[i] = row
		delete(scoped, ref.ID)
	}
	return s.recordsForDisplay(ctx, originals, rows, fp)
}

func (s *store[T]) panelShow(ctx context.Context, id string) (resource.Record, error) {
	row, err := s.detailRow(ctx, id)
	if err != nil {
		return resource.Record{}, err
	}
	result, err := s.options.Handlers.Show(ctx, *row)
	if err != nil {
		return resource.Record{}, err
	}
	if key, err := s.id(reflect.ValueOf(result)); err != nil || key != id {
		return resource.Record{}, resource.ErrNotFound
	}
	// detailRow verified the stored row's scope. A display projection can
	// omit scope columns, but must keep the ID and pass both field policies.
	fp, err := s.schemaFieldPolicy(ctx)
	if err != nil {
		return resource.Record{}, err
	}
	records, err := s.recordsForDisplay(ctx, []T{*row}, []T{result}, fp)
	if err != nil {
		return resource.Record{}, err
	}
	record := records[0]
	record.RichTextDocs = s.richTextDocsFor(ctx, result)
	for k := range record.RichTextDocs {
		if _, visible := record.Values[k]; !visible {
			delete(record.RichTextDocs, k)
		}
	}
	return record, nil
}

// A service call may use another database or RPC. Finish the local validation
// transaction before dispatch. The service owns the final version comparison.
func (s *store[T]) panelUpdate(ctx context.Context, id string, input resource.Mutation) (resource.UpdateOutcome, error) {
	if err := s.checkGroups(input, nil); err != nil {
		return resource.UpdateOutcome{}, err
	}
	tx, err := s.writeContext(ctx)
	if err != nil {
		return resource.UpdateOutcome{}, err
	}
	change, err := db.TransactionValue(tx, func(tx context.Context) (ResourceUpdate[T], error) {
		return s.preparePanelUpdate(tx, id, input)
	})
	if err != nil {
		return resource.UpdateOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return resource.UpdateOutcome{}, err
	}
	if len(change.Values) == 0 {
		return resource.UpdateOutcome{}, nil
	}
	if err := s.options.Handlers.Update(ctx, change); err != nil {
		return resource.UpdateOutcome{}, err
	}
	return resource.UpdateOutcome{Record: resource.Record{ID: id, Values: map[string]any{}}, Changed: true}, nil
}

func (s *store[T]) preparePanelUpdate(tx context.Context, id string, input resource.Mutation) (ResourceUpdate[T], error) {
	var change ResourceUpdate[T]
	ops := s.operationsFor(input, writePlan[T]{})
	row, err := ops.Lock(tx, id)
	if err != nil {
		return change, err
	}
	if err := ops.Authorize(tx, &row); err != nil {
		return change, err
	}
	if err := s.checkRevision(tx, row, input.Revision); err != nil {
		return change, err
	}
	fp, err := s.effectiveFieldPolicy(tx, &row)
	if err != nil {
		return change, err
	}
	if err := s.checkManyMutationPolicy(resource.Update, input.Values, fp); err != nil {
		return change, err
	}
	values, err := s.validateFor(resource.Update, input, fp)
	if err != nil {
		return change, err
	}
	if err := s.validateRelationsFor(tx, id, values); err != nil {
		return change, err
	}
	if len(values) == 0 {
		return change, nil
	}
	candidate := row
	children, err := s.prepareUpdate(input, &candidate)(tx, row, values)
	if err != nil {
		return change, err
	}
	if children != nil {
		return change, errors.New("typed panel update cannot persist nested groups")
	}
	if err := s.checkRatings(tx, row, values, false); err != nil {
		return change, err
	}
	if err := s.validateRichTextImages(tx, &row, values); err != nil {
		return change, err
	}
	change = ResourceUpdate[T]{Original: row, Candidate: candidate, Values: map[string]any{}, Revision: input.Revision}
	for _, field := range s.fields {
		if v, ok := values[field.field.Column]; ok {
			change.Values[field.field.Key] = v
		}
	}
	return change, nil
}

func (s *store[T]) panelCreate(ctx context.Context, input resource.Mutation) (resource.Record, error) {
	var candidate T
	probe := *s
	probe.captureCreate = func(row T) { candidate = row }
	if _, err := probe.Create(ctx, input); err != nil {
		return resource.Record{}, err
	}
	if err := ctx.Err(); err != nil {
		return resource.Record{}, err
	}
	if err := s.options.Handlers.Create(ctx, candidate); err != nil {
		return resource.Record{}, err
	}
	return resource.Record{Values: map[string]any{}}, nil
}

func (s *store[T]) panelDelete(ctx context.Context, id, revision string) error {
	if !s.deleteEnabled() {
		return resource.ErrForbidden
	}
	tx, err := s.writeContext(ctx)
	if err != nil {
		return err
	}
	row, err := db.TransactionValue(tx, func(tx context.Context) (T, error) {
		if s.descriptor.SoftDelete {
			return s.prepareTrashTransition(tx, id, revision, resource.Delete)
		}
		return s.prepareDelete(tx, id, revision)
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.options.Handlers.Delete(ctx, row)
}

func (s *store[T]) checkPanelHandlers() error {
	h := s.options.Handlers
	if h.Create != nil || h.Update != nil {
		if len(s.groups) > 0 || len(s.many) > 0 || len(s.morphs) > 0 || s.wizard != nil || len(s.sections) > 0 {
			return fmt.Errorf("typed panel writes require a flat form for %q", s.descriptor.Key)
		}
		for _, f := range s.fields {
			if f.field.Upload != nil || f.field.Gallery != nil || f.field.RichTextImages != nil {
				return fmt.Errorf("typed panel writes cannot manage file field %q", f.field.Key)
			}
		}
	}
	return nil
}
