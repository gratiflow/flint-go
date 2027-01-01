# 19 · Make upgrades and extension points verifiable

- [ ] Publish a bilingual (EN/RU) task index optimized for both developers and
  AI agents covering existing Laravel Go services, handlers, policies,
  validation, commit hooks, invalidation, custom pages, component registries,
  modules, presets (from [Stage 18.3](18-modularity.md#183--preset-and-extension-examples-linked-into-stage-19))
  and diagnostics. Link supported Go and SDK imports directly to runnable
  examples.
- [ ] Extend `flint:doctor` and tests to distinguish installed versions, SDK
  fingerprints, contract version, required capabilities, verified assets,
  translation completeness and route/fetch declarations. Test actual
  role-specific access with application requests — static discovery cannot
  establish a particular user's authorization.
- [ ] Reuse existing consumer probes for public imports, route and action
  visibility, session changes and lost responses. Verify Go and SDK types,
  package entry points and generated references in both frameworks.
- [ ] Extend `ui/tools/bundleSizes.mjs` beyond raw JS to measure **gzipped**
  initial static JS, lazy/non-entry chunks, CSS and total compressed size
  across route budgets (`entry`, `login`, `dashboard`, `list`, `form`,
  `monitor`) under the same build settings against RC.5. Measure
  user-perceived latency separately. Update the version matrix, changelog,
  both upgrade guides and rollback procedure before tagging.

## Test allocation

- **Go unit**: `flint:doctor` JSON output for version/fingerprint/capability/
  route mismatches and role-specific request authorization.
- Run pure bundle budget rules and translation catalog tests in
  `make check-fast`. Verify packaged SDKs with `api-contract.test.ts` in
  `make check`, after building the archives.
- **Consumer & docs verification**: `make docs-check`, `make docs-test-site`,
  `make check-api`, `make test-api-consumers`, existing `minimal.spec.js` and
  `generated-components.spec.js`, confirming warm `make check` stays within
  the ~6-minute target.
