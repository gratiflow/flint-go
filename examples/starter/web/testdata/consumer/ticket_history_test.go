package main

import (
	"errors"
	"testing"

	"github.com/gratiflow/flint-go/history"
	"github.com/gratiflow/flint-go/resource"
)

func TestConsumerTicketIntake(t *testing.T) {
	source := ticketIntake()
	query := history.Query{Resource: "tickets", Scope: "support", RecordID: "1", Limit: 1}
	first, err := source.List(t.Context(), query)
	if err != nil || len(first.Entries) != 1 || first.Next == "" || first.Entries[0].Actor != "worker/router" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	query.Cursor = first.Next
	last, err := source.List(t.Context(), query)
	if err != nil || len(last.Entries) != 1 || last.Next != "" || last.Entries[0].Actor != "customer/7" {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	query.RecordID = "3"
	if _, err := source.List(t.Context(), query); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("another ticket's cursor = %v", err)
	}
	query.Cursor = ""
	other, err := source.List(t.Context(), query)
	if err != nil || len(other.Entries) != 1 || other.Entries[0].Actor != "customer/19" || other.Next != "" {
		t.Fatalf("other ticket = %+v, %v", other, err)
	}
	query.Limit = 0
	if _, err := source.List(t.Context(), query); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatalf("empty limit = %v", err)
	}
	query.Limit = 20
	query.Scope = "sales"
	if _, err := source.List(t.Context(), query); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("another scope = %v", err)
	}
}
