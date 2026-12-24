package main

import (
	"context"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
)

func authorizeEditor(ctx context.Context) error {
	p, ok := flint.PrincipalFrom(ctx)
	if !ok || p.Namespace != "flint-admin" {
		return resource.ErrForbidden
	}
	return nil
}
