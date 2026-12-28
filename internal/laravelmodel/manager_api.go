package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/recordupdate"
	"github.com/gratiflow/flint-go/resource"
)

// APIManager exposes the manager's write grants and scalar child projection.
// The read path never produces panel records, action permissions or pivot data.
type APIManager interface {
	Manager
	AllowsWrite(op resource.Operation) bool
	ValidateLink(attach bool) error
	ChangeLink(ctx context.Context, parent, child resource.RevisionedID, attach bool) error
	CompileAPIList(keys []string, pageSize int) (ManagerList, error)
}

// ManagerList reads linked rows for a saved parent under the caller's policies.
type ManagerList func(ctx context.Context, parentID string, q resource.Query, fields []string) (VersionedPage, error)

func (m *manager[T, R]) AllowsWrite(op resource.Operation) bool {
	return !m.parent.options.DisableUpdate && (op == resource.Create && m.spec.create || op == resource.Update && m.spec.edit)
}

func (m *manager[T, R]) CompileAPIList(keys []string, pageSize int) (ManagerList, error) {
	plan, err := m.target.compileAPIRead(ReadSpec{Key: m.target.descriptor.Key, List: keys, PageSize: pageSize})
	if err != nil {
		return nil, err
	}
	p, ok := plan.(*apiReadProjection[R])
	if !ok {
		return nil, resource.ErrForbidden
	}
	for _, b := range p.meta.list {
		if b.field.Column == m.foreign.field.Column || b.field.Column == m.morphType.field.Column ||
			len(m.spec.columns) > 0 && !slices.Contains(m.spec.columns, b.field.Key) {
			return nil, fmt.Errorf("unavailable relation column %q", b.field.Key)
		}
	}
	return func(ctx context.Context, parentID string, q resource.Query, fields []string) (VersionedPage, error) {
		ctx = db.Writer(ctx)
		parent, err := m.open(ctx, parentID, false)
		if err != nil {
			return VersionedPage{}, err
		}
		return p.relatedPage(ctx, q, fields, func() (*model.Builder[R], error) {
			return m.query(ctx, parent, nil, false)
		})
	}, nil
}

func (p *apiReadProjection[T]) relatedPage(
	ctx context.Context, q resource.Query, fields []string, source func() (*model.Builder[T], error),
) (VersionedPage, error) {
	if !p.meta.acceptsFor(q, nil, nil) {
		return VersionedPage{}, resource.ErrInvalidQuery
	}
	fp, err := p.store.schemaFieldPolicy(ctx)
	if err != nil {
		return VersionedPage{}, err
	}
	cols := filterReadableBindings(p.meta.list, fp)
	if len(cols) == 0 {
		return VersionedPage{}, resource.ErrForbidden
	}
	for _, key := range fields {
		if !slices.ContainsFunc(cols, func(b binding) bool { return b.field.Key == key }) {
			return VersionedPage{}, resource.ErrInvalidQuery
		}
	}
	rows, err := p.store.readPageFor(ctx, q, fp, source)
	if err != nil {
		return VersionedPage{}, err
	}
	page, err := p.projectPage(ctx, rows, cols, fp)
	if err != nil {
		return VersionedPage{}, err
	}
	return VersionedPage{ReadPage: page, Revisions: p.pageRevisions(rows)}, nil
}

func (m *manager[T, R]) ValidateLink(attach bool) error {
	if m.kind != belongsToManyKind || m.parent.options.DisableUpdate ||
		attach && m.spec.attach == nil || !attach && m.spec.detach == nil {
		return errors.New("relation does not allow this link operation")
	}
	if !m.parent.descriptor.Versioned || !m.target.descriptor.Versioned {
		return errors.New("relation links require revision columns on both resources")
	}
	if attach && slices.ContainsFunc(m.pivot, func(p compiledPivotField) bool { return p.field.Required }) {
		return errors.New("cannot attach a relation with required pivot fields")
	}
	return nil
}

// ChangeLink wraps the pair policy on a request-local copy. The manager runs
// this check on both locked rows before modifying the link in its transaction.
func (m *manager[T, R]) ChangeLink(ctx context.Context, parent, child resource.RevisionedID, attach bool) error {
	if err := m.ValidateLink(attach); err != nil {
		return err
	}
	policy := m.spec.detach
	if attach {
		policy = m.spec.attach
	}
	check := func(ctx context.Context, owner T, row R) error {
		// Detach resolves the exact child with its List policy. Attach uses
		// the manager's candidate query, which only checks child visibility.
		if attach {
			if err := m.target.authorize(ctx, resource.List, &row); err != nil {
				return err
			}
		}
		if err := policy(ctx, owner, row); err != nil {
			return err
		}
		if err := checkLinkRevision(m.parent, owner, parent.Revision); err != nil {
			return err
		}
		return checkLinkRevision(m.target, row, child.Revision)
	}
	local := *m
	if attach {
		local.spec.attach = check
		return local.Attach(ctx, parent.ID, []string{child.ID})
	}
	local.spec.detach = check
	return local.Detach(ctx, parent.ID, child.ID)
}

func checkLinkRevision[T any](modelStore *store[T], row T, expected string) error {
	current, ok := modelStore.version(row)
	if !ok {
		return resource.ErrForbidden
	}
	// API conflicts carry no panel projection or values from either row.
	return recordupdate.CheckRevision(expected, current, func() (resource.Record, error) {
		return resource.Record{}, nil
	})
}
