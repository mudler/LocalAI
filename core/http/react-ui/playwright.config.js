import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './e2e',
  // The add-on and Tables specs need a server with authentication, a real
  // add-on owner and a ready file the matching runner passes in an ADDONS_*
  // variable; each reads it when the file loads, so the default run must not
  // load them. Every one has its own config (playwright.<suite>.config.js) and
  // is started by scripts/addons/*.sh. The library sources spec needs a server
  // started with --library-sources and runs from playwright.library.config.js.
  // The shared pages spec needs a server started with --shared-pages-fixture
  // and runs from playwright.shared-pages.config.js, and the shared folders
  // spec, which changes the fixture's grants, from
  // playwright.shared-folders.config.js.
  testIgnore: [
    '**/trusted-publishers-real.spec.js',
    '**/addons-foundation.spec.js', '**/addons-gallery.spec.js',
    '**/addons-recovery.spec.js', '**/addons-runtime.spec.js', '**/addons-slots.spec.js',
    '**/addons-upgrade.spec.js', '**/tables-acceptance.spec.js', '**/tables-artifacts.spec.js',
    '**/tables-ui.spec.js', '**/library-sources.spec.js', '**/shared-pages-real.spec.js',
    '**/shared-folders-real.spec.js', '**/page-share-real.spec.js',
  ],
  globalSetup: './e2e/global-setup.js',
  // A CI runner runs 8 workers on 4 cores with coverage on, and one page load
  // there can take several seconds: specs that load four or five pages ran out
  // of 30 s, and first renders missed the 5 s of an expect.
  timeout: process.env.CI ? 90_000 : 30_000,
  expect: { timeout: process.env.CI ? 10_000 : 5_000 },
  retries: process.env.CI ? 2 : 0,
  // TEMPORARY: cap parallelism. Playwright's default (cores/2) oversubscribes
  // high-core dev machines and intermittently starves the page-teardown
  // coverage harvest past the 30s test timeout (flaky "Tearing down page"
  // failures, different specs each run). Capped at 8 pending a proper
  // root-cause fix; override with PW_WORKERS.
  workers: process.env.PW_WORKERS ? Number(process.env.PW_WORKERS) : 8,
  reporter: process.env.CI ? 'html' : 'list',
  use: {
    baseURL: 'http://127.0.0.1:8089',
    trace: 'on-first-retry',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        browserName: 'chromium',
        // Use a nix-provided Chromium when PLAYWRIGHT_CHROMIUM_PATH is set
        // (the flake dev shell exports it). Avoids Playwright's downloaded
        // browser, which can't resolve system libs (libglib-2.0, …) on NixOS.
        // Unset in CI, where `playwright install --with-deps` is used instead.
        ...(process.env.PLAYWRIGHT_CHROMIUM_PATH
          ? { launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } }
          : {}),
      },
    },
  ],
  webServer: process.env.PLAYWRIGHT_EXTERNAL_SERVER ? undefined : {
    command: '../../../tests/e2e-ui/ui-test-server --mock-backend=../../../tests/e2e/mock-backend/mock-backend --port=8089 > /tmp/ui-test-server.log 2>&1',
    port: 8089,
    timeout: 120_000,
    reuseExistingServer: !process.env.CI,
  },
})
