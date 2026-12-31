package laravelmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/resource"
)

// repeaterChild holds only the subset of model metadata and form/relation
// helpers required by Repeater child rows, avoiding instantiating full
// store[R], pagination[R], and manager[T, R] method sets for child types.
type repeaterChild[R any] struct {
	descriptor         resource.Descriptor
	fields             []binding
	aggregates         []aggregateSpec
	listText           []listFormatter[R]
	initialValues      map[string]any
	key                binding
	revision           binding
	connection         *db.DB
	relations          []relationBinding[R]
	morphs             []morphBinding[R]
	declaredRelations  []Relation[R]
	projectedRelations []string
	reactive           *reactivePlan[R]
	parentFields       map[string]binding
}

func compileRepeaterChild[T, R any](
	g RepeaterSpec[T, R], parentConn *db.DB, parentControls map[string]binding,
) (*repeaterChild[R], error) {
	typ := reflect.TypeFor[R]()
	columns, err := mappedColumns(typ)
	if err != nil {
		return nil, err
	}
	key, err := primaryKey(typ, columns, "")
	if err != nil {
		return nil, err
	}
	revision, err := revisionField(typ, resource.Concurrency{RevisionColumn: g.revision}, columns, key)
	if err != nil {
		return nil, err
	}
	fields, aggregates, err := compileFieldsWithAggregates(
		typ,
		withRelationFields(g.fields, g.relations, columns), columns, key, revision,
		func(name string) { model.Query[R]().With(name) },
		compileRating[R],
	)
	if err != nil {
		return nil, err
	}
	if err := validateAggregates[R](aggregates); err != nil {
		return nil, err
	}
	listText, err := compileListFormatters[R](fields)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if code := f.field.Currency; code != "" &&
			(f.field.Kind != resource.Integer || len(code) != 3 || strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "") {
			return nil, fmt.Errorf("field %q requires an integer amount and three-letter currency", f.field.Key)
		}
	}
	descriptor := buildResourceDescriptor(resource.Descriptor{
		Key:       "row",
		Title:     g.label,
		Versioned: revision.typ != nil,
	}, g.fields, fields, nil, nil, nil)

	relations, _, morphs, err := compileSelectors(&descriptor, key.field.Column, g.relations, fields, columns, nil)
	if err != nil {
		return nil, err
	}
	if err := validateTextTools(descriptor.Fields, false); err != nil {
		return nil, err
	}
	if err := checkMorphRevisionCollisions(morphs, revision.field.Column); err != nil {
		return nil, err
	}
	if err := compilePresentation(&descriptor, resource.Presentation{Rules: g.rules}, nil); err != nil {
		return nil, err
	}
	if err := validateFormFeatures(descriptor, fields); err != nil {
		return nil, err
	}
	initial, err := compileInitialValues(fields, nil)
	if err != nil {
		return nil, err
	}
	host := &reactiveHost[R]{
		fields:    fields,
		key:       key,
		revision:  revision,
		relations: relations,
	}
	plan, err := compileReactivePlan(host, descriptor, parentConn, g.reactions, nil, parentControls, nil, 0)
	if err != nil {
		return nil, err
	}
	return &repeaterChild[R]{
		descriptor:         descriptor,
		fields:             fields,
		aggregates:         aggregates,
		listText:           listText,
		initialValues:      initial,
		key:                key,
		revision:           revision,
		connection:         parentConn,
		relations:          host.relations,
		morphs:             morphs,
		declaredRelations:  g.relations,
		projectedRelations: projectedRelationNames(fields),
		reactive:           plan,
		parentFields:       parentControls,
	}, nil
}

