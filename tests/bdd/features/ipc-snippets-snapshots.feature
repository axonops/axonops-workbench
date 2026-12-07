# Snippets and schema snapshots are text files the app keeps for a workspace or
# a connection. The page names them by where they live (global, a workspace ID,
# a connection's folder) and by file name; it never sends a path. A connection
# that the workspace does not list has no reachable folder.
#
# Isolation: each scenario works in its own temporary workbench folder, removed
# in the After hook. Scenarios are parallel-safe.
Feature: Snippets and schema snapshots behind the IPC layer
  As a workbench user
  I want my snippets and schema snapshots stored and listed by the app
  So that no page code ever builds a file path

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services
    And a workspace "Main" exists with the ID "workspace-abc1234567"

  Scenario: A global snippet is created, listed, changed and deleted
    When the main window invokes "snippets:create" with the payload {"where":"global","title":"Count orders","text":"---\ntitle: Count orders\n---\nSELECT 1;"}
    Then the call succeeds
    And the created snippet is named like "Count-orders-"
    When the main window invokes "snippets:list" with the payload {"where":"global"}
    Then the answer lists 1 snippet
    And the first listed item has "text" equal to "---\ntitle: Count orders\n---\nSELECT 1;"
    When the main window invokes "snippets:create" with the payload {"where":"global","title":"Second","text":"b"}
    And the main window deletes the snippet just created in "global"
    Then the call succeeds
    When the main window invokes "snippets:list" with the payload {"where":"global"}
    Then the answer lists 1 snippet

  Scenario: A workspace snippet is kept apart from the global ones
    When the main window invokes "snippets:create" with the payload {"where":"workspace-abc1234567","title":"Mine","text":"a"}
    And the main window invokes "snippets:list" with the payload {"where":"global"}
    Then the answer lists 0 snippets
    When the main window invokes "snippets:list" with the payload {"where":"workspace-abc1234567"}
    Then the answer lists 1 snippet

  Scenario Outline: A snippet request that tries to leave its folder is refused
    When the main window invokes "<channel>" with the payload <payload>
    Then the call is refused
    And the refusal names no path

    Examples:
      | channel         | payload                                                  |
      | snippets:update | {"where":"global","name":"../x.cql","text":"t"}          |
      | snippets:delete | {"where":"global","name":"a/b.cql"}                      |
      | snippets:delete | {"where":"global","name":"a\\b.cql"}                     |
      | snippets:list   | {"where":"../etc"}                                       |
      | snippets:list   | {"path":"/etc"}                                          |
      | snippets:create | {"where":"global","title":"t","text":"a\u0000b"}         |

  Scenario: Another window cannot reach the snippets
    When the intro window invokes "snippets:list" with the payload {"where":"global"}
    Then the call is refused for this window

  Scenario: A snapshot is written, listed, read and deleted by connection folder
    Given the main window saves the connection "Prod" with the id "connection-aaaa111111" and no files
    When the main window invokes "snapshots:write" with the payload {"workspaceId":"workspace-abc1234567","folder":"Prod","name":"2024-01-01 10_00_00.json","content":"{\"time\":1}"}
    Then the call succeeds
    When the main window invokes "snapshots:list" with the payload {"workspaceId":"workspace-abc1234567","folder":"Prod"}
    Then the answer lists 1 snapshot
    When the main window invokes "snapshots:read" with the payload {"workspaceId":"workspace-abc1234567","folder":"Prod","name":"2024-01-01 10_00_00.json"}
    Then the call succeeds
    When the main window invokes "snapshots:delete" with the payload {"workspaceId":"workspace-abc1234567","folder":"Prod","name":"2024-01-01 10_00_00.json"}
    Then the call succeeds

  Scenario Outline: A snapshot request outside the workspace's listed connections is refused
    Given the main window saves the connection "Prod" with the id "connection-aaaa111111" and no files
    When the main window invokes "<channel>" with the payload <payload>
    Then the call is refused
    And the refusal names no path

    Examples:
      | channel         | payload                                                                                         |
      | snapshots:list  | {"workspaceId":"workspace-abc1234567","folder":"Unlisted"}                                      |
      | snapshots:list  | {"workspaceId":"workspace-abc1234567","folder":"../Main"}                                       |
      | snapshots:list  | {"workspaceId":"workspace-nope0000000","folder":"Prod"}                                         |
      | snapshots:read  | {"workspaceId":"workspace-abc1234567","folder":"Prod","name":"../../connections.json"}          |
      | snapshots:write | {"workspaceId":"workspace-abc1234567","folder":"Prod","name":"a.sh","content":"x"}              |
