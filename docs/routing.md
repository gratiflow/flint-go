# Routing

A panel route calls an ordinary Laravel Go handler. Put authenticated
administrative work in a module's `Routes`. Keep the website, public API,
login and webhooks on the application's router.

## Declare a route

After [mounting the shell](first-panel.md), give a sales page a name, a
component and a sidebar entry. Import `github.com/gratiflow/flint-go` and
`go.laravel.com/web`. In the module's `Routes` slice, use this declaration.

```go
flint.Get("/sales", sales).Name("office.sales").Renders(flint.InfoPage).
    Menu("sales", "Sales")
```

The first string is a panel-relative path. The name is available on the
Laravel router. The menu ID is a separate, stable key for links and
breadcrumbs. Here is the whole handler.

<!-- source: testdata/first-login/host/reports.go | func sales -->
```go
func sales(r *web.Request) *web.Response {
    return flint.Info(r, "", "Sales reports are available to managers.")
}
```

With `BasePath: "/office"` the URL is `/office/sales`. Passing
`"/office/sales"` to `Get` would add the prefix twice.

## Group routes and enforce a policy

Create [reports.go](../testdata/first-login/host/reports.go) in the host.
This version adds a non-clickable heading, a hidden detail page, a JSON
endpoint and a dashboard shortcut. The dashboard builders live in
`github.com/gratiflow/flint-go/dashboard`.

<!-- source: testdata/first-login/host/reports.go | func reports -->
```go
func reports() flint.Module {
    return flint.Module{
        ID: "office.reports",
        Navigation: []flint.Navigation{
            flint.MenuGroup("reports", "Reports"),
        },
        Routes: flint.Prefix("/sales",
            flint.Get("/", sales).Name("office.sales").Renders(flint.InfoPage).
                Menu("sales", "Sales").Under("reports").Icon("document"),
            flint.Get("/today", today).Renders(flint.InfoPage).
                Child("sales", "sales.today", "Today"),
            flint.Get("/period", period).API(),
        ).Policy(viewSales),
        Widgets: []dashboard.Widget{
            dashboard.Actions("shortcuts", "Quick links").Items(
                dashboard.Link("sales", "Sales"),
            ),
        },
    }
}
```

Add `reports()` to `flint.Shell(support(), reports())`. The child path
`"/"` resolves to `/sales`. Under the default base, the resulting URLs are
`/admin/sales`, `/admin/sales/today` and `/admin/sales/period`.

<!-- source: testdata/first-login/host/reports.go | func today | func period -->
```go
func today(r *web.Request) *web.Response {
    return flint.Info(r, "", "Today's reporting period is open.")
}

func period(_ *web.Request) *web.Response {
    return web.JSON(map[string]string{"period": "today"})
}
```

`API()` skips Inertia page data and navigation for the JSON endpoint.
It still runs admission, route authorization and the normal request
protections. You can also use it for an authenticated download.
`Inertia("/help", "Office/Help")` serves a static page when a matching
[custom client](custom-pages.md) already registers that component.

### Check the entire group

In this example, the site's `verifyManager` checks a verified staff account
against its own directory. Replace it with your sales policy. The application
may reject the user with `resource.ErrForbidden` or return a lookup error.

<!-- source: testdata/first-login/host/reports.go | func viewSales -->
```go
func viewSales(r *web.Request) error {
    principal, ok := flint.PrincipalFrom(r)
    if !ok {
        return resource.ErrForbidden
    }
    return verifyManager(r.Context(), principal)
}
```

A group policy runs before the route's own policy. Each must allow the
request. A menu policy can run while displaying another page. Keep it
read-only and avoid relying on a route parameter being present. Scope
individual records in the handler, including the JSON endpoint.

## Choose an HTTP verb

