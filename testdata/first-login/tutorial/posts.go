package main

import (
	"context"

	"app/models"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func posts(actions ...flint.RecordAction[models.Post]) flint.Registration {
	return flint.Model(flint.Resource[models.Post]{
		Key: "posts", Title: "Posts",
		Fields: []flint.Field{
			fields.Text("title", "Title", fields.Editable(), fields.Required(), fields.Sortable()),
			fields.Boolean("published", "Published", fields.Filterable()),
		},
		Presentation: resource.Presentation{
			Grid: &resource.GridPresentation{SummaryFields: []string{"title", "published"}},
		},
		Concurrency: flint.Concurrency{RevisionColumn: "revision"},
		SoftDelete:  true,
		Scope:       crud.AllRows[models.Post],
		Authorize:   managePosts,
		Actions:     actions,
	})
}

func managePosts(ctx context.Context, op resource.Operation, post *models.Post) error {
	if err := authorizeEditor(ctx); err != nil {
		return err
	}
	switch op {
	case resource.List, resource.Create, resource.Update, resource.Restore:
		return nil
	case resource.Delete:
		if post != nil && !post.Published {
			return nil
		}
	}
	return resource.ErrForbidden
}
