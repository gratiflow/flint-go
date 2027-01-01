# Add a panel to an existing Laravel Go application

First [install the Go module](installation.md#install-the-go-module).
Keep the application's login, sessions and `laravel.Options`. Start with
the embedded client. The [minimal app](../examples/minimal/main.go) runs
the host website and the panel in one process.

For a single page, begin with [Your first panel](first-panel.md). The example
below adds a reporting section with several routes and a shared policy.

## Mount a shell

```go
panel := flint.New(flint.Config{
    ClientFS:  flintreact.FS(),
    LoginURL:  "/staff/sign-in",
    Authorize: policies.PanelPrincipal,
}, flint.Shell(reports.Module())...)
return panel.Run(bootstrap.Options())
```

`Authorize` receives the context and a verified `flint.Principal`. Return
`resource.ErrForbidden` for a visitor who cannot enter. With Laravel Auth,
Flint already knows how to resolve the signed-in user. An application with
a different session can supply `ResolvePrincipal`.

`Shell` installs a dashboard, sidebar, breadcrumbs and navigation search.
It adds no tables. To choose each part individually, pass the modules
directly to `flint.New`. To include the model-backed resource engine, add
`flint.CRUD(...)` or start from `flint.StandardModules()`.

![The minimal host's React dashboard with a shortcut to its own module](host-dashboard-react.png)

The [same module on Vue](host-page-vue.png) opens under the host's
`/office` prefix. The resource section appears only when the viewer has
resource links. A standard breadcrumb to the parent also serves as the
return link on built-in info and standalone form pages.

An application that already owns the Laravel lifecycle can register
`panel` in `laravel.Options.Packages`. See the [module lifecycle](modules-and-slots.md)
before adding services that start and stop with the HTTP process.

## Declare a section once

This module uses `github.com/gratiflow/flint-go`, its `dashboard` package
and `go.laravel.com/web`. The application supplies a policy and two handlers.
The landing page uses the built-in text component, so this example needs no
client build.

```go
func Module() flint.Module {
    const id = "reports.sales"
    return flint.Module{
        ID: id,
        Navigation: []flint.Navigation{flint.MenuGroup("reports", "Reports")},
        Routes: flint.Prefix("/sales",
            flint.Get("/", index).Name("office.sales").Renders(flint.InfoPage).
                Menu(id, "Sales").Under("reports").Icon("document"),
            flint.Get("/{id}/totals", totals).API(),
        ).Policy(viewSales),
        Widgets: []dashboard.Widget{
            dashboard.Actions("shortcuts", "Quick links").Items(
                dashboard.Link(id, "Sales"),
            ),
        },
    }
}

func index(r *web.Request) *web.Response {
    return flint.Info(r, "", "Choose a reporting period in your account.")
}
```

- With an empty title, `Info` reuses the menu title. The host supplies
  the body. The same title default applies to `RenderGrid` and `RenderForm`.
- `viewSales(*web.Request) error` applies to both routes. The same
  decision governs the link, menu group, search result and shortcut.
  The totals handler must still check access to the requested record.
- `Name` registers an application-wide Laravel route. From a website
  handler, use `urls.Route(r, "office.sales")` or
  `web.RedirectRoute("office.sales")`. Changing `BasePath` to `"/office"`
  moves the endpoint to `/office/sales`. Keep `flint.` names for the panel.
  Inside a read-only view use `flint.PanelURL` and `flint.PanelMutationURL`
  for the current, possibly restricted, mount.
- `API()` serves the handler's response without building navigation or
  Inertia props. Use it for JSON and downloads inside the panel. Admission,
  policies, middleware and CSRF checks still apply. Register public APIs and
  site routes on Laravel's router.
- `WithMiddleware` accepts ordinary Laravel middleware after the module's
  middleware. Use `Policy` for a rule that must also hide a link. Check the
  [read-only requirements](access.md) before enabling role preview.

## Choose what Flint renders

| Application need | Entry point | Application responsibility |
| --- | --- | --- |
| A dashboard card or shortcut | [Dashboard builders](navigation.md) | Choose the data source and scope it to the viewer |
| A list and a form over existing handlers | [RenderGrid and RenderForm](forms.md) | Requests, validation, DTOs, use cases and responses |
| Conventional model management | [Model and CRUD](../README.md#optional-model-backed-crud) | Model, fields, access, scopes and write lifecycle |
| A custom Inertia screen | [PageWith or Get and Renders](custom-pages.md) | Supply the component and its data |
| A static custom Inertia screen | `flint.Inertia("/help", "App/Help")` | Register the component in the chosen client |
| A notification history | [NotificationCenter](background-operations.md) | Choose recipients, delivery and retention |

`Renders` registers the component dependency even when the route has no
menu entry. Reserve `Module.Pages` for extra components selected dynamically
and for a custom root. The panel verifies the selected client on startup.

## Running HTTP services

Registering `panel` in `options.Packages` fits a host that owns the lifecycle.
To let Flint manage the panel's HTTP services, use `return panel.Run(options)`
at your command entry point. It registers the package, dispatches Laravel's
commands and joins the services before closing the app. Only a serving HTTP
host starts them. Migrations, console commands and queue workers do not.

If the application calls `app.Serve` directly, wrap it once with
[`panel.RunServerRuntime`](modules-and-slots.md#optional-server-services). Both paths
manage Access, the independent login mail worker and SSO readiness when
configured. Starting those services again in the host would duplicate work.

### Keep list policies efficient

Create the lookup once during panel composition with
`lookup := laravel.OnceFor(loadStaff)`. Key it by the verified Flint principal
and any tenant that affects the read. Share directory reads within the
current HTTP request and check each row independently.
See [Measure list policies](access.md#measure-list-policies).

When your host application grows past 20 model resources, split resource
registrations into domain Go packages and bound Go build parallelism on
small build hosts; see [Scaling large resource panels](resources.md#scaling-large-resource-panels).

## Host-session two-factor authentication

When your Laravel Go `models.User` implements `auth.TwoFactorAuthenticatable`
with `auth.Session[models.User]{}`, install `flint.TwoFactor[models.User](...)`
(or `flint.WithTwoFactor[models.User](...)` inside `BaseModules` / `FullModules`)
to manage 2FA directly inside **Settings → Two-factor authentication**:

```go
panel := flint.New(cfg, flint.BaseModules(
    flint.WithTwoFactor[models.User](flint.TwoFactorConfig{
        Required: false, // set true to require 2FA before accessing panel routes
    }),
)...)
```

Mount the host's `"two-factor.challenge"` route using Flint's branded challenge
handlers (or keep your own host template):

```go
challenge := flint.TwoFactorChallenge[models.User](panel, flint.TwoFactorChallengeOptions{
    RedirectTo: panel.URL("/"),
    LoginURL:   "/login",
})
route.Middleware(auth.RedirectIfAuthenticated{}).Group(func(guest *routing.Router) {
    guest.Get("/two-factor-challenge", challenge.Show).Name("two-factor.challenge")
    guest.Post("/two-factor-challenge", challenge.Submit)
})
```

- Sensitive actions confirm the user's current password inline via
  `auth.ConfirmPassword`.
- QR codes (PNG data URLs, no inline SVG), manual Base32 setup keys, and
  recovery codes render strictly on private document-boundary screens
  (`Cache-Control: private, no-store`, `Referrer-Policy: no-referrer`) and
  never enter Inertia page props or browser history.
- `flint.TwoFactor[U]` is for host-session authentication only; combining it
  with `adminauth.Module` fails closed at startup because independent
  authentication supplies its own MFA (`TOTP`, email OTP, and owner recovery).

### Replace a lost device

Set `RecoveryURL` in both `flint.TwoFactorConfig` and
`flint.TwoFactorChallengeOptions` to an existing local route such as
`/account/recover`. In the starter use `FLINT_HOST_2FA_RECOVERY_URL`.
The host must verify ownership and keep the old factor valid until a new
one is confirmed. Leave the URL empty if the host offers no verified flow.
Never put a proof, query string or fragment in this path.

With two or fewer unused codes, choose **Regenerate recovery codes** in
two-factor settings. Save the new codes immediately. The [starter listener](../examples/starter/bootstrap/factor_notifications.go)
uses the personal inbox after commit and passes only the owner ID and
change type. See the [limits for passwords and codes](admin-auth.md#login-and-verification-limits).

### Complete sign-in after a password reset

Use a browser session for interactive work. In your web routes, validate the
submitted fields and enforce the host's password policy before calling these
functions. They use `go.laravel.com/auth` and `go.laravel.com/web`. Call
`signInWithPassword` for the login form. If the host signs users in immediately
after reset, call `signInAfterReset[models.User]` with the submitted reset proof.

<!-- source: host_login_test.go | func signInWithPassword | func signInAfterReset -->
```go
func signInWithPassword(r *web.Request, email, password string) *web.Response {
    if err := auth.Attempt(r, email, password, false); err != nil {
        return web.Fail(err)
    }
    return web.Redirect("/admin")
}

func signInAfterReset[U auth.TwoFactorAuthenticatable](r *web.Request, email, token, password string) *web.Response {
    user, err := auth.ResetPassword[U](r, email, token, password)
    if err != nil {
        return web.Fail(err)
    }
    if err := auth.LoginWithTwoFactor(r, user, false); err != nil {
        return web.Fail(err)
    }
    return web.Redirect("/admin")
}
```

Keep `web.Fail` in both paths. For an enrolled user, Laravel redirects to
`two-factor.challenge` or returns HTTP 200 with `{"two_factor":true}` for JSON.
The user is still a guest. Wait for successful verification before opening
the panel. Apply the same rule to any direct sign-in after the host verifies
the user. Use scoped personal tokens for API clients. Revoke a lost token
separately from ending browser sessions.

### Check host and panel asset URLs

For a Laravel Go v0.7.0 host using the Vite plugin, set `ASSET_URL` where
you build the host and in the environment of the running Go process.

```sh
ASSET_URL=https://cdn.example.test/site npm run build
```

Set `ASSET_URL=https://cdn.example.test/site` at runtime and restart the host.
Upload `public/build` under `/site/build` on the CDN and keep the manifest
on the application server. Allow cross-origin requests from your application.
In the browser's Network tab check that the host's script and stylesheet
load from `https://cdn.example.test/site/build/assets/`.

With the prebuilt client, [the panel template](../views/app.html) calls
`vendorAsset` on the request origin. At `https://staff.example.test/admin`
check `https://staff.example.test/vendor/flint/app.js?id=…` and
`/vendor/flint/style.css?id=…`. A custom panel with Vite entries uses the
Vite tags instead. The [runnable examples](../host_login_test.go) inspect
the rendered HTML and both sign-in paths. Run them from the repository root.

```sh
go test -count=1 -run '^(TestHostPasswordAndResetSignIn|TestHostAndPanelAssetURLs)$' .
```

## Sign out other devices or change a password

In the [starter](../examples/starter/bootstrap/host_security.go) with
`FLINT_INDEPENDENT_AUTH=false`, open **Settings → Password and sessions**.
Enter the current password and select **Sign out other devices**.
`auth.LogoutOtherDevices` keeps this session and the user's personal API
tokens active. The starter shows a device list only if the host provides
it. Signing out of an SSO provider is a separate action. The provider
determines which of its sessions end.

To change a password, confirm the current one and enter the new one.
**Change password** keeps personal API tokens valid. With the token module
enabled you can also choose **Change password and revoke all my API tokens**.
If revocation fails, the new password is already in effect. Open **Manage
my API tokens** and retry revocation there. Independent administrator tokens
are bound to the account's security version and follow [separate rules](admin-auth.md).

## Require recent confirmation

The [starter policy](../examples/starter/bootstrap/recent_confirmation.go)
is off by default. Set `FLINT_CONFIRMATION_WINDOW=15m` to protect role,
permission and assignment changes, administrator deletion, order exports,
operation downloads and selected order and stock actions. At the end of
the window, **Settings → Confirm your identity** is required again.

For a custom panel, call `adminauth.RecentConfirmation(15 * time.Minute)`.
Install the returned module alongside `flint.Settings()`. Apply the returned
guard to selected routes with `route.WithMiddleware(guard)`. Host sessions
use `auth.RequirePassword{Within: 15 * time.Minute}`. Independent panels
use [account confirmation](admin-auth.md#confirm-sensitive-actions).
A JSON request without current confirmation receives HTTP 423
(`confirmation_required`). Confirm, review the action and submit it again.
The server rechecks the action's permissions. It never replays the write.

## Personal access tokens (`apitokens`)

The starter's host settings offer 7, 30 or 90 days. `POST /api/tokens`
accepts any whole number of days from 1 to 90. Both default to 30 days.
Send `scopes` explicitly. Omitting it from the API request grants
only `profile:read` for existing clients. An empty list is rejected.
Only enable `FLINT_API_TOKENS_ALLOW_WILDCARD` for hosts that permit `*`,
and `FLINT_API_TOKENS_ALLOW_NO_EXPIRY` for hosts that permit `days: 0`.
These switches affect new host tokens only.

When your Laravel Go application enables `m.Tokens = true` and runs
`auth.CreateTokensTable` (`personal_access_tokens`), install the optional
`github.com/gratiflow/flint-go/apitokens` module to let signed-in host users
manage their own API tokens under **Settings → Personal settings → API tokens**
and optionally let administrators inspect, revoke, and prune tokens across all
users under **Settings → Project settings → User API tokens**:

```go
panel := flint.New(cfg, flint.BaseModules(
    flint.WithAPITokens[models.User](apitokens.Config{
        Scopes: []apitokens.Scope{
            {Key: "profile:read", Label: "Read profile"},
            {Key: "catalog:read", Label: "Read catalog"},
            {Key: "catalog:write", Label: "Write catalog"},
        },
    }),
)...)
```

To also mount the admin management screen (**Settings → Project settings → User API tokens**),
either install `access.Module(...)` (enforces `apitokens.View`, `apitokens.Revoke`, `apitokens.Prune`)
or pass an explicit `ManagementConfig.Authorize` policy:

```go
panel := flint.New(cfg, flint.BaseModules(
    flint.WithAPITokens[models.User](apitokens.Config{
        Scopes: []apitokens.Scope{
            {Key: "profile:read", Label: "Read profile"},
            {Key: "catalog:read", Label: "Read catalog"},
        },
        Management: &apitokens.ManagementConfig{
            PruneAfterHours: 24,
            ResolveOwners:   resolveOwners, // optional batch owner lookup
            SearchOwners:    searchOwners,  // optional owner search by email/name
            Authorize:       authorizeTokenAdmin,
        },
    }),
)...)
```

Return canonical owner IDs from `SearchOwners`. Flint trims whitespace and
uses the first 200 distinct nonempty IDs in one bound list. For a text
`user_id`, filtering and revoking tokens for `13` leaves `013` untouched.
Use the stored decimal spelling for a numeric owner ID.

- **Fail-closed scope allowlist**: startup fails if `Scopes` is empty unless
  `AllowWildcard: true` is set explicitly.
- **One-time secret boundary**: plaintext tokens are returned only in the JSON
  `POST` response (`Cache-Control: private, no-store`, `Referrer-Policy: no-referrer`),
  kept in ephemeral client memory until closed or navigated away, and never
  stored in Inertia page props or browser history.
- **No impersonation**: `apitokens.AdminModule` (or `Config.Management`) only
  lists metadata, filters/searches, revokes one token, revokes all tokens for a
  user, and prunes expired tokens (`apitokens.View`, `apitokens.Revoke`,
  `apitokens.Prune`). It never reads secrets or issues tokens on another user's
  behalf.
- **Both authentication modes**: `apitokens.Module[U]` requires host-session
  auth (`auth.Session[U]`) and conflicts with `adminauth.Module`. Use
  `apitokens.AdminModule` (or `flint.WithAPITokenManagement`) in independent
  `adminauth` panels to manage host users' `personal_access_tokens`.

For independent administrator accounts, use `apitokens.IndependentModule`
or `flint.WithIndependentAPITokens`. It owns a separate table and optional
project screen at `/settings/admin-api-tokens` with `apitokens.AdminView`,
`apitokens.AdminRevoke` and `apitokens.AdminPrune`. Keep `AdminModule` when
you also manage host user tokens. See [REST API and token verification](resource-api.md).

## Add roles only when needed

Keep the host policy, or [install Access](access.md#move-an-existing-site-to-access)
and use `.Can("sales.view")` on a route or a group. Access discovers these
keys during registration. No second list of route permissions is needed.
A group requirement and the individual route's checks must all pass.

```go
routes := flint.Prefix("/sales",
    flint.Get("/", index).Renders(flint.InfoPage).Menu("sales", "Sales"),
    flint.Post("/export", export).Can("sales.export").API(),
).Can("sales.view")
```

Use `flint.Can(r, "sales.export")` to decide whether to offer the export
on the sales page. Use `flint.CheckPermission` when a handler needs to
distinguish denial from an unavailable permission service. Check the
operation and its data scope on the server for every write.

The [host tests](../routes_test.go) exercise both root and nested mounts,
ordinary Laravel links, menu filtering and direct requests with only one
of the two required permissions. [My posts](forms.md) shows
the whole write flow with both clients. Its list and forms reuse their route
titles. [One host catalog](forms.md#translate-the-host-screens)
also translates the navigation, dashboard headings and shortcuts, field
labels and Laravel error messages. Lists and dashboard feeds keep their
record values unchanged.