| Declaration | Typical handler |
| --- | --- |
| `flint.Get("/posts", list)` | List records or display a form |
| `flint.GetGrid("/posts", index)` | Declare a GET requiring the built-in grid |
| `flint.GetForm("/posts/create", create)` | Declare a GET requiring the built-in form |
| `flint.Post("/posts", h.Create)` | Create a post |
| `flint.Put("/posts/{id}", h.Replace)` | Replace a representation if the application supports it |
| `flint.Patch("/posts/{id}", h.Update)` | Change selected attributes |
| `flint.Delete("/posts/{id}", h.Delete)` | Move a post to the trash |
| `flint.Post("/posts/{id}/restore", h.Restore)` | Restore a post |

Read parameters with `r.PathInt("id")`, validate the request and invoke
your own use case. HTTP verbs select handlers. The application decides what
each operation does. See [the complete posts module](forms.md).

## Generate URLs

In a panel handler, name a route once and use `flint.To` when the path
has parameters. The handler still decides which links the viewer may see.

```go
routes := flint.Prefix("/posts",
    flint.GetGrid("/", index).Can("posts.view").Menu("posts", "Posts").KeepQuery("page"),
    flint.GetForm("/{id}/edit", edit).Name("posts.edit").Can("posts.update").
        Child("posts", "posts.edit", "Edit post"),
    flint.Patch("/{id}", update).Name("posts.update").Can("posts.update"),
)
```

For post 42 on page 2 of `/office/posts`, a single route supplies each
representation. `Name` tells Laravel how to find the endpoint. `Can` checks
a permission independently, even when both strings happen to match.

| In a panel handler | Result |
| --- | --- |
| `flint.To(r, "posts.edit", 42).Path()` | `/posts/42/edit?page=2` |
| `flint.To(r, "posts.edit", 42).URL()` | `/office/posts/42/edit?page=2` |
| `flint.To(r, "posts.edit", 42).Action("edit", "Edit")` | A grid link with the standard pencil icon |
| `flint.To(r, "posts.update", 42).RenderForm(f)` | A form submitting PATCH to `/office/posts/42` |

