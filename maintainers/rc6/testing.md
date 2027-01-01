# Choose the least expensive test that can detect the failure

Aim for 90–95% of behavior in pure Go and shared TypeScript units. Use the
remaining integration and browser work for boundaries the units cannot
observe. This is a design goal, not a coverage percentage computed from test
counts. An in-memory Laravel application still tests integration.

| Question | First choice | Escalate when |
| --- | --- | --- |
| Which permissions, fields or commands are allowed? | Go table tests and small fakes | A real request must refresh or enforce a decision |
| What does the operator see after a response? | TypeScript with explicit replies, fake clocks and abort signals | The DOM, history, focus or layout determines the outcome |
| Is the host wired correctly? | In-process Laravel request with only required packages, SQLite in memory and service fakes | Multiple connections, persistent files or a process restart matter |
| Will the storage contract hold? | One parameterized suite, SQLite local and disposable PostgreSQL and MySQL cases | A dialect-specific property needs a case only on that engine |
| Do the renderers compose? | Extend an existing paired scenario | Add a profile only if its environment or lifecycle must be different |

Keep the ordinary path, denial, stale input, cancellation, retry, recovery and
reuse close to the state machine. Include empty, boundary and repeated calls.
Verify side effects such as zero dispatches or a missing callback. Exercise a
critical regression against the broken snapshot or an isolated mutation and
confirm it fails for the intended reason.

Run shared TypeScript rules, automated translation-catalog audits and bundle
budget checks once in `ui/tools/*.test.ts` (covered by `make check-fast`).
Reserve SQL integration cases strictly for storage or dialect boundaries, and
reserve Playwright for DOM geometry, focus, keyboard navigation, history
traversal and multi-component composition by extending existing paired
`examples/starter/web/tests/*.spec.js` files instead of creating new browser
profiles. Every stage PR must justify each added integration or browser test.

Use [the existing discovery and matrix rules](../../CONTRIBUTING.md#adding-tests).
Register exact local and external cases in the SQL matrix. A missing required
fixture, empty selection, stale stamp, skipped leaf or absent client cannot
stand in for a pass. Avoid repeating a SQL contract for every locale and every
renderer. For a PostgreSQL search path, exercise PostgreSQL itself.

## Cost review

Report the new rules covered, the unique reason for each expensive check and
the warm wall time for the complete `make check`, including compilation and UI
build. Target about six minutes. Compare with main on the same host, toolchain,
cache state and parallelism. Investigate confirmed regressions before merging.
Measure SQL and release independently. Never hide a slowdown by widening a
timeout, filtering a suite or weakening an expectation. See
[measurement procedure](../check-performance.md).
