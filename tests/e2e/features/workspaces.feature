# The app is started once for the run (support/global-setup.ts) and the
# scenarios share its main window, so they run one at a time in one worker
# (playwright.config.ts). They are not tagged @mode:serial: a failure in one
# should not skip the others.
# Nothing is saved: the dialog is only filled in, never submitted, and its
# close is registered as cleanup so the next scenario starts from the
# workspaces screen. The invalid case uses the workspace name because it is
# the field the dialog validates as you type (a name of only spaces).
Feature: Workspaces screen

  Background:
    Given the workbench has started

  # A new install has no workspaces, so the screen shows its empty state.
  Scenario: The main window opens on the workspaces screen
    Then the workspaces screen is shown
    And the main window has reported no errors

  Scenario: A workspace name of only spaces is refused
    When I open the add workspace dialog
    And I enter the workspace name "   "
    Then the workspace cannot be added

  Scenario: A workspace with a name can be added
    When I open the add workspace dialog
    And I enter the workspace name "e2e workspace"
    Then the workspace can be added
