import { expect, type Page } from '@playwright/test'
import { createBdd } from 'playwright-bdd'
import { test } from '../support/fixtures'

// Static elements are found by data-testid (renderer/views/index.html). The
// workspace and connection cards and the connection's work area are built at
// run time from templates without test ids, so they are found by the
// attributes those templates set:
//   workspace card   div.workspace[data-name]          renderer/js/events/workspaces.js
//   connection card  div.connection[data-name]         renderer/js/events/connections/events-get-connections.js
//   work area        div[content="workarea"] div.workarea, with its editor
//                    (Monaco), execute button and output blocks (same file)

const { Given, When, Then } = createBdd(test)

const host = process.env.CASSANDRA_HOST || '127.0.0.1'
const port = process.env.CASSANDRA_PORT || '9042'

const workspaceCard = (page: Page, name: string) => page.locator(`div.workspaces-container div.workspace[data-name="${name}"]`)
const connectionCard = (page: Page, name: string) => page.locator(`div.connections-container div.connection[data-name="${name}"]`)
const workarea = (page: Page) => page.locator('div[content="workarea"] div.workarea:visible')
// The output block of a statement: blocks show their statement in div.statement.
const blockOf = (page: Page, statement: string) =>
  workarea(page).locator('div.session-content div.block').filter({ has: page.locator('div.statement', { hasText: statement }) })

// Back to the workspaces list. The home switcher's handler is on its div, and
// its button is not always actionable (it was not, after a workspace was
// deleted, on the Windows runner), so the click is dispatched.
async function goHome(page: Page): Promise<void> {
  await page.locator('div.switch-workspaces div.workspace[home]').dispatchEvent('click', undefined, { timeout: 10_000 })
}

// Closes any open work area, goes back to the workspaces list and deletes the
// workspace (its connections go with it). Each step tolerates the state not
// being there: it also runs after a scenario that failed half-way.
async function deleteWorkspace(page: Page, name: string): Promise<void> {
  const close = workarea(page).locator('div.connection-actions div.action[action="close"] div.btn-container div.btn')
  if (await close.isVisible()) {
    await close.click({ timeout: 10_000 })
    await expect(workarea(page)).toHaveCount(0, { timeout: 30_000 })
  }
  await goHome(page)
  const card = workspaceCard(page, name)
  if ((await card.count()) === 0) return
  // The card's delete icon never becomes actionable to a pointer click on the
  // Windows runner; a DOM click runs the same handler.
  await card.locator('div.action[action="delete"]').dispatchEvent('click', undefined, { timeout: 10_000 })
  // The confirmation keeps "keep the associated files" unticked: the files go too.
  await page.locator('#generalPurposeDialog button.btn-primary').click({ timeout: 10_000 })
  await expect(card).toHaveCount(0, { timeout: 30_000 })
  await goHome(page)
}

