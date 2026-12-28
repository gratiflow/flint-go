package settings

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/resource"
)

type row[P interface{ TablePrefix() string }] struct {
	ID          string            `db:"id,pk"`
	Publication string            `db:"publication"`
	Resource    string            `db:"resource"`
	Disabled    bool              `db:"disabled"`
	Operations  db.JSON[[]string] `db:"operations"`
	Guest       db.JSON[[]string] `db:"guest"`
	List        db.JSON[[]string] `db:"list_fields"`
	Detail      db.JSON[[]string] `db:"detail_fields"`
	Create      db.JSON[[]string] `db:"create_fields"`
	Update      db.JSON[[]string] `db:"update_fields"`
	Filters     db.JSON[[]string] `db:"filters"`
	Sorts       db.JSON[[]string] `db:"sorts"`
	PageSize    int64             `db:"page_size"`
	Revision    int64             `db:"revision"`
}

func (row[P]) TableName() string {
	var prefix P
	return prefix.TablePrefix() + "api_settings"
}

func (r row[P]) options() map[string][]string {
	return map[string][]string{
		Operations: r.Operations.V, Guest: r.Guest.V, List: r.List.V, Detail: r.Detail.V,
		Create: r.Create.V, Update: r.Update.V, Filters: r.Filters.V, Sorts: r.Sorts.V,
	}
}

// Migration creates the settings and credential grant tables in the host.
func (m *Manager) Migration() db.Migration {
	return db.Migration{Name: "2026_12_27_000000_create_" + m.table, Run: func(ctx context.Context) error {
		if exists, err := schema.HasTable(ctx, m.table); err != nil {
			return err
		} else if !exists {
			if err := schema.Create(ctx, m.table, func(t *schema.Blueprint) {
				t.String("id").Length(128).Primary()
				t.String("publication").Length(64)
				t.String("resource").Length(64)
				t.Boolean(Disabled)
				t.BigInteger(PageSize)
				t.BigInteger("revision")
				for _, column := range optionColumns {
					t.LongText(column.key)
				}
			}); err != nil {
				return err
			}
		}
		// MySQL may persist both tables before Laravel records the migration.
		if exists, err := schema.HasTable(ctx, m.grantTable); err != nil || exists {
			return err
		}
		return schema.Create(ctx, m.grantTable, func(t *schema.Blueprint) {
			t.String("id").Length(64).Primary()
			t.Boolean("revoked")
			t.LongText("limits")
		})
	}}
}

// Seed initializes new managed publications to the explicitly declared
// ceiling. Running it again preserves disabled state and all edits.
func (m *Manager) Seed(ctx context.Context) error {
	if !accesscheck.AllowsMutation(ctx) {
		return resource.ErrForbidden
	}
	// Concurrent first boots can deadlock when InnoDB scans a small table
	// for validation. Retry only transient lock failures, as a whole transaction.
	return db.TransactionWithAttempts(db.Writer(ctx), 3, func(tx context.Context) error {
		// Each row binds 14 parameters. Keep even a full batch below 999.
		for names := range slices.Chunk(m.managedNames(), 64) {
			if err := m.seedBatch(tx, names); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *Manager) seedBatch(ctx context.Context, names []string) error {
	ids := make([]string, len(names))
	values := make([]db.Values, len(names))
	for i, name := range names {
		e := m.entries[name]
		ids[i] = recordID(name)
		values[i] = db.Values{
			"id": ids[i], "publication": name, "resource": e.resource,
			Disabled: false, PageSize: e.pageSize, "revision": 1,
		}
		for _, column := range optionColumns {
			values[i][column.key] = db.NewJSON(append([]string{}, e.options[column.key]...))
		}
	}
	table := db.Table(m.table)
	if _, err := table.InsertOrIgnore(ctx, values...); err != nil {
		return err
	}
	// An ignored insert does not prove a matching, readable row exists.
	// A locking read sees concurrent commits even if a previous batch
	// established a repeatable-read snapshot. Validation only needs a shared lock.
	rows, err := table.WhereIn("id", ids).SharedLock().Get[row[defaultPrefix]](db.Writer(ctx))
	if err != nil {
		return err
	}
	byID := make(map[string]*row[defaultPrefix], len(rows))
	for i := range rows {
		byID[rows[i].ID] = &rows[i]
	}
	for i, name := range names {
		r := byID[ids[i]]
		if r == nil {
			return sql.ErrNoRows
		}
		if err := r.validate(name, m.entries[name]); err != nil {
			return err
		}
	}
	return nil
}

// Settings is an api.Config.Settings callback. Missing managed rows and
// unavailable storage fail closed. A code-only publication has no SQL lookup.
func (m *Manager) Settings(ctx context.Context, name string) (*api.Restrictions, error) {
	return m.settings(ctx, name, false)
}

func (m *Manager) settings(ctx context.Context, name string, lock bool) (*api.Restrictions, error) {
	e, ok := m.entries[name]
	if !ok {
		return nil, resource.ErrForbidden
	}
	if len(e.editable) == 0 {
		return &api.Restrictions{}, nil
	}
	q := db.Table(m.table).WhereEq("id", recordID(name))
	if lock {
		q = q.LockForUpdate()
	}
	r, err := q.First[row[defaultPrefix]](db.Writer(ctx))
	if err != nil {
		return nil, err
	}
	if err := r.validate(name, e); err != nil {
		return nil, err
	}
	return effective(e, r), nil
}

func (r row[P]) validate(name string, e entry) error {
	if r.Publication != name || r.Resource != e.resource || r.Revision <= 0 || r.PageSize < 0 {
		return errors.New("api settings: publication does not match its declaration")
	}
	return nil
}

func effective(e entry, r row[defaultPrefix]) *api.Restrictions {
	stored := r.options()
	keys := func(key string) []string {
		// Always return a present, possibly empty list. Nil would inherit
		// every newly declared field after an application update.
		out := []string{}
		for _, value := range e.options[key] {
			if slices.Contains(stored[key], value) {
				out = append(out, value)
			}
		}
		return out
	}
	limits := &api.Restrictions{
		Disabled: r.Disabled, RequireGrant: true, Operations: []api.Operation{}, Guest: []api.Operation{},
		Fields: map[api.Operation][]string{
			api.List: keys(List), api.Detail: keys(Detail), api.Create: keys(Create), api.Update: keys(Update),
		},
		Filters: keys(Filters), Sorts: keys(Sorts), PageSize: min(e.pageSize, int(r.PageSize)),
	}
	for _, op := range e.operations {
		key := string(op)
		if fields := e.endpointFields[op]; fields != nil {
			limits.Fields[op] = []string{}
			for _, field := range fields {
				if slices.Contains(stored[Operations], endpointOption(op, field)) {
					limits.Fields[op] = append(limits.Fields[op], field)
				}
			}
		} else if !slices.Contains(stored[Operations], key) {
			continue
		}
		if op != api.Delete && len(limits.Fields[op]) == 0 || op.Paged() && limits.PageSize <= 0 {
			continue
		}
		limits.Operations = append(limits.Operations, op)
		if slices.Contains(stored[Guest], key) && slices.Contains(e.options[Guest], key) {
			limits.Guest = append(limits.Guest, op)
		}
	}
	return limits
}
