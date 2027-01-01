package panelweb

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

// WithWidgetLinks retains static list targets for validation without calling a widget loader.
func WithWidgetLinks(widget DashboardWidget, items []WidgetItem) DashboardWidget {
	for _, item := range items {
		if !item.Link.IsZero() {
			widget.staticLinks = append(widget.staticLinks, item.Link)
		}
	}
	return widget
}

func ValidateWidgetLinks(widgets []DashboardWidget, resources map[string]laravelmodel.Compiled) error {
	for _, widget := range widgets {
		for _, link := range widget.staticLinks {
			if err := ValidateResourceLink(link, resources[link.ResourceKey()]); err != nil {
				return fmt.Errorf("flint: dashboard widget %q resource %q: %w", widget.Key, link.ResourceKey(), err)
			}
		}
	}
	return nil
}

// WithCountLink registers the selection for startup validation. A count opens
// the first page, and a blank condition must not silently drop a predicate.
func WithCountLink(widget DashboardWidget, link ResourceListLink) DashboardWidget {
	if link.invalid || link.page > 1 || link.cursor != "" {
		widget.Load = nil
	}
	for _, arg := range link.args {
		if _, raw, err := arg.Encode(); err != nil || strings.TrimSpace(raw) == "" {
			widget.Load = nil
		}
	}
	widget.staticLinks = []ResourceListLink{link}
	return widget
}

// CountResource counts visible records without applying a saved list selection.
func CountResource(ctx context.Context, key string) (int, error) {
	links := requestLinks(ctx)
	if links == nil || links.count == nil {
		return 0, resource.ErrForbidden
	}
	return links.count(ctx, key)
}

// CountMetric resolves the destination and the count from one authorized query.
func CountMetric(ctx context.Context, link ResourceListLink) (WidgetData, error) {
	to, q, err := link.resolve(ctx)
	if err != nil {
		return WidgetData{}, err
	}
	if ListSelection(q) == "" {
		q.View = "~"
	}
	q.Page = 1
	size := q.PageSize
	if size == to.compiled.Pagination().DefaultSize {
		size = 0
	}
	q.PageURL = ListPageURL(to.path, q, size)
	counter, ok := to.compiled.(interface {
		CountList(ctx context.Context, query resource.Query) (int, error)
	})
	if !ok {
		return WidgetData{}, resource.ErrForbidden
	}
	total, err := counter.CountList(ctx, q)
	if accesscheck.IsPolicyDenial(err) || errors.Is(err, resource.ErrInvalidQuery) {
		return WidgetData{}, resource.ErrForbidden
	}
	if err != nil {
		return WidgetData{}, err
	}
	if total < 0 {
		return WidgetData{}, resource.ErrForbidden
	}
	return WidgetData{Value: strconv.Itoa(total), metricURL: ListLocation(to.path, q)}, nil
}

// MetricURL exposes only a request-resolved resource link.
func (data WidgetData) MetricURL() string { return data.metricURL }
