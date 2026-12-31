# Flint OpenID Connect (OIDC) SSO Adapter

`github.com/gratiflow/flint-go/integrations/oidc` connects independent Flint
accounts (`adminauth.Module()`) to any standard OpenID Connect
authorization-code provider.

## Installation

```sh
go get github.com/gratiflow/flint-go/integrations/oidc@v0.1.0-rc.5
```

This command targets Flint `v1.0.0-rc.5`. For other releases, see the
[version compatibility matrix](../../docs/upgrading.md#version-compatibility-matrix).

## Configuration

Construct a provider with `oidc.New(oidc.Config{...})` and pass it through
`adminauth.Config.Providers` to `adminauth.Module(...)`.

```go
package bootstrap

import (
	"context"
	"os"

	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/integrations/oidc"
)

func oidcProvider() *oidc.Provider {
	return oidc.New(oidc.Config{
		Issuer:            os.Getenv("OIDC_ISSUER"),        // Exact HTTPS issuer URL
		ClientID:          os.Getenv("OIDC_CLIENT_ID"),
		ClientSecret:      os.Getenv("OIDC_CLIENT_SECRET"),
		MFAAMR:            os.Getenv("OIDC_MFA_AMR"),       // Optional trusted AMR claim proving MFA
		FactorSettingsURL: os.Getenv("OIDC_MFA_URL"),       // Optional link to provider MFA settings
		CheckSession: func(ctx context.Context, proof adminauth.SSOProof) error {
			// Optional live policy check on HTTP and realtime requests.
			// Return adminauth.ErrSSOUnavailable on temporary upstream outages.
			return nil
		},
	})
}
```

## Security Properties

- **Stateless token handling:** Retains no access, refresh, or ID tokens in the
  database (`Migrations()` returns `nil`). Login sessions expire at the ID token
  expiry or after 5 minutes, whichever comes first.
- **Strict HTTPS & `__Host-` cookies:** Requires exact HTTPS issuer and
  application origins and binds login state to a callback-scoped `__Host-flint-oidc-*`
  cookie.
- **Explicit MFA verification:** When Flint requires MFA, `Config.MFAAMR` must
  specify the exact `amr` claim value documented by your identity provider.