Given('I am connected to the local Cassandra node', async ({ mainPage: page, cleanup }) => {
  const suffix = Date.now().toString(36)
  const workspace = `e2e ${suffix}`
  const connection = `local ${suffix}`

  // A workspace, saved in the default folder.
  await page.getByTestId('workspaces:empty-add').click()
  await expect(page.getByTestId('workspace-dialog')).toBeVisible()
  await page.getByTestId('workspace-dialog-field-name').fill(workspace)
  await page.getByTestId('workspace-dialog:default-path').click()
  await page.getByTestId('workspace-dialog:submit').click()
  cleanup.push(() => deleteWorkspace(page, workspace))
  await expect(workspaceCard(page, workspace)).toBeVisible()
  await expect(page.getByTestId('workspace-dialog')).toBeHidden()

  // Its connection to the local node. Saving is only allowed after a
  // successful test, and editing a field afterwards cancels that test, so the
  // fields are all filled before the test starts.
  await workspaceCard(page, workspace).locator('button.enter').click()
  await page.getByTestId('connections:empty-add').click()
  await expect(page.getByTestId('connection-dialog')).toBeVisible()
  // Closing the dialog is harmless if it already closed after saving.
  cleanup.push(async () => {
    const close = page.getByTestId('connection-dialog:close')
    if (await close.isVisible()) await close.click({ timeout: 10_000 })
  })
  // The dialog can still be resetting its fields when it appears (it once
  // emptied the hostname after it was filled), so the fields are filled until
  // all three keep their values. It also re-derives its cqlsh.rc text 250 ms
  // after the last input, hence the pause.
  const fields: Array<[string, string]> = [['name', connection], ['hostname', host], ['port', port]]
  await expect(async () => {
    for (const [field, value] of fields) await page.getByTestId(`connection-dialog-field-${field}`).fill(value)
    await page.waitForTimeout(1_000)
    for (const [field, value] of fields) await expect(page.getByTestId(`connection-dialog-field-${field}`)).toHaveValue(value, { timeout: 1_000 })
  }).toPass({ timeout: 30_000 })
  await page.getByTestId('connection-dialog:test').click()
  await expect(page.getByTestId('connection-dialog:submit')).toBeEnabled({ timeout: 90_000 })
  await page.getByTestId('connection-dialog:submit').click()
  await expect(page.getByTestId('connection-dialog')).toBeHidden()

  // Connect, and wait for the session's editor.
  const card = connectionCard(page, connection)
  await expect(card).toBeVisible()
  await card.locator('div.footer div.button button:not(.connect):not(.test-connection)').click()
  await expect(workarea(page).locator('div.console-editor .monaco-editor')).toBeVisible({ timeout: 120_000 })
})

// The session runs one command at a time and refuses another with "[busy]".
// Just after connecting it is still loading the schema, while the execute
// button is already enabled, so a statement refused as busy is sent again.
When('I run the statement {string}', async ({ mainPage: page, scenario }, statement: string) => {
  scenario.statement = statement
  const outputs = blockOf(page, statement).locator('div.output div.sub-output')
  const refused = outputs.filter({ hasText: '[busy]' })
  const answered = outputs.filter({ hasNotText: '[busy]' })
  await expect(async () => {
    const before = await refused.count()
    // The editor is Monaco; the page copies its text to a hidden textarea and
    // enables the execute button once the statement ends with a semicolon.
    const set = await workarea(page)
      .locator('div.console-editor')
      .evaluate((node, sql) => {
        const monaco = (window as unknown as { monaco?: any }).monaco
        const editor = monaco?.editor.getEditors().find((e: any) => node.contains(e.getDomNode()))
        if (!editor) return false
        editor.setValue(sql)
        return true
      }, statement)
    if (!set) {
      await workarea(page).locator('div.console-editor .monaco-editor').click()
      await page.keyboard.type(statement)
    }
    const execute = workarea(page).locator('div.execute button').first()
    await expect(execute).toBeEnabled()
    await execute.click()
    // Done once there is an answer; a new refusal sends it again.
    await expect
      .poll(async () => ((await answered.count()) > 0 ? 'answered' : (await refused.count()) > before ? 'busy' : 'waiting'), { timeout: 60_000 })
      .not.toBe('waiting')
    expect(await answered.count(), 'the session refused the statement as busy').toBeGreaterThan(0)
  }).toPass({ timeout: 100_000, intervals: [2_000] })
})

Then('the result has a row whose {string} is {string}', async ({ mainPage: page, scenario }, column: string, value: string) => {
  const cell = blockOf(page, scenario.statement!).locator(`div.tabulator div.tabulator-row div.tabulator-cell[tabulator-field="${column}"]`)
  await expect(cell.filter({ hasText: value })).toHaveCount(1)
})

// A "[busy]" refusal is not the failure this step is about.
Then('the statement fails', async ({ mainPage: page, scenario }) => {
  const errors = blockOf(page, scenario.statement!).locator('div.output div.sub-output.error').filter({ hasNotText: '[busy]' })
  await expect(errors.first()).toBeVisible()
})
