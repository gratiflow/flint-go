# Development check timings

Use `make check-fast` during development, `make check` at completion and
`make verify-release` before release. A warm run means the inputs have not
changed since the last pass. Changing a widely imported Go type or upgrading
a compiler can still require a large rebuild.

## Full check budget

The target for a warm `make check` is **360 seconds**. Measure wall time
from the start of the runner through the initial `ui-build`, all checks and
cleanup. Overlapping stages share wall time. A slower run calls for an
investigation. The target never terminates a test or changes the exit status.

Use an external directory per run. Label the cache only when you know its
state. Omit `FLINT_CHECK_CACHE` for `unknown`, or use `cold` for an intentional
cold measurement. The label has no effect on test selection or cache use.

```sh
report=$(mktemp -d "${TMPDIR:-/tmp}/flint-check.XXXXXXXX")
echo "$report/check-timings.json"
FLINT_REPORT_DIR="$report" FLINT_CHECK_CACHE=warm make check
```

Check the command's exit status and the report's `status`. Only `pass` is
complete. A new run first replaces any old success with `running`. A failure
or interruption may leave a partial report. Inspect `stages` for the start,
duration, exit code and validation status of each finished recipe. The
`tests` summary records Go modules, test packages and classified skips, UI
files and passes, and Playwright passes, skips and runs by profile and client.
Go package discovery uses the active build constraints. The local matrix
checks fresh Go events against the SQLite and external-fixture inventory.
Both UI suites check files observed by a second Node reporter in the same
run. Only the fast suite may reuse a matching local success stamp.
The common browser suite has a reviewed minimum of 453 passes, including
at least 84 per client in the main profile. Check the named cases and
allowed skips in their original profiles when changing the inventory.
Clean consumer runs belong to the separate SQL and release checks.

For comparison, use the same host, toolchain versions, cache state, job
limits and stage selection. Keep the SHA and dirty flag with each result.
Start with one successful warm run of clean `main`. As history accumulates,
use the median wall time of its latest three comparable successful runs.
Report the difference in seconds and as `100 × (candidate / baseline − 1)%`.
When comparing with an older checkout that starts its timer after the UI
build, use the shell's `time make check` on both revisions. If no comparable
baseline exists, record the measurement without a delta. Investigate an
overrun or regression by comparing the longest stages and their overlap,
checking for rebuilds and competing processes before changing scheduling.
The runner keeps the Go test stage and lint apart. Both can compile the same
large test packages on a cache miss. Other jobs still share the normal
concurrency budget.

Keep the separate `make check-common` and SQL matrix measurements in
`check-common-timings.json` and `check-all-timings.json`, respectively.
Release verification records its overall time in `verify.json`. These runs
have different scopes and do not enter the warm comparison.

## Measurements for RC.3

These observations used macOS arm64, Go 1.27.5 and Node 24.22.1. The comparison
used the previous runner at `ffabac7d` and the new runners in this series.
Each sample used an exported tree, installed dependencies and a disposable
Go build cache. Cold runs started with no compiler cache, TypeScript build
info or UI success stamp. The previous runner required prebuilt archives.
The new tree contained no client bundles, SDKs or Starter web build.
Concurrent load varied, so measure again on the machine you use.

| Work | Previous | Current |
| --- | ---: | ---: |
| First Go half, including compilation | 392.67 s | 198.19 s |
| First UI half | 7.35 s | 6.94 s |
| Warm Go half | 11.83 s | 2.62 s |
| Warm UI half | 2.52 s | 0.41 s |
| Three unchanged runs of the combined command | 13.67, 16.43, 21.75 s | 2.44, 2.50, 2.49 s |

The previous fast command ran release regressions and sequential Go processes
for a fixed list of 79 cases. The fast Go run covered 445 top-level tests
in 11 modules. The original count of 456 included 11 groups with every
leaf skipped. For example, both clients in `TestSiteAccess` need an HTTP
server and run in the full suite. The fast UI run covered 541 tests from
70 files. It ran the Node tests in
one process alongside incremental type checking. A warm UI rerun hashed its
inputs and reused only a successful result. Full checks still rebuild the
SDK and exercise the four packaged suites.

In a separate experiment the compiler spent over 160 seconds on
`internal/laravelmodel_test` alone. Starting an already built test binary
with no selected cases took about 40 ms after warmup. Across 20 small
in-process fixtures the median Laravel and Flint setup took 2.43 ms, SQLite
ping 0.30 ms, the minimal migration command 0.27 ms, table setup and seed
0.04 ms, and HTTP plus assertions 0.85 ms. Full application migrations,
real sockets, separate databases and worker restarts have different costs.

## Repeating the measurements

Measure each half with `time make check-fast-go` and `time make check-fast-ui`.
Repeat `time make check-fast` three times without changes. Use a disposable
export and private build cache for an intentional cold comparison. Leave the
shared caches intact. For fixture timings run the focused
`go test -v -count=10 -run '^TestInProcessApplicationsAreIsolated$' .` command.
