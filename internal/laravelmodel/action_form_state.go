package laravelmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/featuregate"
	"github.com/gratiflow/flint-go/internal/recordupdate"
	"github.com/gratiflow/flint-go/resource"
)

// ActionFormResolver is a read operation. Supply exactly one callback. A
// ChoiceFields entry requires a complete, authorized set on every call.
type ActionFormResolver[T, I any] struct {
	Dependencies []string
	ChoiceFields []string
	Resolve      func(context.Context, ActionFormInput[T, I]) (ActionFormState, error)
	Handler      web.Handler
}

// ActionFormInput exposes only the declared dependencies and choice fields
// in Input. Values distinguishes omitted keys from null and zero values.
type ActionFormInput[T, I any] struct {
	Record     T
	Input      I
	Values     map[string]any
	Changed    string
	Submitting bool
}

// ActionFormState seeds untouched values on open. Clear explicitly resets
// fields. Omit private choices entirely, even if the draft contains their IDs.
type ActionFormState struct {
	Values  map[string]any                `json:"values,omitempty"`
	Choices map[string][]ActionFormChoice `json:"choices,omitempty"`
	Errors  map[string]string             `json:"errors,omitempty"`
	Clear   []string                      `json:"clear,omitempty"`
}

type ActionFormChoice struct {
	Value    string            `json:"value"`
	Label    string            `json:"label"`
	Labels   map[string]string `json:"labels,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
	Reason   string            `json:"reason,omitempty"`
}

type ActionFormRequest struct {
	ID         string                     `json:"id"`
	Revision   string                     `json:"revision"`
	Changed    string                     `json:"changed,omitempty"`
	Values     map[string]json.RawMessage `json:"values"`
	Request    *web.Request               `json:"-"`
	submitting bool
	typed      map[string]any
}

// ResolveForm connects a single-row form to a read-only callback. Execution
// rechecks the submitted values with the same callback before Handle or Effect.
func (a ActionBuilder[T, I, H]) ResolveForm(resolver ActionFormResolver[T, I]) ActionBuilder[T, I, H] {
	resolver.Dependencies = slices.Clone(resolver.Dependencies)
	resolver.ChoiceFields = slices.Clone(resolver.ChoiceFields)
	a.resolver = &resolver
	return a
}

func (a *boundAction[T]) requiresTargets() bool {
	return a.independent || a.resolve != nil || len(a.sources) > 0
}

func (s *store[T]) resolveActionForm(ctx context.Context, key string, req ActionFormRequest) (ActionFormState, error) {
	var empty ActionFormState
	if !accesscheck.AllowsMutation(ctx) {
		return empty, resource.ErrForbidden
	}
	a := s.recordAction(key)
	if a == nil || a.resolve == nil || !featuregate.Active(ctx, a.feature) {
		return empty, resource.ErrNotFound
	}
	if err := s.Authorize(ctx, resource.List); err != nil {
		return empty, err
	}
	rows, err := s.actionRows(ctx, []resource.RevisionedID{{ID: req.ID, Revision: req.Revision}})
	if err != nil {
		return empty, err
	}
	row, ok := rows[req.ID]
	if !ok {
		return empty, resource.ErrNotFound
	}
	if err := s.authorizeActionTarget(ctx, a, &row); err != nil {
		return empty, err
	}
	current, _ := s.version(row)
	if err := recordupdate.CheckRevision(req.Revision, current, func() (resource.Record, error) {
		return resource.Record{ID: req.ID}, nil
	}); err != nil {
		return empty, err
	}
	if a.available != nil && a.available(ctx, row) != "" {
		return empty, resource.ErrActionUnavailable
	}
	return a.resolve(ctx, row, req)
}

func (a *boundAction[T]) validateSubmittedState(ctx context.Context, row T, req ActionRequest) error {
	if a.resolve == nil {
		return nil
	}
	state, err := a.resolve(ctx, row, ActionFormRequest{Request: req.Request, Values: req.Raw, typed: req.Values, submitting: true})
	if err != nil {
		return err
	}
	if len(state.Errors) > 0 {
		return &resource.ValidationError{Fields: state.Errors}
	}
	return nil
}

type formInputKey struct{}

func ActionFormInputFrom[T, I any](r *web.Request) (ActionFormInput[T, I], bool) {
	if r == nil {
		return ActionFormInput[T, I]{}, false
	}
	input, ok := r.Context().Value(formInputKey{}).(ActionFormInput[T, I])
	return input, ok
}

// The native adapter runs in-process, without exposing the final action's
// body (which may contain secrets or files) or forwarding response headers.
func (r *ActionFormResolver[T, I]) call(
	ctx context.Context, req *web.Request, in ActionFormInput[T, I],
) (ActionFormState, error) {
	if r.Resolve != nil {
		return r.Resolve(ctx, in)
	}
	var empty ActionFormState
	if req == nil {
		return empty, resource.ErrForbidden
	}
	request := req.Clone(context.WithValue(ctx, formInputKey{}, in))
	request.Body, request.GetBody, request.ContentLength = http.NoBody, nil, 0
	request.Form, request.PostForm, request.MultipartForm = nil, nil, nil
	request.Header.Del("Content-Length")
	request.Header.Del("Content-Type")
	native := web.NewRequest(request)
	native.SetRoute(req.Route())
	if req.HasSession() {
		native.SetSession(req.Session())
	}
	res := r.Handler(native)
	if res == nil {
		return empty, errors.New("missing action form response")
	}
	switch res.Status {
	case http.StatusForbidden, http.StatusUnauthorized:
		return empty, resource.ErrForbidden
	case http.StatusNotFound:
		return empty, resource.ErrNotFound
	case http.StatusOK, 0:
	default:
		return empty, fmt.Errorf("unexpected action form response status %d", res.Status)
	}
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if media != "application/json" {
		return empty, errors.New("expected an action form JSON response")
	}
	dec := json.NewDecoder(bytes.NewReader(res.Body))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	var state *ActionFormState
	if dec.Decode(&state) != nil || state == nil || dec.Decode(new(any)) != io.EOF {
		return empty, errors.New("invalid action form JSON response")
	}
	return *state, nil
}
