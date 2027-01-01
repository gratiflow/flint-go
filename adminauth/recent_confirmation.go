package adminauth

import (
	"time"

	"go.laravel.com/web"

	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// RecentConfirmation returns a personal setting and middleware for selected
// panel routes. Install the module alongside flint.Settings and attach the
// middleware with Route.WithMiddleware or Module.Middleware. The window must
// be positive. The setting uses the panel's independent account policy or the
// host's Laravel auth.Session. Confirmation never resubmits the protected request.
func RecentConfirmation(within time.Duration) (panelweb.Module, web.Middleware) {
	return modadminauth.RecentConfirmation(within)
}