func validateRepeaterForeignKey[T, R any](
	parent *store[T], child *repeaterChild[R], assocName string, assocField reflect.StructField,
) (fk binding, err error) {
	defer func() {
		if v := recover(); v != nil {
			fk, err = binding{}, fmt.Errorf("invalid Laravel collection: %v", v)
		}
	}()
	kind, options, _ := strings.Cut(assocField.Tag.Get("model"), ",")
	if kind != hasManyKind {
		return binding{}, errors.New("expected a directly mapped has_many collection")
	}
	column := db.ColumnName(reflect.TypeFor[T]().Name()) + "_id"
	for option := range strings.SplitSeq(options, ",") {
		k, val, _ := strings.Cut(option, "=")
		switch k {
		case foreignKeyOption:
			column = val
		case localKeyOption:
			if val != parent.key.field.Column {
				return binding{}, errors.New("writes require a parent primary key")
			}
		}
	}
	columns, err := mappedColumns(reflect.TypeFor[R]())
	if err != nil {
		return binding{}, err
	}
	fk, ok := columns[column]
	if !ok {
		return binding{}, fmt.Errorf("missing foreign key %q on %s", column, reflect.TypeFor[R]())
	}
	if len(fk.index) != 1 || fk.scalarType().Kind() != parent.key.typ.Kind() ||
		column == child.key.field.Column || column == child.revision.field.Column {
		return binding{}, fmt.Errorf("invalid foreign key %q for %s", column, reflect.TypeFor[R]())
	}
	var create, edit bool
	for i := range child.fields {
		f := &child.fields[i]
		if f.field.Column == column {
			return binding{}, errors.New("the parent key is managed by the repeater")
		}
		create = create || f.field.Create
		edit = edit || f.field.Update
	}
	for _, morph := range child.morphs {
		create = create || morph.field.Create
		edit = edit || morph.field.Update
	}
	if !create || !edit {
		return binding{}, errors.New("target lacks writable child fields")
	}
	model.Related[R](new(T), assocName)
	return fk, nil
}

func (c *repeaterChild[R]) ModelType() reflect.Type { return reflect.TypeFor[R]() }

func (c *repeaterChild[R]) Definition() resource.Descriptor { return cloneDescriptor(c.descriptor) }

func (c *repeaterChild[R]) createValuesFor(fp resolvedFieldPolicy) map[string]any {
	return createValuesForFields(c.fields, c.initialValues, nil, fp)
}

func (c *repeaterChild[R]) id(row reflect.Value) (string, error) {
	return recordID(c.key, c.descriptor.Key, row)
}

func (c *repeaterChild[R]) version(row R) (int64, bool) {
	if !c.descriptor.Versioned {
		return 0, false
	}
	return reflect.ValueOf(row).FieldByIndex(c.revision.index).Int(), true
}

func (c *repeaterChild[R]) conn(ctx context.Context) *db.DB {
	if c.connection != nil {
		return c.connection.Within(ctx)
	}
	return db.From(ctx)
}

func (c *repeaterChild[R]) withRelations(ctx context.Context, query *model.Builder[R]) (*model.Builder[R], error) {
	for _, name := range c.projectedRelations {
		query = query.With(name)
	}
	for _, agg := range c.aggregates {
		query = applyAggregate(query, agg)
	}
	if len(c.relations) == 0 {
		return query, nil
	}
	relCtx := c.conn(ctx).Context(ctx)
	var err error
	for _, related := range c.relations {
		query, err = related.load(relCtx, query)
		if err != nil {
			return nil, err
		}
	}
	return query, nil
}

func (c *repeaterChild[R]) resolveMorphLabels(
	ctx context.Context, rows []R, fp resolvedFieldPolicy,
) (map[string]map[string]string, error) {
	if len(c.morphs) == 0 || len(rows) == 0 {
		return map[string]map[string]string{}, nil
	}
	return resolveMorphLabelsFor(ctx, c.conn(ctx), c.morphs, rows, fp)
}

func (c *repeaterChild[R]) visibleValues(row reflect.Value) map[string]any {
	values := visibleScalarValues(c.fields, row, resolvedFieldPolicy{})
	for _, morph := range c.morphs {
		values[morph.field.Key] = morph.currentComposite(row)
	}
	return values
}

