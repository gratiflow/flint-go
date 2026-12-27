package settings

import (
	"context"
	"slices"

	"go.laravel.com/model"
	"go.laravel.com/validation"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

var optionColumns = []struct{ key, en, ru string }{
	{Operations, "Allowed operations", "Разрешённые операции"},
	{Guest, "Guest operations", "Операции для гостей"},
	{List, "List fields", "Поля списка"},
	{Detail, "Detail fields", "Поля карточки"},
	{Create, "Create fields", "Поля создания"},
	{Update, "Update fields", "Поля изменения"},
	{Filters, "Filters", "Фильтры"},
	{Sorts, "Sort fields", "Поля сортировки"},
}

func (m *Manager) fields() []flint.Field {
	labels := func(ru string) fields.Option { return fields.Labels(map[string]string{"ru": ru}) }
	list := []flint.Field{
		fields.Text("publication", "Publication", labels("Публикация")),
		fields.Text("resource", "Resource", labels("Ресурс")),
		fields.Boolean(Disabled, "Disabled", labels("Отключено"), fields.UpdateOnly()),
		fields.Integer(PageSize, "Maximum page size", labels("Лимит строк на странице"), fields.UpdateOnly()),
	}
	names := m.managedNames()
	for _, column := range optionColumns {
		var choices []resource.Choice
		for _, name := range names {
			e := m.entries[name]
			if !slices.Contains(e.editable, column.key) {
				continue
			}
			for _, key := range e.options[column.key] {
				choice := resource.Choice{Value: key, Label: key}
				if !slices.Contains(choices, choice) {
					choices = append(choices, choice)
				}
			}
		}
		if len(choices) != 0 {
			list = append(list, fields.MultiSelect(column.key, column.en, choices,
				labels(column.ru), fields.UpdateOnly(), fields.HideOnIndex()))
		}
	}
	return list
}

func registration[P interface{ TablePrefix() string }](
	m *Manager, authorize func(context.Context, resource.Operation) error,
) flint.Registration {
	ids := m.managedNames()
	for i := range ids {
		ids[i] = recordID(ids[i])
	}
	return flint.Model(flint.Resource[row[P]]{
		Key: "api-publications", Title: "API publications", Titles: map[string]string{"ru": "Публикации API"},
		Concurrency: flint.Revision("revision"), DisableCreate: true, DisableDelete: true, Fields: m.fields(),
		Scope: func(_ context.Context, q *model.Builder[row[P]]) *model.Builder[row[P]] {
			return q.WhereIn("id", ids)
		},
		Authorize: func(ctx context.Context, op resource.Operation, r *row[P]) error {
			if op != resource.List && op != resource.Update {
				return resource.ErrForbidden
			}
			if r != nil && !m.matches(r.ID, r.Publication, r.Resource) {
				return resource.ErrForbidden
			}
			// A direct form or PATCH can arrive without a preceding index request.
			// The operator must still be able to see the publication being edited.
			if err := authorize(ctx, resource.List); err != nil || op == resource.List {
				return err
			}
			return authorize(ctx, resource.Update)
		},
		AuthorizeRecordFields: func(_ context.Context, r row[P]) (resource.FieldPolicy, error) {
			if !m.matches(r.ID, r.Publication, r.Resource) {
				return resource.NoFields(), resource.ErrForbidden
			}
			e := m.entries[r.Publication]
			return resource.NoFields().Read("publication", "resource").Edit(e.editable...), nil
		},
		ValidateUpdateWith: func(ctx context.Context, change flint.UpdateCheck[row[P]]) (validation.Errors, error) {
			r := change.Candidate
			e := m.entries[r.Publication]
			var problems validation.Errors
			message := "Choose a value allowed for this publication."
			if flint.ActionLocale(ctx) == "ru" {
				message = "Выберите разрешённое для этой публикации значение."
			}
			values := r.options()
			for key := range change.Changed {
				if !slices.Contains(e.editable, key) || !e.accepts(key, values[key], r.PageSize) {
					problems.Add(key, message)
				}
			}
			return problems, nil
		},
	})
}

func (m *Manager) matches(id, name, key string) bool {
	e, ok := m.entries[name]
	return ok && len(e.editable) > 0 && e.resource == key && id == recordID(name)
}

func (e entry) accepts(key string, values []string, size int64) bool {
	if key == PageSize {
		return size > 0 && size <= int64(e.pageSize)
	}
	for _, value := range values {
		if !slices.Contains(e.options[key], value) {
			return false
		}
	}
	return true
}
