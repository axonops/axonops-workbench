import { createBdd } from 'playwright-bdd'
import { test } from './fixtures'

const { After } = createBdd(test)

// Undo what the scenario changed, newest first, even after a failure. The
// screenshot comes first so the report shows the window as the scenario left
// it, passed or failed.
After(async ({ cleanup, mainPage, $testInfo }) => {
  await $testInfo.attach('main window', { body: await mainPage.screenshot(), contentType: 'image/png' }).catch(() => {})
  for (let i = cleanup.length - 1; i >= 0; i--) {
    try {
      await cleanup[i]()
    } catch {
      // A callback may run after a scenario that failed before its state existed.
    }
  }
})