func (c *repeaterChild[R]) formatDisplayValuesFor(
	row R, values map[string]any, fp resolvedFieldPolicy,
	morphLabels map[string]map[string]string, include func(*resource.Field) bool,
) {
	formatDisplayValues(
		displayValueBindings[R]{fields: c.fields, relations: c.relations, morphs: c.morphs, listText: c.listText},
		row, values, fp, morphLabels, include,
	)
}

func (c *repeaterChild[R]) previewInputFor(
	values map[string]json.RawMessage, op resource.Operation, allowed []string, fp resolvedFieldPolicy,
) (db.Values, error) {
	return decodePreviewInput(c.fields, nil, values, op, allowed, fp)
}

func (c *repeaterChild[R]) assign(row reflect.Value, values db.Values, operation resource.Operation, detachEmbedded bool) {
	applyBindings(c.fields, row, values, operation, detachEmbedded)
	if len(c.morphs) > 0 {
		extra := make([]binding, 0, len(c.morphs)*2)
		for _, m := range c.morphs {
			extra = append(extra, m.typeCol, m.idCol)
		}
		applyBindings(extra, row, values, operation, detachEmbedded)
	}
}

func (c *repeaterChild[R]) dropUnchanged(row R, values map[string]any) {
	var morphCols []binding
	if len(c.morphs) > 0 {
		morphCols = make([]binding, 0, len(c.morphs)*2)
		for _, m := range c.morphs {
			morphCols = append(morphCols, m.typeCol, m.idCol)
		}
	}
	dropUnchangedBindings(c.fields, morphCols, reflect.ValueOf(row), values)
}

func (c *repeaterChild[R]) checkDriverChoices(ctx context.Context, row R, deps []string, saving bool) error {
	return checkDriverChoicesFor(ctx, c.relations, c.key, c.descriptor.Key, row, deps, saving)
}

func (c *repeaterChild[R]) reactiveDeps() []string {
	if c.reactive == nil {
		return nil
	}
	return slices.Clone(c.reactive.deps)
}

func (c *repeaterChild[R]) reactiveParentDeps() []string {
	if c.reactive == nil {
		return nil
	}
	return slices.Clone(c.reactive.parentDeps)
}

func (c *repeaterChild[R]) reactiveFields() []resource.ReactiveField {
	if c.reactive == nil {
		return nil
	}
	fields := make([]resource.ReactiveField, 0, len(c.reactive.steps))
	for _, step := range c.reactive.steps {
		fields = append(fields, resource.ReactiveField{
			Key: step.key, Computed: step.compute != nil, Searchable: step.field.field.ChoiceSearchColumn != "",
		})
	}
	return fields
}

func (c *repeaterChild[R]) ruleValues(row R) map[string]any {
	model := reflect.ValueOf(row)
	values := ruleValuesFor(c.fields, model)
	for _, morph := range c.morphs {
		values[morph.field.Key] = morph.currentComposite(model)
	}
	return values
}

func (c *repeaterChild[R]) react(
	ctx context.Context, draft Draft[R], changes map[string]any, expected map[string]json.RawMessage, search *resource.FormSearch,
) (R, resource.FormPreview, error) {
	return evaluateReactivePlan(
		ctx, c.reactive, c.descriptor, c.ruleValues,
		reactiveEvalInput[R]{draft: draft, changes: changes, expected: expected, search: search},
	)
}

func (c *repeaterChild[R]) formChoicesFor(
	ctx context.Context, op resource.Operation, row reflect.Value, record resource.Record,
) (resource.Record, error) {
	fp := resolvedFieldPolicy{}
	record = staticChoicesForFields(c.fields, op, record, fp)
	if len(c.relations) == 0 && len(c.morphs) == 0 {
		return record, nil
	}
	conn := c.conn(ctx)
	for _, relation := range c.relations {
		if !fp.canWrite(relation.field.field, op) {
			continue
		}
		if err := applyRelationChoice(ctx, nil, conn, relation, op, row, nil, &record); err != nil {
			return resource.Record{}, err
		}
	}
	for _, morph := range c.morphs {
		if !fp.canWrite(morph.field, op) {
			continue
		}
		if err := applyMorphFormChoices(ctx, conn, morph, op, row, &record); err != nil {
			return resource.Record{}, err
		}
	}
	return record, nil
}

