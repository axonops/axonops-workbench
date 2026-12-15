import { defineConfig } from '@playwright/test'
import { defineBddConfig } from 'playwright-bdd'

// The tests attach to one running app (see support/global-setup.ts), so they
// share its windows and run one at a time.
const testDir = defineBddConfig({
  features: 'features/**/*.feature',
  steps: ['steps/**/*.ts', 'support/fixtures.ts', 'support/hooks.ts']
})

export default defineConfig({
  testDir,
  globalSetup: './support/global-setup.ts',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 30_000 },
  forbidOnly: !!process.env.CI,
  outputDir: 'test-results',
  reporter: [['list'], ['html', { open: 'never', outputFolder: 'playwright-report' }]]
})
