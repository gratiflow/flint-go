package laravelmodel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/batchconfirm"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

func (s *store[T]) DispatchCollection(ctx context.Context, base, key string, cmd CollectionCommand) (CommandResult, error) {
	ctx = db.ReadFromWriter(ctx)
	a := s.collectionCommand(key)
	if a == nil {
		return CommandResult{}, resource.ErrNotFound
	}
	checkList := func(c context.Context) error { return s.Authorize(c, resource.List) }
	if err := authorizeCollectionActionFor(ctx, checkList, *a); err != nil {
		return CommandResult{}, err
	}
	if err := cmd.validate(a.spec); err != nil {
		return CommandResult{}, err
	}
	values, err := a.input.Decode(cmd.Values)
	if err != nil {
		return CommandResult{}, err
	}
	binding, err := s.collectionBinding(ctx, base, key)
	if err != nil {
		return CommandResult{}, err
	}
	query, err := s.commandQuery(ctx, binding, cmd.Selection)
	if err != nil {
		return CommandResult{}, err
	}
	// Keep field presence as well as decoded values. An absent boolean
	// decodes to false, but changing the submitted form requires a new plan.
	if cmd.Values == nil {
		cmd.Values = map[string]json.RawMessage{}
	}
	inputs, err := commandDigest(binding, values, cmd.Values, cmd.Selection)
	if err != nil {
		return CommandResult{}, err
	}
	proof, err := cmd.verifyPlan(ctx, inputs)
	if err != nil {
		return CommandResult{}, err
	}
	in := CollectionInput{Values: values, CollectionAttempt: CollectionAttempt{RequestID: cmd.RequestID, PlanVersion: proof.Version}}
	if cmd.Phase == phaseApply {
		in.Fingerprint, err = commandDigest(inputs, cmd.Confirmation, cmd.Confirmed)
		if err != nil {
			return CommandResult{}, err
		}
	}
	return s.runCollectionCommand(ctx, a.spec, cmd, query, in, proof)
}

func (s *store[T]) runCollectionCommand(
	ctx context.Context, a CollectionAction, c CollectionCommand, q collectionList, in CollectionInput, proof collectionProof,
) (CommandResult, error) {
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	// Scope, ListScope and SelectionSource must see the same application
	// connection as List. readScope binds the model query to its own pool.
	// Only the command callbacks use the resource writer as their default.
	writer, err := s.writeContext(ctx)
	if err != nil {
		return CommandResult{}, err
	}
	// A prior success may itself have removed records from this filter.
	if c.Phase == phaseApply && a.LookupResult != nil {
		effect, err := a.LookupResult(writer, in.CollectionAttempt)
		if err != nil {
			return CommandResult{}, err
		}
		if effect != nil {
			return commandEffect(*effect, true)
		}
	}
	if c.Confirmation != "" && date.Now(ctx).Unix() >= proof.Expires {
		return CommandResult{}, ErrPlanChanged
	}
	var rows string
	if sel := c.Selection; sel != nil {
		selected, err := s.prepareSelection(ctx, s.selectionStorage, sel.Mode, q, sel.Records)
		if err != nil {
			var validation *resource.ValidationError
			if c.Confirmation != "" && !errors.Is(err, rbac.ErrUnavailable) && errors.As(err, &validation) {
				return CommandResult{}, ErrPlanChanged
			}
			return CommandResult{}, err
		}
		defer selected.close()
		in.Selection = selected
		rows = selected.digest()
	}
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	if c.Phase == phasePlan {
		return calculateCommand(writer, a, in, proof.Inputs, rows)
	}
	if c.Confirmation != "" && (proof.Rows != rows || date.Now(ctx).Unix() >= proof.Expires) {
		return CommandResult{}, ErrPlanChanged
	}
	effect, err := a.Apply(writer, in)
	if err != nil {
		return CommandResult{}, err
	}
	return commandEffect(effect, false)
}

func calculateCommand(ctx context.Context, a CollectionAction, in CollectionInput, inputs, rows string) (CommandResult, error) {
	plan, err := a.Plan(ctx, in)
	if err != nil {
		return CommandResult{}, err
	}
	if strings.TrimSpace(plan.Summary) == "" || plan.CanApply && strings.TrimSpace(plan.Version) == "" {
		return CommandResult{}, errors.New("flint: invalid collection plan")
	}
	reply := &PlanReply{OK: true, Summary: plan.Summary, CanApply: plan.CanApply}
	if plan.CanApply {
		var id [16]byte
		_, _ = rand.Read(id[:])
		reply.RequestID = hex.EncodeToString(id[:])
		reply.Confirmation, err = sealCommand(ctx, collectionProof{
			Inputs: inputs, Rows: rows, Version: plan.Version, Attempt: reply.RequestID,
			Expires: date.Now(ctx).Add(batchconfirm.Lifetime).Unix(),
		})
		if err != nil {
			return CommandResult{}, err
		}
	}
	return CommandResult{Plan: reply}, nil
}

func commandEffect(effect resource.ActionEffect, replayed bool) (CommandResult, error) {
	if err := validateActionEffect(effect, false); err != nil {
		// An invalid effect is an uncertain outcome, never an input rejection.
		return CommandResult{}, errors.New("flint: invalid collection effect")
	}
	return CommandResult{Effect: effect, Replayed: replayed}, nil
}
