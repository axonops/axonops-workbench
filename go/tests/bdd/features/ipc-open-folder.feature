# Buttons that show a folder in the file manager used to pass a path the page
# built to the "open" package. Without Node the page names the folder by what
# it is (a workspace, a connection, its snapshots, a snippets place) and the
# main process finds it in its own roots, then asks the system handler to open
# it. A folder that is not owned, not listed or not there is refused, and a
# refusal says nothing about the disk.
#
# Isolation: each scenario works in its own temporary workbench folder and a
# recording stand-in for the system handler. Scenarios are parallel-safe.
Feature: Opening app folders behind the IPC layer
  As a workbench user
  I want the folder buttons to open the app's own folders
  So that no page can make the app open any other folder

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window saves the connection "Prod" with the id "connection-aaaa111111" and no files

  Scenario: A workspace's folder is opened by its ID
    When the main window invokes "shell:open-folder" with the payload {"kind":"workspace","workspaceId":"workspace-abc1234567"}
    Then the call succeeds
    And the opener launched the folder "Main" of the workspaces root

  Scenario Outline: A connection's folders are opened by workspace and connection folder
    When the main window invokes "shell:open-folder" with the payload <payload>
    Then the call succeeds
    And the opener launched the folder "<folder>" of the workspaces root

    Examples:
      | payload                                                                               | folder              |
      | {"kind":"connection","workspaceId":"workspace-abc1234567","folder":"Prod"}            | Main/Prod           |
      | {"kind":"snapshots","workspaceId":"workspace-abc1234567","folder":"Prod"}             | Main/Prod/snapshots |

  Scenario: The global snippets folder is opened once it exists
    When the main window invokes "snippets:create" with the payload {"where":"global","title":"Count orders","text":"SELECT 1;"}
    And the main window invokes "shell:open-folder" with the payload {"kind":"snippets","where":"global"}
    Then the call succeeds
    And the opener launched the folder "_snippets" of the workspaces root

  Scenario Outline: Anything the app does not own or list is refused and nothing is launched
    When the main window invokes "shell:open-folder" with the payload <payload>
    Then the call is refused
    And the refusal does not contain "passwd"
    And the refusal does not contain "workspaces"
    And the opener has launched 0 targets

    Examples:
      | payload                                                                          |
      | {}                                                                               |
      | {"kind":"home"}                                                                  |
      | {"kind":"logs","path":"/etc/passwd"}                                             |
      | {"kind":"connection","workspaceId":"workspace-abc1234567","folder":"/etc/passwd"} |
      | {"kind":"connection","workspaceId":"workspace-abc1234567","folder":"../.."}      |
      | {"kind":"connection","workspaceId":"workspace-abc1234567","folder":"Unlisted"}   |
      | {"kind":"snapshots","workspaceId":"workspace-unknown00000","folder":"Prod"}      |
      | {"kind":"workspace","workspaceId":"workspace-unknown00000"}                      |
      | {"kind":"workspace","workspaceId":"workspace-abc1234567","folder":"Prod"}        |
      | {"kind":"snippets","where":"workspace-unknown00000"}                             |
      | {"kind":"snippets","where":"global"}                                             |

  Scenario: The intro window cannot open a folder
    When the intro window invokes "shell:open-folder" with the payload {"kind":"workspace","workspaceId":"workspace-abc1234567"}
    Then the call is refused for this window
    And the opener has launched 0 targets
