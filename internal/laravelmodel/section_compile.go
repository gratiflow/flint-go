package laravelmodel

import (
	"errors"
	"fmt"
	"slices"

	"github.com/gratiflow/flint-go/resource"
)

type editSection struct {
	fields    []binding
	drivers   map[string]binding
	layout    resource.FormSection
	relations map[string][]string
}

func (s *store[T]) HasSections() bool { return len(s.sections) != 0 }

func (s *store[T]) HasSectionChoices() bool {
	for _, section := range s.sections {
		if len(section.relations) != 0 {
			return true
		}
	}
	return false
}

// HasIndependentSections reports whether the client needs the section editor.
func HasIndependentSections(p *resource.Presentation) bool {
	if p == nil || p.EditLayout == nil {
		return false
	}
	for _, tab := range p.EditLayout.Tabs {
		for _, section := range tab.Sections {
			if section.SaveIndependently {
				return true
			}
		}
	}
	return false
}

func (s *store[T]) compileSections() error {
	sections, err := compileEditSections(s.descriptor, s.fields, s.formDependencies(), s.bindSectionRelations)
	if err != nil {
		return err
	}
	s.sections = sections
	return nil
}

func compileEditSections(
	descriptor resource.Descriptor,
	fields []binding,
	deps []string,
	bindRelations func(editSection) error,
) (map[string]editSection, error) {
	var sections map[string]editSection
	p := descriptor.Presentation
	if p == nil {
		return sections, nil
	}
	seen := make(map[string]bool)
	for _, layout := range []*resource.FormLayout{{Tabs: p.Tabs}, p.CreateLayout, p.ViewLayout, p.EditLayout} {
		if layout == nil {
			continue
		}
		for _, tab := range layout.Tabs {
			for _, section := range tab.Sections {
				group, ok, err := buildEditSection(descriptor, fields, deps, section, layout == p.EditLayout, seen, bindRelations)
				if err != nil {
					return nil, err
				}
				if ok {
					if sections == nil {
						sections = make(map[string]editSection)
					}
					sections[section.Key] = group
				}
			}
		}
	}
	return sections, nil
}

func buildEditSection(
	descriptor resource.Descriptor,
	fields []binding,
	deps []string,
	section resource.FormSection,
	edit bool,
	seen map[string]bool,
	bindRelations func(editSection) error,
) (editSection, bool, error) {
	if section.Inline && !section.SaveIndependently {
		return editSection{}, false, errors.New("inline editing requires independent section saves")
	}
	if section.Key == "" && !section.SaveIndependently {
		return editSection{}, false, nil
	}
	if !publicKey.MatchString(section.Key) || seen[section.Key] {
		return editSection{}, false, fmt.Errorf("form section %q requires a unique public key", section.Key)
	}
	seen[section.Key] = true
	if !section.SaveIndependently {
		return editSection{}, false, nil
	}
	if !edit || !descriptor.Versioned && !descriptor.Snapshot {
		return editSection{}, false, fmt.Errorf(
			"independent section %q requires EditLayout and a revision column or snapshot", section.Key,
		)
	}
	byKey := make(map[string]binding, len(fields))
	for _, b := range fields {
		byKey[b.field.Key] = b
	}
	group := editSection{drivers: make(map[string]binding), layout: section}
	for _, key := range section.Fields {
		f := byKey[key]
		if f.relation && f.field.Update && reactiveScalar(f) && f.field.Tree == nil && f.field.Component == "" &&
			f.field.Rating == nil && f.field.ChoiceSearchColumn != "" {
			if group.relations == nil {
				group.relations = make(map[string][]string)
			}
			group.relations[key] = []string{}
		} else if !sectionScalar(f) || slices.Contains(deps, key) {
			return editSection{}, false, fmt.Errorf(
				"section %q requires an independent, readable, editable scalar field: %q", section.Key, key,
			)
		}
		group.fields = append(group.fields, f)
		if err := group.addDrivers(descriptor.Presentation.Rules[key], byKey); err != nil {
			return editSection{}, false, fmt.Errorf("section %q field %q: %w", section.Key, key, err)
		}
	}
	if err := bindRelations(group); err != nil {
		return editSection{}, false, fmt.Errorf("section %q: %w", section.Key, err)
	}
	return group, true, nil
}

func sectionScalar(f binding) bool {
	// A text editor changes the presentation only. Check the underlying
	// scalar on a copy so all wire, decoder and disclosure checks still apply.
	if f.field.Kind == resource.Text {
		f.field.Component = ""
	}
	if f.field.Kind == resource.Textarea {
		return f.field.Update && f.readablePrimitive() && !f.customInitialDecoder()
	}
	return f.field.Update && scalarControl(f) && f.readablePrimitive() && !f.customInitialDecoder() &&
		(f.field.Kind != resource.Select || f.choices != nil)
}

func (g editSection) addDrivers(rule resource.FieldRules, byKey map[string]binding) error {
	for _, cond := range []*resource.When{rule.VisibleWhen, rule.EditableWhen, rule.RequiredWhen} {
		if cond == nil {
			continue
		}
		err := walkCondition(cond, make(map[*resource.When]bool), func(name string) error {
			if !sectionScalar(byKey[name]) {
				return errors.New("conditional driver must be an editable scalar")
			}
			g.drivers[name] = byKey[name]
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
