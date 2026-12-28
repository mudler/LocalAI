# Build and Testing

Building and testing the project depends on the components involved and the platform where development is taking place. Due to the amount of context required it's usually best not to try building or testing the project unless the user requests it. If you must build the project then inspect the Makefile in the project root and the Makefiles of any backends that are effected by changes you are making. In addition the workflows in .github/workflows can be used as a reference when it is unclear how to build or test a component. The primary Makefile contains targets for building inside or outside Docker, if the user has not previously specified a preference then ask which they would like to use.

## Building a specified backend

Let's say the user wants to build a particular backend for a given platform. For example let's say they want to build diffusers for ROCM/hipblas

- The Makefile has targets like `docker-build-diffusers` created with `generate-docker-build-target` at the time of writing. Recently added backends may require a new target.
- At a minimum we need to set the BUILD_TYPE, BASE_IMAGE build-args
  - Use `.github/backend-matrix.yml` as a reference — it's the data-only YAML that lists every backend variant's `build-type`, `base-image`, `platforms`, etc. (`backend.yml` and `backend_pr.yml` consume it via `scripts/changed-backends.js`).
  - l4t and cublas also require the CUDA major and minor version.
  - For llama-cpp / ik-llama-cpp the matrix also sets `builder-base-image` pointing at a prebuilt `quay.io/go-skynet/ci-cache:base-grpc-*` tag. Local `make backends/<name>` defaults to `BUILDER_TARGET=builder-fromsource` and doesn't need it — the Dockerfile's from-source stage installs everything itself.
- You can pretty print a command like `DOCKER_MAKEFLAGS=-j$(nproc --ignore=1) BUILD_TYPE=hipblas BASE_IMAGE=rocm/dev-ubuntu-24.04:7.2.1 ROCM_PACKAGES="hipblas-dev hipblaslt-dev rocblas-dev" make docker-build-diffusers` (diffusers is a Python backend, which stays on ROCm 7.2.1; for Go/C++ backends use `BASE_IMAGE=rocm/dev-ubuntu-24.04:10.1.0-full` and the default `ROCM_PACKAGES`)
- Unless the user specifies that they want you to run the command, then just print it because not all agent frontends handle long running jobs well and the output may overflow your context
- The user may say they want to build AMD or ROCM instead of hipblas, or Intel instead of SYCL or NVIDIA insted of l4t or cublas. Ask for confirmation if there is ambiguity.
- Sometimes the user may need extra parameters to be added to `docker build` (e.g. `--platform` for cross-platform builds or `--progress` to view the full logs), in which case you can generate the `docker build` command directly.

## Test coverage gate

The core Go suites (`./pkg`, `./core`, plus the in-process integration suite `./tests/e2e`) are covered by a **strict, monotonic coverage ratchet**:

- `make test-coverage` — runs the suites with `covermode=atomic` instrumentation and writes a merged profile to `coverage/coverage.out`. Uses the same prerequisites as `make test`.
  - **`--coverpkg` (`COVERAGE_COVERPKG = core/...,pkg/...`):** coverage is attributed to the core+pkg packages, not just the package under test. This is what lets the in-process `tests/e2e` suite (which drives the real HTTP server over loopback via `application.New`) credit the `core/http/endpoints/...` handlers it exercises — folding it in roughly doubled endpoint coverage (e.g. `endpoints/openai` 13.6% → 52%). The denominator is therefore *all* of `core`+`pkg` (minus generated proto, dropped via `COVERAGE_EXCLUDE_RE`), so the number isn't comparable to a plain per-package figure.
  - **Integration suites (`COVERAGE_E2E_ROOTS = ./tests/e2e`)** run non-recursively (excludes `tests/e2e/distributed`, which needs containers) with `--label-filter=!real-models` (those need a downloaded model) against the mock backend built by `prepare-test`. `tests/integration` is deliberately excluded — it needs `make backends/local-store`, which the coverage CI job doesn't build.
  - **Flake note:** folding integration tests into a *strict* gate means a hard e2e failure (or a spec that silently stops running) can fail the coverage gate, not just the test. `--flake-attempts` absorbs transient retryable failures; covermode=atomic keeps line coverage deterministic otherwise.
  - **Why one ginkgo run per root (`scripts/run-coverage.sh`):** passing several recursive roots to a *single* ginkgo invocation (e.g. `ginkgo -r ./pkg ./core`) only merges **one** root's coverprofile into `--output-dir`/`--coverprofile` — the others are silently dropped. Verified with ginkgo 2.29.0: `-r ./pkg ./core` yields only `./pkg` coverage, while `-r ./core` alone yields all 34 core packages. So the script runs each root separately and concatenates the (disjoint) profiles. Don't "simplify" it back to a single multi-root invocation — that's how `core/` (including all of `core/http`, ~7.4k statements) silently vanished from the number before.
  - **Build tags (`COVERAGE_TAGS`, passed via `GINKGO_TAGS`):** defaults to `debug auth`. The `auth` tag is required to compile the real (sqlite-backed) auth implementation and its ~150 `//go:build auth` tests — without it those files aren't built, the tests don't run, and the gate scores auth against a stub (~3.7% instead of ~38%). If you add new tag-gated tests, extend `COVERAGE_TAGS` or they won't count (and likely won't run in CI at all).
