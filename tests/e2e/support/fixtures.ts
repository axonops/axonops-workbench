import { chromium, type Browser, type Page } from '@playwright/test'
import { test as base } from 'playwright-bdd'

// The main window's page, as the app serves it (cmd/workbench/windows.go).
const mainPagePath = '/renderer/views/index.html'

type WorkerFixtures = { workbench: { browser: Browser; mainPage: Page } }
type TestFixtures = {
  mainPage: Page
  pageErrors: string[]
  cleanup: Array<() => Promise<void> | void>
  // What one step of a scenario leaves for a later one (the statement run).
  scenario: { statement?: string }
}

async function findMainPage(browser: Browser): Promise<Page> {
  const deadline = Date.now() + 90_000
  for (;;) {
    for (const page of browser.contexts().flatMap((c) => c.pages())) {
      try {
        if (new URL(page.url()).pathname === mainPagePath) return page
      } catch {
        // about:blank and the like
      }
    }
    if (Date.now() > deadline) {
      const urls = browser.contexts().flatMap((c) => c.pages()).map((p) => p.url())
      throw new Error(`no page at ${mainPagePath}; pages: ${urls.join(', ') || 'none'}`)
    }
    await new Promise((r) => setTimeout(r, 500))
  }
}

export const test = base.extend<TestFixtures, WorkerFixtures>({
  // One connection per worker to the app global-setup started. The app is not
  // closed here: global-setup's teardown stops it.
  workbench: [
    async ({}, use) => {
      const endpoint = process.env.WORKBENCH_CDP
      if (!endpoint) throw new Error('WORKBENCH_CDP is not set: global-setup did not start the app')
      const browser = await chromium.connectOverCDP(endpoint)
      await use({ browser, mainPage: await findMainPage(browser) })
    },
    // Counts the wait for the main page, which a slow first start can make long.
    { scope: 'worker', timeout: 180_000 }
  ],
  mainPage: async ({ workbench }, use) => {
    await use(workbench.mainPage)
  },
  // Uncaught errors of the main page while the test runs. Console errors are
  // not counted: on a bare runner the renderer logs expected failures (no
  // Docker, no network) at error level. Errors from start-up, before the test
  // attached, are not seen here.
  pageErrors: async ({ mainPage }, use) => {
    const errors: string[] = []
    const onPageError = (err: Error) => errors.push(err.message)
    mainPage.on('pageerror', onPageError)
    await use(errors)
    mainPage.off('pageerror', onPageError)
  },
  cleanup: async ({}, use) => {
    await use([])
  },
  scenario: async ({}, use) => {
    await use({})
  }
})