Parameters follow Laravel's `urls.Route` conventions. For multiple path
parameters supply names and values in pairs. A missing name, a route
outside the panel or invalid parameters give an empty path and URL.
Omit empty links on custom pages. The built-in renderers reject invalid
targets. During read-only requests, write URLs are empty and grid write
actions are omitted. See [returning to the list](navigation.md#return-to-the-same-list).

From an ordinary site handler, return `web.RedirectRoute("office.sales")`.
Use `urls.Route(r, "office.sales")` from `go.laravel.com/urls` when you need
the URL and handle the returned error. Keep names unique across the
application. The `flint.` namespace is reserved.

| Where you are | Which helper to use |
| --- | --- |
| Site route or login redirect with the panel instance | `panel.URL("/sales")` |
| Panel handler or shared props | `flint.PanelURL(r, "/sales")` |
| Request-bound callback with only a context | `flint.PanelURLFromContext(ctx, "/sales")` |
| Authorized mutation link in a custom page | `flint.PanelMutationURL(r, "/posts")` |
| Standalone grid action or form targeting a panel route | Pass a panel-relative path or use `flint.To` |
| Named application route enabled by [`panel.FetchRoutes()`](#connect-application-routes-to-panelfetch) | `flint.FetchTo(r, name, params...)` |

The request-bound helpers respect a narrowed role preview. A mutation URL
is empty in read-only mode. Omit that control and still authorize the request
when handling a write.

## Add middleware or a permission

`WithMiddleware(guard)` accepts Laravel `web.Middleware`. Module middleware
runs before route middleware. Use `Policy` for checks that must also affect
discovery through navigation. With [Access](access.md), use `Can` for
catalog permissions. Group and individual grants accumulate.

### Check a permission on a direct panel request

Protect the route even when the user opens a bookmarked URL. For example,
replace the first sales route with this declaration to require both the
global `sales.view` permission and the site's `viewSales` policy.

```go
flint.Get("/sales", sales).Renders(flint.InfoPage).
    Menu("sales", "Sales").Can("sales.view").Policy(viewSales)
```

For an admitted employee without the grant, Flint hides the link and
returns 403 on a direct `GET /admin/sales` under the default prefix.
Grant the permission and repeat the request with an account that passes
`viewSales`. Revoke it and try the same URL again. The handler should
run only for the allowed request.

### Protect writes in a route group

Give the list and the write route a shared permission. Add the update
permission to the write route itself.

```go
routes := flint.Prefix("/posts",
    flint.GetGrid("/", postIndex).Menu("posts", "Posts"),
    flint.Patch("/{id}", h.Update).Can("posts.update"),
).Can("posts.view")
```

Here every route needs `posts.view` and a write also needs `posts.update`.
Use `flint.Can(r, "posts.update")` to decide whether to offer an edit
action. The route still checks the grant if a client sends a PATCH
directly. In `h.Update`, load the post under the caller's own data scope.
Remove the group requirement if the permissions should be independent.
For an opt-in read-only preview, audit the handler and all callbacks before
setting `ReadOnlyView`. Review [role preview](access.md) for middleware
and sharing requirements.

## Verify the routes

In the [first-login fixture](../testdata/first-login/host/main.go), managers
can open the three routes. Ordinary staff can enter the panel and open
Support, but see no sales links and get 403 at each sales URL. The site
continues to serve `/` and `/api/version`. Run `make docs-test-install`
to exercise this flow with both [embedded clients](installation.md).

## Change one operation on a model

Start with a configured `flint.Resource[Task]` named `tasks`. Set the following
options before calling `flint.Model(tasks)`. With `BasePath: "/office"`, both
the editor and inline editing send task 42 to `POST /office/tasks/42/save`.
The original PATCH endpoint is removed. The other operations keep their defaults.

```go
tasks.Routes.Update = flint.Route{Method: "POST", Path: "/tasks/{id}/save"}
tasks.Handlers.Update = func(ctx context.Context, in flint.ResourceUpdate[Task]) error {
    return service.Save(ctx, in.Original.ID, in.Values, in.Revision)
}
```

Set just `Path`, just `Method` or just the callback to replace one part.
Use panel-relative paths with exactly one `{id}` segment for record operations.
`List`, `Show`, `CreateForm` and `EditForm` use GET. `Create` and `Update`
accept POST, PUT or PATCH. `Delete` also accepts DELETE. Route conflicts,
invalid paths and two handlers on one operation fail at startup.
The change is local to the panel. Existing REST, MCP, record actions and
`panel.Records()` retain their declared behavior.

With `DirectView`, the built-in record dialog renders the list too. Both
`List` and `Show` must allow the request, including their middleware.
SQL Inspector uses the registered resource key even if the page path changes.

### Typed application functions

`flint.ResourceHandlers[Task]` keeps the standard panel response and field
errors. `List` receives the validated query. The application must scope,
filter and paginate its data source for the current operator, including the
total. Flint checks the returned IDs against the model scope and keeps
permissions, versions and edit buffers from the stored rows. `Show` receives a visible record and must keep its ID. Form functions
return values keyed by readable, writable field names. Passwords and file
inputs cannot be prefilled.

For flat forms, Flint validates the submitted values, checks access and
compares the revision before dispatch. Field validation alone never calls
the save function. `Original` and `Candidate` contain the old and prepared
models. Check key presence in `Values` to distinguish an omitted input from
an explicit clear or zero. `BeforeSave` adjustments are included. Empty
patches skip the service. `Create` receives the prepared model and `Delete`
receives the authorized row. Use the native writer or an HTTP handler for
nested groups, multi-step forms, sections and file persistence.

The service owns the write. Compare the expected revision atomically there,
including for RPC. Flint performs no second ORM save or automatic retry.
Return a `*resource.ValidationError` with public field keys to display field
errors. Keep the existing resource persistence hooks for native writes.

### Laravel Go HTTP handlers

To handle the entire request, use the following declaration on its own.

```go
tasks.Routes.Update = flint.Post("/tasks/{id}/save", h.Update)
```

`h.Update` accepts `*web.Request` and returns `*web.Response`. The panel still
applies admission, session, CSRF and role preview rules. The handler owns
input parsing, data access checks, error mapping and the response expected
by the client. Call `panel.Records().Update` to use the registered model's
checks and writer. For a service call, enforce those rules at the service
boundary.

## Connect application routes to panelFetch

Register application endpoints once in Laravel Go. Use the same `*flint.Panel`
you mount, import `go.laravel.com/routing` and `go.laravel.com/web`, and
pass your authorized handlers to this function from your Web routes.

```go
func connectReports(r *routing.Router, panel *flint.Panel, read, download web.Handler) {
    r.Get("/reports/{id}", read).Where("id", routing.Number).
        Middleware(panel.FetchRoutes())

    site := panel.FetchRoutes(flint.WithSiteSession())
    r.Prefix("/team").Middleware(site).Group(func(team *routing.Router) {
        team.Get("/files/{id}", download)
        team.Get("/private/{id}", read).Without(site)
    })
}
```

`GET /reports/7` also covers HEAD. A POST at that address needs its own
registration. Laravel applies middleware to unnamed, nested and future routes
in the group. Review a new command before adding it. Use `Without` to exclude
a route. A path prefix or an authentication middleware alone grants nothing.
Choose one session policy for each operation. Conflicting grants are rejected.
Send the actual HTTP method. Laravel form overrides such as `_method` are
incompatible with this check. Two panel operations sharing a URL can have
different policies. Use `Route.Destination` to associate an operation with
a static page if its address should disappear together with that page.
The endpoint still needs its own policy.

| Login to Flint | `FetchRoutes()` | `FetchRoutes(flint.WithSiteSession())` |
| --- | --- | --- |
| Shared | Site session | Site session |
| Independent | Browser credentials omitted | Site session, possibly a different user |

The application still authenticates the user and enforces its own policies.
Flint leaves Laravel's `StatefulAPI` and cookie paths intact. With a site
session, writes use Laravel's XSRF cookie when present. The SDK never copies
the independent panel token or its session binding to the application. The
browser sends all matching cookies when credentials are enabled, including
overlapping cookies on a root mount. Use the site's guard to resolve the user.

The SDK checks origin, method and registered patterns before sending.
A root mount does not connect the whole site. If patterns disagree about
the session, the SDK rejects the request. Laravel alone evaluates `Where`.
A value outside the constraint can reach the server. On Web and API routes
Flint checks the route Laravel selected before allowing the SDK call to
continue, including a match on a fallback. Normal application requests
keep their existing middleware. Refresh the document after changing routes
or grants. See the [request example](sdk.md#panelfetch).

### Target named application routes with FetchTo

Name the existing Laravel Go routes and attach the grant to each. Keep the
original handlers, validators and access checks. No duplicate panel routes
are needed.

```go
r.Patch("/orders/{id}", update).Name("orders.update").
    Middleware(panel.FetchRoutes(flint.WithSiteSession()))
r.Post("/orders/{id}/archive", archive).Name("orders.archive").
    Middleware(panel.FetchRoutes())
```

In a panel handler, `flint.FetchTo(r, name, params...)` keeps the application
path. With `BasePath` set to `/staff/desk` and `id` equal to 7, the targets are
the same as on the site.

| Use in the panel | Request |
| --- | --- |
| Return `flint.FetchTo(r, "orders.update", id).RenderForm(f)` from the edit page | `PATCH /orders/7` |
| Add `flint.FetchTo(r, "orders.archive", id).Action("archive", "Archive")` to `GridRow.Actions` | `POST /orders/7/archive` |

The named route must be the only matching pattern for the method, host and
path on the same origin. Even two overlapping `host` routes give an empty
target. Flint rejects it before dispatch without relying on route order or
`Where` constraints.

Use `.Action(...)` only for writes. For GET, pass the nonempty `.URL()` to
`panelFetch` on the client. Changing the bound `GridAction.Path` or `Method`
causes grid rendering and JSON encoding to fail. In read-only role preview,
write paths and URLs are empty, the grid omits commands and the edit form
returns 403.

The form and row command carry `fetchScope` (`site` and `host` respectively
above). Even at `/`, the client requires the `flint-fetch` document policy
to match that scope for the URL and method. With independent login, only
`site` sends site credentials. A missing policy or mismatched scope stops
the request before dispatch.
