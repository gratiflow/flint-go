## Summary

- What changed and why?
- Link related issues (e.g. `Closes #123`).
- Which staff task improves? What existing Laravel Go or Flint code can the host reuse?
- For a new abstraction, give two independent examples and explain where it belongs. For a fix, give a regression case.

## Compatibility & Security

- [ ] Public Go / SDK API changes are backward-compatible or documented in `CHANGELOG.md`.
- [ ] Authorization, record scoping, and direct-URL checks remain fail-closed.
- [ ] Disabled optional modules expose no routes and keep stored data intact.

## Verification

List the checks actually run and note any skipped checks:

- [ ] `make check-fast`
- [ ] `make check` including build, tests, browser profiles, vet, formatting and lint
- [ ] Storage changes checked on applicable disposable SQL engines
- [ ] React and Vue checked against the same expected behavior for shared UI changes

Describe the rules covered by units. Explain what requires a real service or
browser and which existing scenarios you extended. Report warm full-command
time versus a comparable main run, relevant stage changes and any unexplained
slowdown. Mark missing comparisons explicitly. Link the stage and independent
review where applicable.

## Screenshots (for visible UI changes)

Attach English light/dark or before/after screenshots where applicable.
