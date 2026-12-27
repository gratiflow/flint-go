package laravelmodel

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/resource"
)

type reactivePlan[T any] struct {
	manyDeps         map[string][]string
	steps            []formStep[T]
	deps, parentDeps []string
	bindings, parent map[string]binding
}

const parentPrefix = "parent."

func (s *store[T]) compileReactive() error {
	host := &reactiveHost[T]{
		fields:    s.fields,
		key:       s.key,
		revision:  s.revision,
		deletedAt: s.deletedAt,
		relations: s.relations,
	}
	repeaterKeys := make([]string, 0, len(s.options.Repeaters))
	for _, group := range s.options.Repeaters {
		if group != nil {
			repeaterKeys = append(repeaterKeys, group.groupKey())
		}
	}
	plan, err := compileReactivePlan(
		host, s.descriptor, s.options.Connection, s.options.Reactive, repeaterKeys, s.parentFields,
		func(plan *reactivePlan[T], step formStep[T]) (bool, error) {
			if m := s.manyByKey(step.key); m != nil {
				return true, s.bindManyDependency(plan, step, m)
			}
			return false, nil
		},
		len(s.many),
	)
	if err != nil {
		return err
	}
	s.relations = host.relations
	s.reactive = plan
	return nil
}

func compileReactivePlan[T any](
	host *reactiveHost[T],
	descriptor resource.Descriptor,
	conn *db.DB,
	rules []Reaction[T],
	repeaterKeys []string,
	parentFields map[string]binding,
	bindMany func(*reactivePlan[T], formStep[T]) (bool, error),
	manyCount int,
) (*reactivePlan[T], error) {
	plan := &reactivePlan[T]{bindings: make(map[string]binding), parent: parentFields}
	for _, field := range host.fields {
		plan.bindings[field.field.Key] = field
	}
	plan.manyDeps = make(map[string][]string)
	steps := make(map[string]formStep[T])
	for _, rule := range rules {
		if err := bindReactiveRule(host, plan, steps, conn, rule, bindMany); err != nil {
			return nil, err
		}
	}
	for _, f := range host.fields {
		if f.field.Kind == resource.Select && f.choices == nil && steps[f.field.Key].choices == nil {
			return nil, fmt.Errorf("select field %q requires 1–250 choices or DynamicChoices", f.field.Key)
		}
	}
	var out *reactivePlan[T]
	if len(steps) == 0 && manyCount == 0 {
		return out, nil
	}
	if err := plan.order(host.fields, repeaterKeys, steps); err != nil {
		return nil, err
	}
	if err := plan.addVisibilityInputs(descriptor.Presentation); err != nil {
		return nil, err
	}
	return plan, nil
}

func bindReactiveRule[T any](
	host *reactiveHost[T],
	plan *reactivePlan[T],
	steps map[string]formStep[T],
	conn *db.DB,
	rule Reaction[T],
	bindMany func(*reactivePlan[T], formStep[T]) (bool, error),
) error {
	if value := reflect.ValueOf(rule); !value.IsValid() || value.Kind() == reflect.Pointer && value.IsNil() {
		return errors.New("missing reactive form rule")
	}
	step := rule.reaction()
	if conn != nil && step.bindMany == nil {
		return errors.New("resource connection only supports dependent relation rules")
	}
	_, multi := plan.manyDeps[step.key]
	if _, exists := steps[step.key]; exists || multi {
		return fmt.Errorf("multiple reactive definitions for %q", step.key)
	}
	if bindMany != nil {
		handled, err := bindMany(plan, step)
		if err != nil {
			return err
		}
		if handled {
			return nil
		}
	}
	field := plan.bindings[step.key]
	if !reactiveScalar(field) || step.resolve == nil {
		return fmt.Errorf("unsupported reactive field %q", step.key)
	}
	step.field = field
	if err := step.resolve(host, &step); err != nil {
		return fmt.Errorf("reactive field %q: %w", step.key, err)
	}
	steps[step.key] = step
	return nil
}

func (p *reactivePlan[T]) addVisibilityInputs(presentation *resource.Presentation) error {
	// A choice source must see the same active controls as the client.
	// Visibility drivers need a preview even when the source doesn't read them.
	if !hasPresentationRules(presentation) {
		return nil
	}
	for _, step := range p.steps {
		rule := presentation.Rules[step.key]
		for _, condition := range []*resource.When{rule.VisibleWhen, rule.EditableWhen} {
			if condition != nil {
				if err := p.addRuleInputs(condition); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (p *reactivePlan[T]) addRuleInputs(test *resource.When) error {
	return walkCondition(test, make(map[*resource.When]bool), func(name string) error {
		p.deps = addKey(p.deps, name)
		return nil
	})
}

func reactiveScalar(f binding) bool {
	return f.field.Read && len(f.index) == 1 && f.projection == nil && (f.relation || scalarControl(f)) && !f.customInitialDecoder()
}

// Resolve dependencies in declaration order so callbacks with no common
// dependencies also run deterministically.
func (p *reactivePlan[T]) order(fields []binding, repeaterKeys []string, steps map[string]formStep[T]) error {
	done := map[string]bool{}
	active := map[string]bool{}
	var visit func(string) error
	visit = func(key string) error {
		if done[key] {
			return nil
		}
		if active[key] {
			return fmt.Errorf("cyclic reactive dependency at %q", key)
		}
		active[key] = true
		step := steps[key]
		for _, dep := range step.deps {
			if _, found := steps[dep]; found {
				if err := visit(dep); err != nil {
					return err
				}
			}
			if err := p.addDependency(repeaterKeys, dep); err != nil {
				return fmt.Errorf("reactive field %q: %w", key, err)
			}
		}
		if step.choices != nil {
			p.deps = addKey(p.deps, key)
		}
		p.steps = append(p.steps, step)
		active[key], done[key] = false, true
		return nil
	}
	for _, f := range fields {
		if _, ok := steps[f.field.Key]; ok {
			if err := visit(f.field.Key); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *reactivePlan[T]) addDependency(repeaterKeys []string, dep string) error {
	if key, parent := strings.CutPrefix(dep, parentPrefix); parent {
		f, found := p.parent[key]
		if !found || !reactiveScalar(f) {
			return fmt.Errorf("unsupported parent dependency %q", dep)
		}
		p.parentDeps = addKey(p.parentDeps, key)
		return nil
	}
	field, ok := p.bindings[dep]
	if !ok && slices.Contains(repeaterKeys, dep) {
		return nil
	}
	if !ok || !reactiveScalar(field) {
		return fmt.Errorf("unknown or unsupported dependency %q", dep)
	}
	if field.field.Create || field.field.Update {
		p.deps = addKey(p.deps, dep)
	}
	return nil
}

func addKey(keys []string, key string) []string {
	if !slices.Contains(keys, key) {
		return append(keys, key)
	}
	return keys
}

func (s *store[T]) reactiveFields() []resource.ReactiveField {
	if s.reactive == nil {
		return nil
	}
	fields := make([]resource.ReactiveField, 0, len(s.reactive.steps))
	for _, step := range s.reactive.steps {
		fields = append(fields, resource.ReactiveField{
			Key: step.key, Computed: step.compute != nil, Searchable: step.field.field.ChoiceSearchColumn != "",
		})
	}
	for _, m := range s.many {
		f := m.metadata()
		fields = append(fields, resource.ReactiveField{Key: f.Key, Searchable: f.ChoiceSearchColumn != ""})
	}
	return fields
}

func (s *store[T]) reactiveDeps() []string {
	if s.reactive == nil {
		return nil
	}
	return slices.Clone(s.reactive.deps)
}
