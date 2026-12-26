package panelweb

import (
	"context"
	"regexp"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
)

type (
	basePathKey          struct{}
	canonicalBasePathKey struct{}
	webRequestKey        struct{}
)

// WithRequest attaches the active HTTP web.Request to ctx so nested services
// running inside wrapped contexts (such as db.Transaction) can evaluate
// request-scoped policies like Module.DefaultAuthorize.
func WithRequest(ctx context.Context, r *web.Request) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, webRequestKey{}, r)
}

// RequestFrom retrieves the active HTTP web.Request attached to ctx, if any.
func RequestFrom(ctx context.Context) *web.Request {
	if r, ok := ctx.(*web.Request); ok && r != nil {
		return r
	}
	r, _ := ctx.Value(webRequestKey{}).(*web.Request)
	return r
}

var basePathPattern = regexp.MustCompile(`^(/[A-Za-z0-9_-]+)+$`)

func ValidBasePath(base string) bool {
	return base == "/" || basePathPattern.MatchString(base)
}

func WithBasePath(ctx context.Context, base string) context.Context {
	if _, has := ctx.Value(canonicalBasePathKey{}).(string); !has && base != "" {
		ctx = context.WithValue(ctx, canonicalBasePathKey{}, base)
	}
	return context.WithValue(ctx, basePathKey{}, base)
}

func BasePath(ctx context.Context) string {
	base, _ := ctx.Value(basePathKey{}).(string)
	if base == "" {
		return PanelPath
	}
	return base
}

// CanonicalBasePath returns the panel's mounted base path before any role-preview prefix.
func CanonicalBasePath(ctx context.Context) string {
	base, _ := ctx.Value(canonicalBasePathKey{}).(string)
	if base != "" {
		return base
	}
	return BasePath(ctx)
}

// URL joins a panel-relative path without creating a scheme-relative URL.
func URL(base, path string) string {
	if path == "" || path == "/" {
		return base
	}
	return strings.TrimSuffix(base, "/") + path
}

// MutationURL publishes an already-authorized action only when this request
// may mutate. The handler must still enforce authorization on submission.
func MutationURL(ctx context.Context, url string) string {
	if !accesscheck.AllowsMutation(ctx) {
		return ""
	}
	return url
}
