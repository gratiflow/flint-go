# Choosing where a feature belongs

Start with a task a staff member needs to finish. Explain what happens on
failure and what the application developer can stop maintaining.

1. Try Laravel Go's router, packages, drivers, services, policies, validation,
   transactions, queues and workflows. Reuse an existing handler or use case.
2. Try the [public Flint extension points](../../docs/modules-and-slots.md).
   Prefer a tested example if composition solves the task.
3. If two independent use cases still need the same technical workaround,
   simplify the existing contract first. Keep a new abstraction as small as
   those cases allow. A demonstrated defect needs only one reproduction.
4. Keep essential panel behavior in core. Put reusable tables, dashboards and
   forms in standalone packages. Put optional features in modules and external
   bindings in adapters. The host owns admission, business rules, service
   credentials, data scope, deployment and guarantees about external effects.
5. Check the smallest installation and a second application with different
   data. An optional module can be removed without deleting its data or
   leaving a route, badge, widget or mutation reachable. Registration is explicit.

## Choose a registration site

Register a shared Laravel package once in the application. Use
`Module.Package` for a service used only by one installed module. See
[the driver example](../../examples/laravel-driver) and
[route composition](../../docs/routing.md). A handler can call a service used
elsewhere. Keep object-level authorization on that path. An invalidation that
depends on committed data must wait for the outer transaction to commit.

Review Go and both SDKs as public products. An agent should be able to start
from the task index, find a supported import and run an example without
consulting a private implementation or a previous conversation.
