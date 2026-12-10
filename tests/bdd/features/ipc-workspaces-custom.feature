# A workspace can live in a folder the user chooses, and a workspace folder
# from elsewhere can be imported. The renderer never sees a path: the native
# folder dialog answers with a single-use grant, and the main process turns it
# into a root of the sandboxed files service, keeps the folder in the manifest
# and registers it again at the next start.
#
# Isolation: each scenario works in its own temporary workbench folder, removed
# in the After hook. Scenarios are parallel-safe.
Feature: Workspaces in a chosen folder and workspace import
  As a workbench user
  I want to keep a workspace in a folder of my choice and bring in a shared workspace
  So that my team and I can use the same connections without exposing paths to the page

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files service

  Scenario: A workspace is created inside the chosen folder
    Given the folder dialog will pick the folder "elsewhere"
    When the main window picks a folder
    And the main window creates the workspace "Team" in the picked folder
    Then the returned value is 1
    And the chosen folder "elsewhere" holds the file "Team/connections.json"
    And the workspace folder "Team" does not exist

  Scenario: The listing masks where the workspace is
    Given the folder dialog will pick the folder "elsewhere"
    And the main window picks a folder
    And the main window creates the workspace "Team" in the picked folder
    When the main window invokes "workspaces:list"
    Then the returned value is [{"id":"workspace-abc1234567","name":"Team","color":"#0e8cc4","folder":"Team","defaultPath":false,"display":"…/elsewhere","connections":[]}]
    And the returned value does not contain the chosen folder's path

  Scenario: A workspace in a chosen folder is found again after a restart
    Given the folder dialog will pick the folder "elsewhere"
    And the main window picks a folder
    And the main window creates the workspace "Team" in the picked folder
    When the app is restarted
    And the main window invokes "workspaces:list"
    Then the returned value is [{"id":"workspace-abc1234567","name":"Team","color":"#0e8cc4","folder":"Team","defaultPath":false,"display":"…/elsewhere","connections":[]}]

  Scenario: A folder grant can only be used once
    Given the folder dialog will pick the folder "elsewhere"
    And the main window picks a folder
    And the main window creates the workspace "Team" in the picked folder
    When the main window creates the workspace "Other" with id "workspace-other00001" in the picked folder
    Then the call is refused
    And the refusal does not contain "elsewhere"

  Scenario: A made-up grant is refused
    When the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Team","color":"#0e8cc4","grant":"not-a-grant"}
    Then the call is refused
    When the main window invokes "workspaces:list"
    Then the returned value is []

  Scenario: A chosen folder that holds the app's own data is refused
    Given the folder dialog will pick the workbench data folder
    And the main window picks a folder
    When the main window creates the workspace "Team" in the picked folder
    Then the call is refused
    When the main window invokes "workspaces:list"
    Then the returned value is []

  Scenario: Deleting the workspace and keeping the files leaves the folder alone
    Given the folder dialog will pick the folder "elsewhere"
    And the main window picks a folder
    And the main window creates the workspace "Team" in the picked folder
    When the main window invokes "workspaces:delete" with the payload {"id":"workspace-abc1234567","keepFiles":true}
    Then the returned value is true
    And the chosen folder "elsewhere" holds the file "Team/connections.json"

  Scenario: A shared workspace folder is inspected, then imported with the chosen connections
    Given a workspace folder "Shared" holding the connections "Prod" and "Stage"
    And the folder dialog will pick the folder "Shared"
    And the main window picks a folder
    When the main window inspects the picked folder
    Then the call succeeds
    And the inspection lists the connections "Prod" and "Stage"
    When the main window imports the inspected folder as "Shared" keeping "Prod"
    Then the returned value is 1
    And the workspace folder "Shared" exists
    And the workspace folder "Shared/Stage" does not exist
    And the workspace folder "Shared/Prod" exists
    And the source folder "Shared" still holds the file "Stage/info.json"

  Scenario: A folder that is not a workspace is refused and leaves nothing behind
    Given a folder "Plain" holding the file "notes.txt"
    And the folder dialog will pick the folder "Plain"
    And the main window picks a folder
    When the main window inspects the picked folder
    Then the call is refused
    And no staging folder is left in the workspaces root

  Scenario: An import keeps its staged copy when the name is taken
    Given a workspace folder "Shared" holding the connections "Prod" and "Stage"
    And the main window invokes "workspaces:create" with the payload {"id":"workspace-first00001","name":"Shared","color":"#0e8cc4"}
    And the folder dialog will pick the folder "Shared"
    And the main window picks a folder
    And the main window inspects the picked folder
    When the main window imports the inspected folder as "shared" keeping "Prod"
    Then the returned value is -1
    When the main window imports the inspected folder as "Renamed" keeping "Prod"
    Then the returned value is 1

  Scenario: The import channels are for the main window only
    When the intro window invokes "workspaces:import-inspect" with the payload {"grant":"x"}
    Then the call is refused for this window
