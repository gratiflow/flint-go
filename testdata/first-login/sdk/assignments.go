package main

import (
	"context"
	"net/http"

	"go.laravel.com/model"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type Assignment struct {
	ID int64
	Station string
	Department string
	Employee string
	Revision int64
}

func (Assignment) TableName() string { return "desk_assignments" }

type AssignmentInput struct {
	Department string
	Employee string
}

// Use the saved record on open, and the typed input on changes and submission.
func assignmentState(in flint.ActionFormInput[Assignment, AssignmentInput]) flint.ActionFormState {
	state := flint.ActionFormState{}
	department := in.Input.Department
	// Conflict review sends the existing draft even though no field just changed.
	if _, present := in.Values["department"]; !present && !in.Submitting && in.Changed == "" {
		department = in.Record.Department
		state.Values = map[string]any{"department": department, "employee": in.Record.Employee}
	} else if !in.Submitting && in.Changed == "department" {
		state.Clear = []string{"employee"}
	}
	choices := []flint.ActionFormChoice{{Value: "alex", Label: "Alex"}}
	if department == "billing" {
		choices = []flint.ActionFormChoice{{Value: "bea", Label: "Bea"}}
	}
	state.Choices = map[string][]flint.ActionFormChoice{"employee": choices}
	return state
}

func assignments(station string) flint.Registration {
	department := fields.Select("department", "Department", []resource.Choice{
		{Value: "support", Label: "Support"}, {Value: "billing", Label: "Billing"},
	}, fields.Filterable())
	form := []flint.Field{
		fields.ForAction(department, fields.Required()),
		fields.DynamicSelect("employee", "Employee", fields.Required()),
	}
	assign := flint.FormAction[Assignment, AssignmentInput]("assign", "Assign employee").
		AuthorizeIndependently(func(_ context.Context, row Assignment) error {
			if row.Station != station {
				return resource.ErrForbidden
			}
			return nil
		}).
		Fields(form...).
		ResolveForm(flint.ActionFormResolver[Assignment, AssignmentInput]{
			Dependencies: []string{"department"}, ChoiceFields: []string{"employee"},
			Resolve: func(_ context.Context, in flint.ActionFormInput[Assignment, AssignmentInput]) (flint.ActionFormState, error) {
				return assignmentState(in), nil
			},
		}).
		Writes("department", "employee").
		Handle(func(_ context.Context, _ Assignment, in AssignmentInput) (map[string]any, error) {
			return map[string]any{"department": in.Department, "employee": in.Employee}, nil
		})
	notify := flint.FormEffectAction[Assignment, AssignmentInput]("notify", "Notify billing").
		AuthorizeIndependently(func(_ context.Context, row Assignment) error {
			if row.Department != "billing" {
				return resource.ErrForbidden
			}
			return nil
		}).
		Fields(form...).
		ResolveForm(flint.ActionFormResolver[Assignment, AssignmentInput]{
			Dependencies: []string{"department"}, ChoiceFields: []string{"employee"},
			Handler: func(r *web.Request) *web.Response {
				in, ok := flint.ActionFormInputFrom[Assignment, AssignmentInput](r)
				if !ok {
					return web.Abort(http.StatusBadRequest)
				}
				return web.JSON(assignmentState(in))
			},
		}).
		Effect(func(_ context.Context, _ Assignment, in AssignmentInput) (flint.ActionEffect, error) {
			return flint.ActionEffect{Notice: "Notified " + in.Department + " employee " + in.Employee}, nil
		})

	return flint.Model(flint.Resource[Assignment]{
		Key: "assignments", Title: "Assignments",
		Fields: []flint.Field{department, fields.Text("employee", "Employee")},
		Concurrency: flint.Concurrency{RevisionColumn: "revision"},
		Scope: func(_ context.Context, query *model.Builder[Assignment]) *model.Builder[Assignment] {
			return query.WhereEq("station", station)
		},
		Authorize: func(ctx context.Context, op resource.Operation, _ *Assignment) error {
			if _, ok := flint.PrincipalFrom(ctx); ok && op == resource.List {
				return nil
			}
			return resource.ErrForbidden
		},
		Actions: []flint.RecordAction[Assignment]{assign, notify},
	})
}
