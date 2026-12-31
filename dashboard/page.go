package dashboard

import (
	"maps"
	"slices"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// RowAction names a shared action or wraps a typed local action declared by the host.
type RowAction = panelweb.WidgetRow

// BulkAction limits an inherited command and optionally its selection modes.
type BulkAction = panelweb.WidgetBulk

// ListTool identifies an optional control on a resource list.
type ListTool string

const (
	SearchTool  ListTool = "search"
	FiltersTool ListTool = "filters"
	ViewsTool   ListTool = "views"
	ColumnsTool ListTool = "columns"
	ImportTool  ListTool = "import"
	ExportTool  ListTool = "export"
	CreateTool  ListTool = "create"
	BatchTool   ListTool = "batch"
	EditTool    ListTool = "edit"
)

// ResourceListSpec configures one instance of a resource. All options are local.
type ResourceListSpec struct {
	declaration
	block panelweb.PageBlock
}

// ResourceList declares an independent instance of an existing resource.
func ResourceList(key, title string) ResourceListSpec {
	return ResourceListSpec{declaration: declare(key, title, panelweb.ResourceListWidget, 12)}
}

// From binds the list to a registered resource. It also completes an unfiltered list.
func (s ResourceListSpec) From(resourceKey string) Widget {
	s.block.List.Resource = resourceKey
	s.block.Invalid = s.block.Invalid || s.invalid || resourceKey == ""
	return panelweb.WithPageBlock(s.widget, s.block)
}

// RequiredFilters sets server-side membership conditions, including for whole-list commands.
func (s ResourceListSpec) RequiredFilters(args ...crud.Argument) ResourceListSpec {
	s.block.List.Required = slices.Concat(s.block.List.Required, args)
	return s
}

// InitialFilters starts the list with editable filters. Clearing them keeps RequiredFilters.
func (s ResourceListSpec) InitialFilters(args ...crud.Argument) ResourceListSpec {
	s.block.List.Initial = slices.Concat(s.block.List.Initial, args)
	return s
}

// RowActions selects the named row actions in display order. Built-in controls remain separate.
func (s ResourceListSpec) RowActions(actions ...RowAction) ResourceListSpec {
	s.block.List.Rows = panelweb.Rows(actions)
	return s
}

// BulkActions restricts inherited commands to the given keys and selection modes.
// An empty list is invalid. Use WithoutBulkActions to remove all of them.
func (s ResourceListSpec) BulkActions(actions ...BulkAction) ResourceListSpec {
	s.invalid = s.invalid || len(actions) == 0
	s.block.List.Bulk = panelweb.Bulk(actions)
	return s
}

// WithoutBulkActions removes all inherited bulk commands from this list.
func (s ResourceListSpec) WithoutBulkActions() ResourceListSpec {
	s.block.List.Bulk = panelweb.Bulk(nil)
	return s
}

// HeaderActions places selection-free commands in this list's header.
func (s ResourceListSpec) HeaderActions(commands ...Widget) ResourceListSpec {
	s.block.HeaderActions = slices.Concat(s.block.HeaderActions, commands)
	return s
}

// WithoutTools removes controls from this instance. Resource policies still govern access elsewhere.
func (s ResourceListSpec) WithoutTools(tools ...ListTool) ResourceListSpec {
	disabled := slices.Clone(s.block.DisabledTools)
	for _, tool := range tools {
		switch tool {
		case ViewsTool, ColumnsTool:
		case SearchTool:
			s.block.List.NoSearch = true
		case FiltersTool:
			s.block.List.NoFilters = true
		case EditTool:
			s.block.List.NoEdit = true
		case ImportTool:
			s.block.List.NoImport = true
		case ExportTool:
			s.block.List.NoExport = true
		case BatchTool:
			s.block.List.NoBatch = true
		case CreateTool:
			s.block.List.NoCreate = true
		default:
			s.invalid = true
		}
		if !slices.Contains(disabled, string(tool)) {
			disabled = append(disabled, string(tool))
		}
	}
	s.block.DisabledTools = disabled
	return s
}

// GroupSpec arranges page widgets in a responsive group.
type GroupSpec struct {
	declaration
	columns int
}

// Group starts a stack. Use Columns to arrange children side by side.
func Group(key, title string) GroupSpec {
	return GroupSpec{declaration: declare(key, title, panelweb.GroupWidget, 12), columns: 1}
}

// Columns sets the number of columns in a group, from one to twelve.
func (s GroupSpec) Columns(n int) GroupSpec {
	s.columns = n
	return s
}

// Items completes a group. Children inherit the group policy.
func (s GroupSpec) Items(children ...Widget) Widget {
	return panelweb.WithPageBlock(s.widget, panelweb.PageBlock{Items: children, Columns: s.columns, Invalid: s.invalid})
}

// ResourceCommand places an existing collection command without a selection.
// The placement key is unique on this page even if the command is used twice.
func ResourceCommand(key, resourceKey, actionKey string) Widget {
	s := declare(key, actionKey, panelweb.CommandWidget, 12)
	var block panelweb.PageBlock
	block.List.Command = actionKey
	block.List.Resource = resourceKey
	block.Invalid = resourceKey == "" || strings.TrimSpace(actionKey) == ""
	return panelweb.WithPageBlock(s.widget, block)
}

// Text displays a plain text value in a standard widget on the page.
func Text(key, title, value string) Widget {
	return Metric(key, title).Value(func(*web.Request) (string, error) { return value, nil })
}

// Span sets the width in the twelve-column layout.
func (s GroupSpec) Span(n int) GroupSpec {
	s.widget.Span = n
	return s
}

// Titles adds localized titles.
func (s GroupSpec) Titles(titles map[string]string) GroupSpec {
	s.widget.Titles = maps.Clone(titles)
	return s
}

// Tooltip sets plain text help.
func (s GroupSpec) Tooltip(text string) GroupSpec {
	s.widget.Tooltip = text
	return s
}

// Permission requires a registered permission.
func (s GroupSpec) Permission(key string) GroupSpec {
	s.permission(key)
	return s
}

// Feature requires an enabled feature.
func (s GroupSpec) Feature(key string) GroupSpec {
	s.feature(key)
	return s
}

// Authorize checks access before loading any data.
func (s GroupSpec) Authorize(check func(*web.Request) error) GroupSpec {
	s.authorize(check)
	return s
}

// Span sets the width in the twelve-column layout.
func (s ResourceListSpec) Span(n int) ResourceListSpec {
	s.widget.Span = n
	return s
}

// Titles adds localized titles.
func (s ResourceListSpec) Titles(titles map[string]string) ResourceListSpec {
	s.widget.Titles = maps.Clone(titles)
	return s
}

// Tooltip sets plain text help.
func (s ResourceListSpec) Tooltip(text string) ResourceListSpec {
	s.widget.Tooltip = text
	return s
}

// Permission requires a registered permission.
func (s ResourceListSpec) Permission(key string) ResourceListSpec {
	s.permission(key)
	return s
}

// Feature requires an enabled feature.
func (s ResourceListSpec) Feature(key string) ResourceListSpec {
	s.feature(key)
	return s
}

// Authorize checks access before loading any data.
func (s ResourceListSpec) Authorize(check func(*web.Request) error) ResourceListSpec {
	s.authorize(check)
	return s
}