- `make test-coverage-check` — runs `test-coverage`, then `scripts/coverage-check.sh` fails the build if total coverage is **below** the committed baseline in `coverage-baseline.txt`. The Linux job in `.github/workflows/test.yml` runs this instead of `make test`.
- `make test-coverage-baseline` — regenerates and overwrites `coverage-baseline.txt` from the current run.

### React UI coverage

The React UI (`core/http/react-ui/`) has **no component/unit tests** — its only tests are the Playwright e2e specs in `e2e/`, which run against the real app served by `tests/e2e-ui/ui-test-server` (the dist is `//go:embed`ed, so the server is rebuilt per coverage run). Those specs do genuinely exercise the UI (clicks, `fill`, `setInputFiles`, `getByRole`/`getByText`, visibility/value assertions).

- `make test-ui-coverage` — builds an istanbul-instrumented bundle (`COVERAGE=true`, via `vite-plugin-istanbul` with `forceBuildInstrument: true` — the plugin skips production builds otherwise), re-embeds it into `ui-test-server` (the dist is `//go:embed`ed), runs the Playwright specs, and writes an `nyc` report to `core/http/react-ui/coverage/`. The specs import `{ test, expect }` from `e2e/coverage-fixtures.js` (re-exports Playwright's, plus harvests `window.__coverage__` into `.nyc_output/` after each test). Instrumentation is off unless `COVERAGE=true`, so dev/prod builds and plain `make test-ui-e2e` are unaffected (the fixture no-ops when `window.__coverage__` is absent).
- **Browser:** the flake dev shell ships `chromium` and exports `PLAYWRIGHT_CHROMIUM_PATH`; `playwright.config.js` uses it via `launchOptions.executablePath`, and the Makefile skips `playwright install` when it's set. This avoids Playwright's downloaded browser, which can't resolve system libs (`libglib-2.0`, …) on NixOS. In CI (no `PLAYWRIGHT_CHROMIUM_PATH`) the Makefile falls back to `playwright install --with-deps chromium`.
- The app is a React SPA, so coverage accumulates across in-app navigation within a test; a full `page.goto`/reload resets it.
- `.nycrc.json` uses `all: true`, so **every `src/**` file is in the report**, including 0%-coverage ones — that's how you spot features with no test at all (sort the HTML report or `coverage-summary.json` by line% ascending). 
- **UI coverage gate:** `make test-ui-coverage-check` runs the suite then `scripts/ui-coverage-check.sh`, failing if total line coverage drops more than `UI_COVERAGE_TOLERANCE` below `core/http/react-ui/coverage-baseline.txt`. `make test-ui-coverage-baseline` regenerates the baseline. Runs in CI (`tests-ui-e2e.yml`).
- **Why it has a tolerance (unlike the strict Go gate):** UI e2e coverage is *non-deterministic*. Specs that assert on state and end while async/lazy render work is still in flight collect those lines only when the render beats the coverage teardown — so the total drifts with machine speed/load (a fast local box reads higher than a slow CI runner), diffusely across many specs. The tolerance absorbs that drift, so set the baseline *below* the slow-CI floor, never to a fast-local `make test-ui-coverage-baseline` number, or CI flaps.
- **Raising coverage is cheap:** a *render-smoke* spec (navigate to a route, assert its header renders) mounts a lazy page and runs its full render + initial effects, capturing most of its lines in a few lines of test — see `e2e/page-render-smoke.spec.js`. Auth is disabled in the test server (`isAdmin=true`), so `RequireAdmin`/`RequireFeature` routes render without a mock. The most *deterministic* win is removing a race: make a spec `await` a rendered element before ending (see `e2e/agents.spec.js` → AgentCreate) so its lines count every run.

Rules (both gates):
- **Don't weaken the gate:** never hand-lower a baseline or widen a tolerance to turn a red gate green. The ratchet only moves up.
- If a change drops coverage, **add tests** (sort `coverage-summary.json` by line% ascending to find untested code) rather than editing the baseline. When coverage legitimately rises, commit the regenerated baseline (`make test-coverage-baseline` / `test-ui-coverage-baseline`).
- The Go gate is **strict — no tolerance**; `covermode=atomic` keeps it deterministic. The UI gate keeps a small tolerance only because its e2e coverage isn't.

## Other CI gates

- **Add-on Go tests:** `TEST_PATHS` and `COVERAGE_ROOTS` include `./addons/...` and `./tests/addons/actione2e` on Linux (the Sandbox add-on also builds for darwin/arm64 with cgo off, and `sandbox-tests.yml` vets that build, but its macOS tests need a signed test binary and a guest image, so they run by hand on a Mac). The other `tests/addons/*` suites need fixtures that `scripts/addons/verify.sh` prepares and run in `.github/workflows/addons-tests.yml`. See `docs/content/addons/testing.md`.
- **UI unit checks (`make test-ui-unit`, `tests-ui-unit.yml`):** eslint (errors only), the inline-style ratchet, the host UI unit tests, the unit tests of every `addons/*/ui` package and the locale ratchet.
- **Locale ratchet (`make test-i18n`):** every locale must have every namespace and key of English. `core/http/react-ui/i18n-baseline.json` records the gaps that exist today as a count per locale and namespace; the count may only fall. A namespace file that a locale lacks fails the gate whatever the baseline says (the browser would get a 404 for it on every page load). After you add keys to a locale, run `node scripts/i18n-check.mjs --write` in `core/http/react-ui` and commit the lower baseline; `--report` lists every missing key.
- **Add-on locale gate (also in `make test-i18n`):** the page bundles of the add-ons (`addons/*/ui/src/i18n/<namespace>.<language>.json` and the shared `addons/internal/connector-ui/src/i18n`) must have one file per language of the web UI, every key of English, no extra key, the same `{{placeholders}}` and no empty value. There is no baseline: when you add an English key, add it to every language in the same change. `node addons/internal/i18ncheck/check.mjs` lists the gaps.
- **Windows:** `build-test.yaml` has two Windows checks. `vet-windows` runs `go vet` for `GOOS=windows` on Linux, which also compiles the test files. `build-test-windows` runs `make build` on a Windows runner. The `tests-windows` job of `test.yml` runs `go test` with cgo off on a Windows runner for a fixed list of pure Go packages (file permissions, atomic writes, paths, the backend process code, downloads, OCI extraction, the gallery, the CLI, the worker, the add-on runtime, gateway, packages and policy store). The job has `continue-on-error: true` until it passes once; remove it after the first green run so that the job blocks. Put Windows-only tests in `*_windows_test.go` files. When you add Windows code to a package that is not in the list, add the package to the job. A test that cannot work on Windows (for example one that checks POSIX mode bits) calls `Skip` there with the reason.
- **PostgreSQL stores:** `test.yml` starts a PostgreSQL service and sets `LOCALAI_TEST_POSTGRES_URL`; `make test-postgres` fails when any PostgreSQL store test skips.
- **Registry on SQLite:** `make test-registry-sqlite` runs the specs of `core/services/nodes` and `core/services/cluster` with `LOCALAI_TEST_DB=sqlite`: `testutil.SetupTestDB` then hands out a SQLite file in place of a PostgreSQL container. A spec that writes a deadline uses `testutil.DBTime` and `testutil.SecondsUntil`, never `now()` or `make_interval` in its own SQL. A spec about a PostgreSQL-only piece (the instances table, the connection fence) takes its database from `testutil.SetupPostgresTestDB`, which skips on SQLite.
- **Shipped bundle:** specs tagged `@production-chunks` (stale chunk recovery, `e2e/production-bundle.spec.js`) run on the production code-split build through `make test-ui-stale-chunk`; the coverage build inlines dynamic imports and skips them.
- **Distributed:** `tests-e2e-distributed.yml` runs `make test-e2e-distributed` (PostgreSQL and NATS in containers) and `make test-distributed-fakebus` (the in-process bus, race detector) nightly and on changes to the distributed code.
- **Auth modes:** `core/http/route_authmodes_test.go` runs every `/api/chats` and `/api/addons` route as the local owner, with a shared API key, and with accounts (session, per-user API key, revoked feature, non-administrator).

### Office PDF regression tests

The Office text-input tests inspect actual PDF glyphs with Poppler’s
`pdftotext`. Install `poppler-utils` on Ubuntu/Debian, `poppler-tools` on
openSUSE, or `poppler` with Homebrew before running
`go test ./addons/office/...` or the main Go suites. Missing PDF inspection
tools are test failures, not skipped checks.

### Lightweight CI workflow checks

Run `make test-ci-scripts`, `python3 scripts/ci/test-native-paths.py` (PyYAML),
`python3 scripts/ci/test-fixtures.py`, and
`sh scripts/ci/test-prepare-build.sh` without building the product. Run
`sh scripts/addons/prerequisites_test.sh` for the original readiness regressions.
See [ci-caching.md](ci-caching.md#native-validation-paths) for path maintenance,
required-check migration and same-run production fixture constraints.
