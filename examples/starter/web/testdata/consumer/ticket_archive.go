package main

import (
	"context"
	"fmt"
	"strconv"

	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
)

func createArchiveReceipts(ctx context.Context) error {
	return schema.Create(ctx, "archive_receipts", func(table *schema.Blueprint) {
		table.String("request_id").Length(32).Primary()
		table.String("fingerprint")
		table.String("notice")
	})
}

// All operators with tickets.archive can archive any visible ticket, including
// a closed one. The fingerprint also binds a receipt to the original operator.
func archiveTickets() flint.CollectionAction {
	return flint.CollectionAction{
		Key: "archive", Label: "Archive tickets", Labels: map[string]string{"ru": "В архив"},
		Permission: "tickets.archive", Idempotent: true, LookupResult: archiveReceipt,
		Selection: []flint.SelectionMode{flint.SelectedRows, flint.FilteredRows, flint.AllAccessibleRows},
		Plan: func(ctx context.Context, in flint.CollectionInput) (flint.ActionPlan, error) {
			summary := fmt.Sprintf("Tickets to archive: %d", in.Selection.Count())
			if flint.ActionLocale(ctx) == "ru" {
				summary = fmt.Sprintf("Обращений для архивации: %d", in.Selection.Count())
			}
			return flint.ActionPlan{CanApply: true, Version: archiveVersion, Summary: summary}, nil
		},
		Apply: applyArchive,
	}
}

func archiveReceipt(ctx context.Context, attempt flint.CollectionAttempt) (*flint.ActionEffect, error) {
	rows, err := db.Table("archive_receipts").WhereEq("request_id", attempt.RequestID).
		Get[struct{ Fingerprint, Notice string }](db.Writer(ctx))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	if rows[0].Fingerprint != attempt.Fingerprint {
		return nil, flint.ErrPlanChanged
	}
	return &flint.ActionEffect{Notice: rows[0].Notice}, nil
}

const archiveVersion = "archive-v1"

func applyArchive(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
	notice := fmt.Sprintf("Archived tickets: %d", in.Selection.Count())
	if flint.ActionLocale(ctx) == "ru" {
		notice = fmt.Sprintf("В архиве: %d", in.Selection.Count())
	}
	err := db.Transaction(ctx, func(tx context.Context) error {
		if in.PlanVersion != archiveVersion {
			return flint.ErrPlanChanged
		}
		// The receipt and all writes commit together. A concurrent duplicate
		// cannot obtain the same primary key and must not enter the loop.
		if err := db.Table("archive_receipts").Insert(tx, db.Values{
			"request_id": in.RequestID, "fingerprint": in.Fingerprint, "notice": notice,
		}); err != nil {
			return err
		}
		return in.Selection.ForEachBatch(tx, 100, func(rows []resource.RevisionedID) error {
			for _, row := range rows {
				revision, err := strconv.ParseInt(row.Revision, 10, 64)
				if err != nil {
					return err
				}
				n, err := db.Table("tickets").WhereEq("id", row.ID).WhereEq("revision", revision).
					Update(tx, db.Values{"queue": "archive", "revision": revision + 1})
				if err != nil {
					return err
				}
				if n != 1 {
					return flint.ErrPlanChanged
				}
			}
			return nil
		})
	})
	if err != nil {
		return flint.ActionEffect{}, err
	}
	return flint.ActionEffect{Notice: notice}, nil
}
