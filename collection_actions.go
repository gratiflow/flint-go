package flint

import (
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	admincrud "github.com/gratiflow/flint-go/internal/modules/crud"
	"github.com/gratiflow/flint-go/resource"
)

// ErrPlanChanged asks the operator to calculate a new plan. Return it before
// modifying anything if the application's version check fails.
var ErrPlanChanged = laravelmodel.ErrPlanChanged

type (
	// SelectionMode is a server-allowed scope of a collection action.
	SelectionMode = laravelmodel.SelectionMode
	// Selection is a repeatable, request-local set of authorized record references.
	Selection = laravelmodel.Selection
	// SelectionQuery describes the membership rules for a custom list source.
	SelectionQuery = laravelmodel.SelectionQuery
	// SelectionSource lists IDs in stable key order, without page boundaries.
	SelectionSource = laravelmodel.SelectionSource
	// SelectionStorage sets per-request storage limits for a panel.
	SelectionStorage = laravelmodel.SelectionStorage
	// SelectionStorageMode controls whether selection data may leave memory.
	SelectionStorageMode = laravelmodel.SelectionStorageMode
	// CollectionInput holds checked form values, records and attempt metadata.
	CollectionInput = laravelmodel.CollectionInput
	// ActionPlan describes a calculation without side effects.
	ActionPlan = laravelmodel.ActionPlan
	// CollectionAttempt identifies a request for a previously committed effect.
	CollectionAttempt = laravelmodel.CollectionAttempt
	// CollectionActionDescriptor is the public client contract for a list command.
	CollectionActionDescriptor = laravelmodel.CollectionActionInfo
)

const (
	// SelectedRows requires the operator's explicit, nonempty selection.
	SelectedRows = laravelmodel.SelectedRows
	// FilteredRows includes all pages of the active filtered list.
	FilteredRows = laravelmodel.FilteredRows
	// AllAccessibleRows omits user filters and defaults but preserves access and trash restrictions.
	AllAccessibleRows = laravelmodel.AllAccessibleRows
	// MemoryOnly never writes selection data to a file.
	MemoryOnly = laravelmodel.MemoryOnly
	// MemoryThenTempFile permits bounded temporary storage above the memory threshold.
	MemoryThenTempFile = laravelmodel.MemoryThenTempFile
)

// ResourceSelection declares that the standard resource rules fully describe
// membership, including mandatory scope for AllAccessibleRows.
func ResourceSelection() SelectionSource { return laravelmodel.SelectResourceRows }

// DescribeCollectionAction supplies an authorized command for a custom panel
// page. Pass the validated list query used by the page. A nil result hides it.
func DescribeCollectionAction(
	r *web.Request, resourceKey, actionKey string, query resource.Query,
) (*CollectionActionDescriptor, error) {
	ops, err := verifiedPageOperations(r)
	if err != nil {
		return nil, err
	}
	return admincrud.DescribeCollectionAction(r, ops.resources[resourceKey], actionKey, query)
}
