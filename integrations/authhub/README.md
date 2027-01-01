# Flint AuthHub SSO Adapter

`github.com/gratiflow/flint-go/integrations/authhub` connects an independent Flint
panel (`adminauth.Module()`) to an AuthHub OpenID Connect issuer.

## Installation

```sh
go get github.com/gratiflow/flint-go/integrations/authhub@v0.1.0-rc.5
```

This command targets Flint `v1.0.0-rc.5`. For other releases, see the
[version compatibility matrix](../../docs/upgrading.md#version-compatibility-matrix).

## Configuration

Create a provider with `authhub.New(authhub.Config{...})` and attach it through
`adminauth.Config.Providers` to `adminauth.Module(...)`.

```go
package bootstrap

import (
	"os"

	"github.com/gratiflow/flint-go/integrations/authhub"
)

func authHubProvider() *authhub.Provider {
	return authhub.New(authhub.Config{
		Issuer:       os.Getenv("AUTHHUB_ISSUER"),       // Exact HTTPS origin, distinct from APP_URL
		ClientID:     os.Getenv("AUTHHUB_CLIENT_ID"),
		ClientSecret: os.Getenv("AUTHHUB_CLIENT_SECRET"),
		ProjectID:    os.Getenv("AUTHHUB_PROJECT_ID"),
		StorageKey:   os.Getenv("AUTHHUB_STORAGE_KEY"),  // Standard base64-encoded 32-byte key
		ReverseProxy: false,
	})
}
```

## Requirements & Behavior

- **Distinct HTTPS origins:** `APP_URL` and `Config.Issuer` must both be `https://`
  origins with distinct hostnames.
- **Encrypted OIDC token storage:** `Config.StorageKey` must decode to exactly
  32 bytes (AES-256). The adapter provides `Migrations()` to create the OIDC
  store schema automatically on PostgreSQL, SQLite, and MySQL.
- **Single-panel binding:** One `*authhub.Provider` instance is bound to a single
  panel origin and callback path (`adminauth.SSOWithCallback`). Construct
  separate instances when registering multiple panels.
- **MFA & session checks:** Exposes `FactorSettingsURL()` pointing to
  `<Issuer>/sso/mfa` and validates active AuthHub sessions on HTTP and realtime
  requests.

## Separate the SSO store from the web application

Set `Connection` to a name in Laravel's `config.Database.Connections`. Use a
separate provider instance for each store. Give each a distinct database or,
on PostgreSQL, a distinct `PostgresSchema`. Two names pointing to the same
tables do not isolate data. Allow at least two connections per pool.

The adapter selects the writer through `db.From(db.Connection(ctx, name)).Writer()`
for migration and runtime. A missing connection fails without falling back.
Each named store has its own migration name and browser cookie, derived from
the connection name and schema. The application's migrator still records
completion in its own journal. Writes on different pools commit separately.
After a failure, restore access and run the migration again.

Leaving `Connection` empty keeps the original migration and cookie, including
for an existing PostgreSQL schema. Changing the store does not copy sessions.
See the [named store test](named_store_sql_integration_test.go) for two
providers sharing an origin with an existing host session.
