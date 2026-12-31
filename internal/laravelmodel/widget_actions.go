package laravelmodel

import (
	"fmt"
	"slices"

	"github.com/gratiflow/flint-go/resource"
)

func (s *store[T]) widgetActions(cfg WidgetConfig) error {
	inherited := s.collectionActions
	s.collectionActions = nil
	if cfg.Command != "" {
		for _, a := range inherited {
			if a.spec.Key == cfg.Command && len(a.spec.Selection) == 0 {
				s.collectionActions = []boundCollectionAction{a}
				return nil
			}
		}
		return fmt.Errorf("unknown command without selection %q", cfg.Command)
	}
	if cfg.Rows != nil {
		if err := s.widgetRows(cfg.Rows, cfg.Bulk); err != nil {
			return err
		}
	} else {
		s.recordActions = slices.Clone(s.recordActions)
	}
	for i := range s.recordActions {
		a := &s.recordActions[i]
		if a.info.Form != nil && len(a.info.Form.ChoiceSearch) > 0 {
			form := *a.info.Form
			form.AuthorizeTargets = true
			a.info.Form = &form
		}
	}
	if cfg.Bulk == nil {
		for _, a := range inherited {
			if len(a.spec.Selection) > 0 {
				s.collectionActions = append(s.collectionActions, a)
			}
		}
	} else if err := s.widgetBulk(cfg.Bulk, inherited); err != nil {
		return err
	}
	s.descriptor.HasCollectionActions = len(s.collectionActions) > 0
	return nil
}

func (s *store[T]) widgetRows(rows []WidgetRow, bulk []WidgetBulk) error {
	registered := s.recordActions
	options := s.options.Actions
	s.recordActions = nil
	s.options.Actions = nil
	s.descriptor.ActionComponents = nil
	s.descriptor.HasActionFormState = false
	for _, row := range rows {
		if row.Local != nil {
			local, ok := row.Local.(RecordAction[T])
			if !ok || row.Key != "" {
				return fmt.Errorf("local action requires model %s", s.ModelType())
			}
			s.options.Actions = append(s.options.Actions, local)
			continue
		}
		index := slices.IndexFunc(registered, func(a boundAction[T]) bool { return a.info.Key == row.Key })
		if index < 0 {
			return fmt.Errorf("unknown row action %q", row.Key)
		}
		s.options.Actions = append(s.options.Actions, options[index])
	}
	if err := s.bindRecordActions(); err != nil {
		return err
	}
	for i, row := range rows {
		if row.Local == nil {
			continue
		}
		// Local commands are scoped to a row. A bulk grant must be registered by the resource.
		s.recordActions[i].info.Bulk = false
		key := s.recordActions[i].info.Key
		if slices.ContainsFunc(registered, func(a boundAction[T]) bool { return a.info.Key == key }) ||
			slices.ContainsFunc(s.options.CollectionActions, func(a CollectionAction) bool { return a.Key == key }) {
			return fmt.Errorf("duplicate local action %q", key)
		}
	}
	// RowActions and BulkActions are independent. Retain the per-record
	// grant needed by an inherited bulk command without exposing a row command.
	s.widget.bulkOnly = make(map[string]bool)
	for _, action := range registered {
		key := action.info.Key
		if !action.info.Bulk || s.recordAction(key) != nil {
			continue
		}
		if bulk != nil && !slices.ContainsFunc(bulk, func(ref WidgetBulk) bool { return ref.Key == key }) {
			continue
		}
		s.widget.bulkOnly[key] = true
		action.info.Primary = false
		s.registerActionForm(&action)
		s.recordActions = append(s.recordActions, action)
	}
	return nil
}

func (s *store[T]) widgetBulk(refs []WidgetBulk, inherited []boundCollectionAction) error {
	s.descriptor.BulkTrash = false
	s.descriptor.BulkRestore = false
	s.descriptor.BulkForceDelete = false
	updates := s.BulkUpdates()
	s.bulkUpdates = nil
	modes := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if (ref.Modes != nil && len(ref.Modes) == 0) || modes[ref.Key] {
			return fmt.Errorf("invalid bulk action %q", ref.Key)
		}
		modes[ref.Key] = true
		idx := slices.IndexFunc(inherited, func(a boundCollectionAction) bool { return a.spec.Key == ref.Key })
		if idx >= 0 {
			if a := s.recordAction(ref.Key); a != nil && a.info.Bulk {
				return fmt.Errorf("ambiguous bulk action %q", ref.Key)
			}
			if err := s.widgetCollection(ref, inherited[idx]); err != nil {
				return err
			}
			continue
		}
		if ref.Modes != nil && !slices.Equal(ref.Modes, []SelectionMode{SelectedRows}) {
			return fmt.Errorf("invalid selection for bulk action %q", ref.Key)
		}
		if a := s.recordAction(ref.Key); a != nil && a.info.Bulk {
			continue
		}
		index := slices.IndexFunc(updates, func(u resource.BulkUpdate) bool { return u.Key == ref.Key })
		if index < 0 {
			return fmt.Errorf("unknown bulk action %q", ref.Key)
		}
		s.bulkUpdates = append(s.bulkUpdates, updates[index])
	}
	for i := range s.recordActions {
		a := &s.recordActions[i]
		a.info.Bulk = a.info.Bulk && modes[a.info.Key]
	}
	return nil
}

func (s *store[T]) widgetCollection(ref WidgetBulk, a boundCollectionAction) error {
	if len(a.spec.Selection) == 0 {
		return fmt.Errorf("action %q has no selection", ref.Key)
	}
	if ref.Modes == nil {
		ref.Modes = a.spec.Selection
	}
	for i, mode := range ref.Modes {
		if !slices.Contains(a.spec.Selection, mode) || slices.Contains(ref.Modes[:i], mode) {
			return fmt.Errorf("invalid selection %q for bulk action %q", mode, ref.Key)
		}
	}
	a.spec.Selection = slices.Clone(ref.Modes)
	a.info.Selection = a.spec.Selection
	s.collectionActions = append(s.collectionActions, a)
	return nil
}
