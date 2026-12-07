# The About dialog used to read credits.db and process.versions in the page,
# and the snippet author default used the OS user name. Without Node the page
# asks the main process.
#
# Isolation: each scenario builds its own registry. Scenarios are parallel-safe.
Feature: About dialog data without Node in the page
  As a workbench user
  I want the About dialog and the snippet author default to be filled in
  So that the Go build shows its own versions and credits

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services

  Scenario: The main window gets the versions and platform of this build
    When the main window invokes "app:info"
    Then the returned app info describes this build

  Scenario: The intro window cannot ask for app info
    When the intro window invokes "app:info"
    Then the call is refused for this window

  Scenario: A payload is refused by app info
    When the main window invokes "app:info" with the payload {"x":1}
    Then the call is refused as an invalid payload

  Scenario Outline: Without a credits service the lists are empty
    When the main window invokes "<channel>"
    Then the returned value is []

    Examples:
      | channel          |
      | credits:list     |
      | credits:licenses |

  Scenario Outline: The intro window cannot read the credits
    When the intro window invokes "<channel>"
    Then the call is refused for this window

    Examples:
      | channel          |
      | credits:list     |
      | credits:licenses |
