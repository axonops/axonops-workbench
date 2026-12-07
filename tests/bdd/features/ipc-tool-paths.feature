# The Settings dialog lets a person add folders to look for docker or podman in.
# Electron's page took them as typed text. Here the page gets a grant from a
# folder dialog and the main process checks the folder and keeps it: no channel
# takes a path from the page, and the config service refuses to write the
# folders itself. The list comes back with a status for each folder so that the
# page can show the ones that cannot be used.
#
# Isolation: each scenario works in its own temporary workbench folder, and the
# tool folders are made in a second folder outside it. Both are removed in the
# After hook. Scenarios are parallel-safe.
Feature: Extra tool folders picked in Settings
  As a workbench user
  I want to pick the folder my container tool is installed in
  So that the app finds it, and I can see when a folder cannot be used

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files and tool paths services

  Scenario: A picked folder holding the tool is stored and listed as usable
    Given a tool folder "bin" holding the executable "docker"
    And the folder dialog will pick the tool folder "bin"
    When the main window picks a folder
    And the main window adds the picked folder to "docker"
    Then the call succeeds
    And the answer status is "ok"
    And the "docker" list has the folder "bin" with the status "ok"
    And the "podman" list has 0 folders
    And the config holds 1 folder for "docker"

  Scenario Outline: A folder that cannot be used is refused with the reason and nothing is stored
    Given <folder setup>
    And the folder dialog will pick the tool folder "<name>"
    When the main window picks a folder
    And the main window adds the picked folder to "docker"
    Then the call succeeds
    And the answer status is "<status>"
    And the config holds 0 folders for "docker"

    Examples:
      | folder setup                                                    | name  | status    |
      | a tool folder "plain" holding the file "docker"                 | plain | no-tool   |
      | a tool folder "empty" holding no tool                           | empty | no-tool   |
      | a tool folder "other" holding the executable "podman"           | other | no-tool   |
      | a tool folder "inroots" in the files roots holding the executable "docker" | inroots | protected |
      | a tool folder "incfg" in the config folder holding the executable "docker" | incfg   | protected |

  Scenario: A link to a folder is stored as the folder it leads to
    Given a tool folder "real" holding the executable "docker"
    And a link "shortcut" to the tool folder "real"
    And the folder dialog will pick the tool folder "shortcut"
    When the main window picks a folder
    And the main window adds the picked folder to "docker"
    Then the answer status is "ok"
    And the "docker" list has the folder "real" with the status "ok"

  Scenario: The same folder is not added twice
    Given a tool folder "bin" holding the executable "docker"
    And the folder dialog will pick the tool folder "bin"
    And the main window picks a folder
    And the main window adds the picked folder to "docker"
    And the folder dialog will pick the tool folder "bin"
    And the main window picks a folder
    When the main window adds the picked folder to "docker"
    Then the answer status is "duplicate"
    And the config holds 1 folder for "docker"

  Scenario: A folder is added for the tool it was picked for only
    Given a tool folder "bin" holding the executable "podman"
    And the folder dialog will pick the tool folder "bin"
    When the main window picks a folder
    And the main window adds the picked folder to "podman"
    Then the answer status is "ok"
    And the "podman" list has the folder "bin" with the status "ok"
    And the "docker" list has 0 folders

  Scenario: A folder that is gone is listed as missing and can be removed
    Given a tool folder "bin" holding the executable "docker"
    And the folder dialog will pick the tool folder "bin"
    And the main window picks a folder
    And the main window adds the picked folder to "docker"
    And the tool folder "bin" is deleted
    When the main window lists the tool folders
    Then the "docker" list has the folder "bin" with the status "missing"
    When the main window removes the "docker" folder "bin"
    Then the call succeeds
    And the "docker" list has 0 folders
    And the config holds 0 folders for "docker"

  Scenario: A folder that stops holding the tool is listed with that status
    Given a tool folder "bin" holding the executable "docker"
    And the folder dialog will pick the tool folder "bin"
    And the main window picks a folder
    And the main window adds the picked folder to "docker"
    And the tool "docker" is deleted from the tool folder "bin"
    When the main window lists the tool folders
    Then the "docker" list has the folder "bin" with the status "no-tool"

  Scenario: A folder typed into an older config is listed with its reason and can be removed
    Given the config lists the extra folders "relative/dir" for "docker"
    When the main window lists the tool folders
    Then the "docker" list has the folder "dir" with the status "relative"
    When the main window removes the "docker" folder "dir"
    Then the "docker" list has 0 folders

  Scenario: A grant is used up by the first add
    Given a tool folder "bin" holding the executable "docker"
    And the folder dialog will pick the tool folder "bin"
    And the main window picks a folder
    And the main window adds the picked folder to "docker"
    When the main window adds the picked folder to "docker"
    Then the call is refused
    And the config holds 1 folder for "docker"

  Scenario: A grant the page invented is refused
    When the main window invokes "settings:tool-paths:add" with the payload {"tool":"docker","grant":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
    Then the call is refused
    And the config holds 0 folders for "docker"

  Scenario Outline: A request that names a path or is malformed is refused and nothing is stored
    When the main window invokes "<channel>" with the payload <payload>
    Then the call is refused as an invalid payload
    And the config holds 0 folders for "docker"

    Examples:
      | channel                  | payload                                                         |
      | settings:tool-paths:add  | {"tool":"docker","path":"/usr/bin"}                             |
      | settings:tool-paths:add  | {"tool":"docker","grant":"/usr/bin"}                            |
      | settings:tool-paths:add  | {"tool":"docker"}                                               |
      | settings:tool-paths:add  | {"tool":"evil","grant":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"} |
      | settings:tool-paths:add  | "/usr/bin"                                                      |
      | settings:tool-paths:remove | {"tool":"docker","path":"/usr/bin"}                           |
      | settings:tool-paths:remove | {"tool":"evil","id":"0123456789abcdef"}                       |
      | settings:tool-paths:remove | {"tool":"docker","id":"/usr/bin"}                             |
      | settings:tool-paths:get  | {"path":"/usr/bin"}                                             |

  Scenario Outline: Only the main window can use the folder channels
    When the intro window invokes "<channel>" with the payload <payload>
    Then the call is refused for this window
    And the config holds 0 folders for "docker"

    Examples:
      | channel                    | payload                                                                                   |
      | settings:tool-paths:get    | nothing                                                                                   |
      | settings:tool-paths:add    | {"tool":"docker","grant":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"} |
      | settings:tool-paths:remove | {"tool":"docker","id":"0123456789abcdef"}                                                 |

  Scenario: The config channels do not write the folders
    When the main window invokes "config:set-many" with the payload {"settings":[{"section":"containersManagementToolsPaths","key":"docker","value":"/usr/bin"}]}
    Then the call is refused
    And the config holds 0 folders for "docker"
