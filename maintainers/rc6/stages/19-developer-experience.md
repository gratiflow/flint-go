# 19 · Make upgrades and extension points verifiable

- [x] Publish a bilingual (EN/RU) task index optimized for both developers and
  AI agents covering existing Laravel Go services, handlers, policies,
  validation, commit hooks, invalidation, custom pages, component registries,
  modules, presets (from [Stage 18.3](18-modularity.md#183--preset-and-extension-examples-linked-into-stage-19))
  and diagnostics. Link supported Go and SDK imports directly to runnable
  examples.
- [x] Extend `flint:doctor` and tests to distinguish installed versions, SDK
  fingerprints, contract version, required capabilities, verified assets,
  translation completeness and route/fetch declarations. Test actual
  role-specific access with application requests — static discovery cannot
  establish a particular user's authorization.
- [x] Reuse existing consumer probes for public imports, route and action
  visibility, session changes and lost responses. Verify Go and SDK types,
  package entry points and generated references in both frameworks.
- [x] Extend `ui/tools/bundleSizes.mjs` beyond raw JS to measure **gzipped**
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

## Acceptance evidence

- The [task index](../../../docs/go-api.md#find-an-extension-by-task) and
  [Russian index](../../../docs/ru/go-api.md#как-выбрать-точку-расширения)
  lead to executable public examples. The two upgrade guides distinguish
  published RC.5 from the coordinated RC.6 candidate.
- `doctor_upgrade_test.go` checks missing, legacy, verified and development
  assets, exact identities, requirements and regional translations.
  `TestDoctorRouteDeclarationsAndRequestPolicy` uses Laravel's router and an
  in-memory database to exercise late registration and two principals.
  No handler or authorization callback runs during static discovery.
- Existing probes cover the public SDK packages, generated pages, forms and
  policies. Reuse the paired navigation, session and lost-response checks
  from stages 13–17. The trusted API comparison starts at `129df100`.
- Build both tags with the same Node 24 toolchain, UI lockfile and production
  settings, selecting the matching SDK version. Run the new
  `node ui/tools/bundleSizes.mjs ui/dist/<client>` on the candidate.
  Use its `measureBundles(readBundles(path))` on both outputs for comparison.
  Each cell below shows gzip bytes at RC.5 (`dec6e69f`) → RC.6.

| Static graph | React | Vue |
| --- | ---: | ---: |
| Entry plus CSS | 165764 → 166205 | 127752 → 128211 |
| Login | 168092 → 169036 | 130665 → 131600 |
| Dashboard | 224556 → 226784 | 192873 → 195196 |
| List | 307657 → 317633 | 282001 → 291990 |
| Form | 297776 → 306508 | 268919 → 272291 |
| Monitor | 269765 → 276845 | 239081 → 246146 |
| All JS and CSS | 628388 → 646992 | 642128 → 661604 |

Count each static dependency once per route, gzip each file separately at
level 9 and include global CSS. The lazy column measures the additional JS
needed by the route. Only the distribution row includes every optional chunk.
The existing uncompressed JS caps still apply. The tightest is the React form
at 774122 of 775000 bytes.

Separately, `python3 -B scripts/profile_flint.py --only client --samples 5`
measures direct visits on a local Starter with the browser cache disabled.
Median time in milliseconds until the password, list row or populated edit
field appeared on the same machine is shown below. These small samples
describe the fixture only. Browser visits also fetch host scripts.

| Visit | React RC.5 → RC.6 | Vue RC.5 → RC.6 |
| --- | ---: | ---: |
| Login EN | 27.9 → 26.3 | 29.8 → 24.3 |
| Login RU | 33.5 → 30.1 | 29.1 → 26.8 |
| List | 55.9 → 57.7 | 58.4 → 55.6 |
| Form | 55.6 → 56.1 | 62.5 → 55.6 |
