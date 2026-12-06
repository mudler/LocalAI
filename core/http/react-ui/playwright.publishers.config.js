import { defineConfig } from '@playwright/test'

// scripts/addons/publishers_ui.sh supplies a fresh owner and real sessions.
export default defineConfig({
  testDir: './e2e', testMatch: 'trusted-publishers-real.spec.js', workers: 1,
  timeout: 45_000,
  use: { baseURL: process.env.ADDONS_UI_URL, launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } },
})
