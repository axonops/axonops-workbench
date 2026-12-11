import { createBdd } from 'playwright-bdd'
import { test } from './fixtures'

const { After } = createBdd(test)

// Undo what the scenario changed, newest first, even after a failure. The
// screenshot comes first so it shows the state the scenario failed in.
After(async ({ cleanup, mainPage, $testInfo }) => {
  if ($testInfo.status !== $testInfo.expectedStatus) {
    await $testInfo.attach('main window', { body: await mainPage.screenshot(), contentType: 'image/png' }).catch(() => {})
  }
  for (let i = cleanup.length - 1; i >= 0; i--) {
    try {
      await cleanup[i]()
    } catch {
      // A callback may run after a scenario that failed before its state existed.
    }
  }
})
