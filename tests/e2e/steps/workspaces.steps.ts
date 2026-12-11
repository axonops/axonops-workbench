import { expect } from '@playwright/test'
import { createBdd } from 'playwright-bdd'
import { test } from '../support/fixtures'

// Selectors come from renderer/views/index.html: the workspaces section
// (div[content="workspaces"]), its empty-state add button
// (#addWorkspaceProcess), and the add/edit workspace dialog
// (#addEditWorkspaceDialog). The run starts with no workspaces, so the empty
// state is what is shown; the toolbar's add action only appears beside a list.

const { Given, When, Then } = createBdd(test)

Given('the workbench has started', async ({ mainPage }) => {
  // The main window loads hidden and is shown after the intro hands over;
  // its workspaces section is the first screen.
  await expect(mainPage.getByTestId('workspaces:screen')).toBeVisible({ timeout: 90_000 })
})

Then('the workspaces screen is shown', async ({ mainPage }) => {
  await expect(mainPage.getByTestId('workspaces:screen')).toBeVisible()
  await expect(mainPage.getByTestId('workspaces:empty-add')).toBeVisible()
})

Then('the main window has reported no errors', async ({ pageErrors }) => {
  expect(pageErrors).toEqual([])
})

When('I open the add workspace dialog', async ({ mainPage, cleanup }) => {
  await mainPage.getByTestId('workspaces:empty-add').click()
  cleanup.push(async () => {
    const close = mainPage.getByTestId('workspace-dialog:close')
    if (await close.isVisible()) {
      await close.click()
      await expect(mainPage.getByTestId('workspace-dialog')).toBeHidden()
    }
  })
  await expect(mainPage.getByTestId('workspace-dialog')).toBeVisible()
})

When('I enter the workspace name {string}', async ({ mainPage }, name: string) => {
  // fill() fires the input event the dialog validates on.
  await mainPage.getByTestId('workspace-dialog-field-name').fill(name)
})

Then('the workspace cannot be added', async ({ mainPage }) => {
  await expect(mainPage.getByTestId('workspace-dialog:submit')).toBeDisabled()
})

Then('the workspace can be added', async ({ mainPage }) => {
  await expect(mainPage.getByTestId('workspace-dialog:submit')).toBeEnabled()
})