func (c *repeaterChild[R]) checkFormRules(op resource.Operation, row R, changes map[string]any) error {
	if !hasPresentationRules(c.descriptor.Presentation) {
		return nil
	}
	return checkFieldRulesWithValues(c.descriptor.Presentation, op, reflect.ValueOf(row), c.ruleValues(row), changes, c.fields)
}

func (c *repeaterChild[R]) validateRelations(ctx context.Context, changes map[string]any) error {
	return validateRelationValues(ctx, c.relations, c.morphs, "", changes)
}

func (c *repeaterChild[R]) developerFields(all map[string]Compiled) []DeveloperField {
	typ := c.ModelType()
	fields := make([]DeveloperField, 0, len(c.fields))
	for _, b := range c.fields {
		if !b.field.Read {
			continue
		}
		f := developerField(b)
		if b.relation {
			for _, rel := range c.relations {
				if rel.field.field.Key == f.Key {
					f.Target = developerTarget(all, rel.target)
					f.RelationKind = belongsToKind
				}
			}
		}
		if b.projection != nil {
			f.Target, f.RelationKind = developerProjectionType(typ, all, b.projection)
		}
		if p := c.descriptor.Presentation; p != nil {
			rule := p.Rules[f.Key]
			f.ConditionalVisibility = rule.VisibleWhen != nil
			f.ConditionalEdit = rule.EditableWhen != nil
			f.ConditionalRequired = rule.RequiredWhen != nil
		}
		if c.reactive != nil {
			for _, step := range c.reactive.steps {
				if step.key == f.Key {
					f.Computed, f.DynamicChoices = step.compute != nil, step.choices != nil
					break
				}
			}
		}
		fields = append(fields, f)
	}
	return fields
}

func (c *repeaterChild[R]) fieldMappings() []FieldMapping {
	t := c.ModelType()
	var computed map[string]bool
	if c.reactive != nil {
		computed = make(map[string]bool, len(c.reactive.steps))
		for _, step := range c.reactive.steps {
			if step.compute != nil {
				computed[step.key] = step.persist
			}
		}
	}
	relTargets := make(map[string]reflect.Type, len(c.relations))
	for _, rel := range c.relations {
		if rel.target != nil {
			relTargets[rel.field.field.Key] = rel.target
		}
	}
	fields := make([]FieldMapping, 0, len(c.fields))
	for _, b := range c.fields {
		fields = append(fields, describeBindingFor(t, b, nil, computed, relTargets))
	}
	for _, rel := range c.declaredRelations {
		if rel.virtual == nil && rel.many == nil {
			continue
		}
		association, ok := t.FieldByNameFunc(func(name string) bool { return db.ColumnName(name) == rel.name })
		if !ok {
			continue
		}
		item := mappedField(t, association.Index, rel.field.Key, rel.field.Kind, "", sourceRelated)
		item.Relation, _, _ = strings.Cut(association.Tag.Get("model"), ",")
		target := association.Type
		for target.Kind() == reflect.Pointer || target.Kind() == reflect.Slice {
			target = target.Elem()
		}
		item.Target = target.String()
		fields = append(fields, item)
	}
	for _, extra := range []struct {
		value binding
		role  string
	}{
		{c.key, "identity"}, {c.revision, revisionName},
	} {
		column := extra.value.field.Column
		if column != "" && !slices.ContainsFunc(fields, func(f FieldMapping) bool {
			return f.Model == t.String() && f.Column == column && f.Source != sourceRelated
		}) {
			fields = append(fields, mappedField(t, extra.value.index, "", "", column, extra.role))
		}
	}
	names := projectedRelationNames(c.fields)
	for _, rel := range c.declaredRelations {
		if !slices.Contains(names, rel.name) {
			names = append(names, rel.name)
		}
	}
	return appendRelationKeysFor(t, fields, names)
}
