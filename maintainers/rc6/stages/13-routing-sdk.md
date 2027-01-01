# 13 · Reuse handlers and classify requests

- [ ] Exercise a standalone edit form and a grid row command under a nested
  panel mount against already registered application routes. If both require
  duplicate registration, offer an explicit named target for an allowed
  method and route. Keep panel-relative defaults, preview, scope, CSRF and
  the distinction between site and independent sessions. Reject ambiguous
  bindings before dispatch. Preserve the existing handler and validator.
- [ ] Preserve the raw Response from panelFetch. Add a machine-readable
  distinction between local refusal, denial, validation, conflict, session
  change and unknown outcome after dispatch. Preserve the tested same-session
  CSRF recovery rule. A local refusal on retry cannot clear a prior unknown.
- [ ] Cover cancellation before and after dispatch, network failure, redirects,
  403/409/419/422/503 and incomplete success with fake transport calls.
  Verify zero or exact request counts.
- [ ] Make draft cancellation, sensitive page revalidation and session changes
  work with public imports. Test Back, Forward, cold history restoration and
  stale responses in the existing browser fixture. Exercise host and independent
  login. A declined navigation keeps both URL and draft.
