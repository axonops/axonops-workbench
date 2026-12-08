# The workspaces of the renderer (a list on disk and one folder per workspace)
# are kept by the main process behind the workspaces:* channels, over the
# sandboxed files service. The renderer names a workspace by its ID and never
# sends a path or a folder name; the folder comes from the name.
#
# Isolation: each scenario works in its own temporary workbench folder, removed
# in the After hook. Scenarios are parallel-safe.
Feature: Workspaces behind the IPC layer
  As a workbench user
  I want to add a workspace and find it again after a restart
  So that my connections have a home that survives closing the app

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files service

  Scenario: A new app has no workspaces
    When the main window invokes "workspaces:list"
    Then the call succeeds
    And the returned value is []

  Scenario: An added workspace is listed with an empty connection list
    When the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    Then the call succeeds
    And the returned value is 1
    When the main window invokes "workspaces:list"
    Then the returned value is [{"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4","folder":"Production","defaultPath":true,"connections":[]}]

  Scenario: An added workspace is still there after a restart
    When the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    And the app is restarted
    And the main window invokes "workspaces:list"
    Then the returned value is [{"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4","folder":"Production","defaultPath":true,"connections":[]}]
    And the workspace manifest holds 1 workspace
    And the manifest and the folder "Production" are private to the user

  Scenario: A second workspace with the same name is a result, not a second folder
    Given the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    When the main window invokes "workspaces:create" with the payload {"id":"workspace-other00001","name":" production ","color":"#112233"}
    Then the returned value is -1
    And the workspace manifest holds 1 workspace

  Scenario: A second workspace with the same ID is a result, not a second entry
    Given the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    When the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Staging","color":"#112233"}
    Then the returned value is -2
    And the workspace folder "Staging" does not exist

  Scenario: A renamed workspace keeps its place after a restart
    Given the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    When the main window invokes "workspaces:update" with the payload {"id":"workspace-abc1234567","name":"Live","color":"#ffffff"}
    And the app is restarted
    And the main window invokes "workspaces:list"
    Then the returned value is [{"id":"workspace-abc1234567","name":"Live","color":"#ffffff","folder":"Live","defaultPath":true,"connections":[]}]
    And the workspace folder "Production" does not exist

  Scenario: A deleted workspace is gone after a restart and takes its folder
    Given the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    When the main window invokes "workspaces:delete" with the payload {"id":"workspace-abc1234567"}
    And the app is restarted
    And the main window invokes "workspaces:list"
    Then the returned value is []
    And the workspace folder "Production" does not exist

  Scenario: Keeping the files removes only the entry
    Given the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    When the main window invokes "workspaces:delete" with the payload {"id":"workspace-abc1234567","keepFiles":true}
    Then the workspace manifest holds 0 workspaces
    And the workspace folder "Production" exists

  Scenario Outline: Input that is not a workspace is refused and writes nothing
    When the main window invokes "workspaces:create" with the payload <payload>
    Then the call is refused
    And nothing is written outside the workspaces root
    And the workspace folder "Evil" does not exist

    Examples:
      | payload                                                                 |
      | {"id":"w1","name":"","color":"#000000"}                                 |
      | {"id":"w1","name":"   ","color":"#000000"}                              |
      | {"id":"w1","name":"<img src=x onerror=1>","color":"#000000"}            |
      | {"id":"w1","name":"Evil","color":"red"}                                 |
      | {"id":"w1","name":"Evil","color":"#000000;background:url(x)"}           |
      | {"id":"../Evil","name":"Evil","color":"#000000"}                        |
      | {"id":"workspace-sandbox","name":"Evil","color":"#000000"}              |
      | {"id":"w1","name":"Evil","color":"#000000","path":"/tmp"}               |
      | {"id":"w1","name":"Evil","color":"#000000","folder":"../Evil"}          |
      | {"id":"w1","name":5,"color":"#000000"}                                  |
      | {"id":"w1","name":"workspaces.json","color":"#000000"}                  |

  Scenario: A name with path characters becomes one plain folder
    When the main window invokes "workspaces:create" with the payload {"id":"w1","name":"../../Escape","color":"#000000"}
    Then the call succeeds
    And the workspace folder "....Escape" exists
    And nothing is written outside the workspaces root

  Scenario: A damaged list is never replaced
    Given a workspace manifest holding [{broken
    When the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    Then the call is refused
    And the workspace manifest is unchanged
    And the workspace folder "Production" does not exist

  Scenario: The refusal of a damaged list does not repeat its content
    Given a workspace manifest holding secret-host.internal{
    When the main window invokes "workspaces:create" with the payload {"id":"workspace-abc1234567","name":"Production","color":"#0e8cc4"}
    Then the refusal does not contain "secret-host.internal"
    And the refusal does not contain "workspaces.json"

  Scenario Outline: Only the main window may use the workspace channels
    When the <window> window invokes "<channel>"
    Then the call is refused for this window

    Examples:
      | window  | channel               |
      | intro   | workspaces:list       |
      | intro   | workspaces:create     |
      | unknown | workspaces:delete     |
      | unknown | workspaces:accessible |
