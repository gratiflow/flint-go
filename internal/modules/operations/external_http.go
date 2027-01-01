package operations

import (
	"context"
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

type centerKey struct{}

// The panel resolves navigation before sharing module props. Carry that
// authorized, request-local page through to the index handler.
type centerRequest struct {
	document  func(string) string
	available map[string]panelweb.NavigationItem
	summary   inertia.Props
	data      inertia.Props
	failure   *web.Response
}

func prepareCenter(r *web.Request, document func(string) string) (*web.Request, *web.Response) {
	return r.WithContext(context.WithValue(r.Context(), centerKey{}, &centerRequest{document: document})), nil
}

// Allow only a visible (including hidden navigation) GET document in this
// mount. Hosts can select the record with a query or a fragment. Neither a
// path prefix nor a link returned by the source grants destination access.
func (request *centerRequest) detailURL(base, raw string) string {
	if raw == "" || len(raw) > 2048 || !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) ||
		!panelweb.LocalURL(raw) || request.document == nil {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.EscapedPath() != u.Path || path.Clean(u.Path) != u.Path ||
		(base != "/" && u.Path != base && !strings.HasPrefix(u.Path, base+"/")) || request.document(u.Path) != u.Path {
		return ""
	}
	for _, destination := range request.available {
		if !destination.Group && destination.URL == u.Path {
			return raw
		}
	}
	return ""
}

type centerPage struct {
	counts centerCounts
	items  []operationView
	next   string
}

func (p *Service) readCenter(
	ctx context.Context, owner operationOwner, after string, request *centerRequest,
) (centerPage, error) {
	if len(p.cfg.ExternalSources) == 0 {
		native, err := listOperations(ctx, owner, OperationQuery{After: after})
		if err != nil {
			return centerPage{}, err
		}
		page := centerPage{
			counts: centerCounts{active: native.Active, unread: native.Unread},
			items:  make([]operationView, len(native.Items)), next: native.Next,
		}
		for i, op := range native.Items {
			page.items[i] = p.operationView(op)
		}
		return page, nil
	}
	binding := p.externalBinding(ctx, owner)
	var pos operationPosition
	if after != "" {
		token, err := openExternal(ctx, after, binding, externalCursor)
		if err != nil {
			return centerPage{}, resource.ErrInvalidQuery
		}
		pos = token.Position
	}
	native, err := listOperations(ctx, owner, OperationQuery{After: pos.nativeAfter()})
	if err != nil {
		return centerPage{}, err
	}
	rows, counts, more, err := p.mergeOperations(ctx, owner, pos, native)
	if err != nil {
		return centerPage{}, err
	}
	page := centerPage{counts: counts, items: make([]operationView, len(rows))}
	for i, row := range rows {
		if row.native != nil {
			page.items[i] = p.operationView(*row.native)
			continue
		}
		page.items[i], err = row.externalView(ctx, owner, binding, request)
		if err != nil {
			return centerPage{}, err
		}
	}
	if more {
		page.next, err = (externalToken{Binding: binding, Position: rows[len(rows)-1].position, Action: externalCursor}).seal(ctx)
	}
	return page, err
}

func (row centerRow) externalView(
	ctx context.Context, owner operationOwner, binding string, request *centerRequest,
) (operationView, error) {
	item := row.item
	base := panelweb.BasePath(ctx)
	key := panel.OperationHash(owner.key, base, row.source.ID, item.ID)
	v := operationView{
		Operation: Operation{
			ID:   "ext_" + operationTag(ctx, "flint/operations/external/v1/"+key),
			Kind: externalKind, CreatedAt: item.CreatedAt.UTC(), Status: item.Status,
			Processed: item.Processed, Total: item.Total, Unread: item.Unread,
		},
		Title: item.Title, Titles: item.Titles, DetailURL: request.detailURL(base, item.DetailURL),
	}
	for _, action := range []string{externalCancel, externalRetry} {
		if !item.allows(action) || row.source.command(action) == nil {
			continue
		}
		token := externalToken{Binding: binding, Action: action, Position: row.position, Status: item.Status}
		handle, err := token.seal(ctx)
		if err != nil {
			return operationView{}, err
		}
		link := panelweb.URL(base, operationsPath+"/"+handle+"/"+action)
		if action == externalCancel {
			v.CancelURL = link
		} else {
			v.RetryURL = link
		}
	}
	return v, nil
}
