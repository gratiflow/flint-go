package laravelmodel

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/gratiflow/flint-go/resource"
)

const (
	phasePlan  = "plan"
	phaseApply = "apply"
)

var (
	// ErrPlanChanged identifies a stale selection or application plan.
	ErrPlanChanged       = errors.New("flint: collection plan changed")
	errResourceSelection = errors.New("flint: use resource selection")
)

// SelectResourceRows explicitly opts a custom list into the default membership rules.
func SelectResourceRows(context.Context, SelectionQuery, func([]string) error) error {
	return errResourceSelection
}

// ActionPlan is a calculation with no side effects. An applicable plan needs
// an opaque nonempty version covering the application's business dependencies.
type ActionPlan struct {
	Summary  string
	Version  string
	CanApply bool
}

// CollectionAttempt identifies a delivery independently of current list membership.
// Before returning a receipt, check its Fingerprint and current access to the result.
type CollectionAttempt struct {
	RequestID   string
	Fingerprint string
	PlanVersion string
}

// CollectionInput belongs to one callback. A selection must not escape its request.
type CollectionInput struct {
	CollectionAttempt
	Values    map[string]any
	Selection *Selection
}

// CollectionCommand is the distinct wire contract for Plan and Apply.
type CollectionCommand struct {
	Phase        string                     `json:"phase"`
	Values       map[string]json.RawMessage `json:"values"`
	Selection    *CommandSelection          `json:"selection,omitzero"`
	Confirmation string                     `json:"confirmation,omitzero"`
	RequestID    string                     `json:"requestId,omitzero"`
	Confirmed    bool                       `json:"confirmed,omitzero"`
}

type CommandSelection struct {
	Mode    SelectionMode           `json:"mode"`
	Context string                  `json:"context"`
	Records []resource.RevisionedID `json:"records,omitzero"`
}

type PlanReply struct {
	OK           bool   `json:"ok"`
	Summary      string `json:"summary"`
	CanApply     bool   `json:"canApply"`
	Confirmation string `json:"confirmation,omitempty"`
	RequestID    string `json:"requestId,omitempty"`
}

type CommandResult struct {
	Plan     *PlanReply
	Effect   resource.ActionEffect
	Replayed bool
}

// CollectionCommands is separate from the legacy Run surface to avoid a
// downgrade to an unconfirmed action by an older client.
type CollectionCommands interface {
	ConfigureSelectionStorage(cfg SelectionStorage)
	UsesCollectionCommand(key string) bool
	BindCollectionAction(ctx context.Context, base string, info *CollectionActionInfo, q resource.Query) error
	DispatchCollection(ctx context.Context, base, key string, cmd CollectionCommand) (CommandResult, error)
}

func (s *store[T]) ConfigureSelectionStorage(cfg SelectionStorage) { s.selectionStorage = cfg }

func (s *store[T]) collectionCommand(key string) *boundCollectionAction {
	for i := range s.collectionActions {
		a := &s.collectionActions[i]
		if a.spec.Key == key && a.spec.Apply != nil {
			return a
		}
	}
	return nil
}

func (s *store[T]) UsesCollectionCommand(key string) bool { return s.collectionCommand(key) != nil }

func (c CollectionCommand) validate(a CollectionAction) error {
	if (c.Selection == nil) != (len(a.Selection) == 0) {
		return resource.ErrInvalidQuery
	}
	if sel := c.Selection; sel != nil {
		if !slices.Contains(a.Selection, sel.Mode) || sel.Context == "" || (sel.Mode != SelectedRows && sel.Records != nil) {
			return resource.ErrInvalidQuery
		}
		if sel.Mode == SelectedRows && len(sel.Records) == 0 {
			return &resource.ValidationError{Fields: map[string]string{formErrorKey: "Select at least one record."}}
		}
	}
	for k := range c.Values {
		if !slices.ContainsFunc(a.Fields, func(f resource.Field) bool { return f.Key == k }) {
			return resource.ErrInvalidQuery
		}
	}
	switch c.Phase {
	case phasePlan:
		if a.Plan == nil || c.Confirmed || c.RequestID != "" || c.Confirmation != "" {
			return resource.ErrInvalidQuery
		}
	case phaseApply:
		return c.validateApply(a)
	default:
		return resource.ErrInvalidQuery
	}
	return nil
}

func (c CollectionCommand) validateApply(a CollectionAction) error {
	if len(c.RequestID) != 32 {
		return resource.ErrInvalidQuery
	}
	if _, err := hex.DecodeString(c.RequestID); err != nil || strings.ToLower(c.RequestID) != c.RequestID {
		return resource.ErrInvalidQuery
	}
	if (a.Plan != nil) != (c.Confirmation != "") {
		return resource.ErrInvalidQuery
	}
	if a.Confirm && a.Plan == nil && !c.Confirmed {
		return &resource.ValidationError{Fields: map[string]string{formErrorKey: "Confirmation is required."}}
	}
	return nil
}
