import { defineConfig, devices } from '@playwright/test'

// Live frontend + backend browser suite: boots the real cmd/server serving
// web/dist with a local fake model upstream and zero browser API stubs.
export default defineConfig({
  testDir: './e2e/live',
  testMatch: '**/*.live.ts',
  globalSetup: './e2e/live/globalSetup.ts',
  fullyParallel: false,
  forbidOnly: !!process.env.CI,
  retries: 0,
  workers: 1,
  outputDir: 'test-results/live',
  reporter: [
    ['list'],
    ['json', { outputFile: 'playwright-report/live/results.json' }],
    ...(process.env.CI ? ([['github']] as const) : []),
  ],
  use: {
    locale: 'zh-CN',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    video: 'off',
    serviceWorkers: 'block',
    viewport: { width: 1280, height: 800 },
    actionTimeout: 15_000,
  },
  timeout: 60_000,
  expect: { timeout: 15_000 },
  projects: [
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'] },
    },
  ],
})
