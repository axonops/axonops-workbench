# The folders the web view may work in. Each root is a named folder owned by
# the app; the web view only ever names a root and a relative path.
#
# Isolation: every scenario builds the app's real folder layout (workspaces,
# localclusters, internalData, logs, temp) below its own temporary folder,
# removed by the After hook. The real application data is never touched: the
# step that builds the service refuses to run if any root is outside the
# scenario folder. Safe to run in parallel.
Feature: Roots of the files service
  As a workbench user
  I want the web view limited to a few app-owned folders
  So that a compromised web view cannot read or change anything else

  Background:
    Given an empty workbench folder
    And a files service over the standard roots

  Scenario: The web view is told which roots exist and which are read only
    When I ask for the roots
    Then the roots are exactly:
      | root          | access     |
      | internalData  | read write |
      | localclusters | read write |
      | logs          | read only  |
      | temp          | read write |
      | workspaces    | read write |

  Scenario Outline: Every writable root stores, extends and returns text
    When I write "first" to "notes.txt" in the "<root>" root
    And I append " second" to "notes.txt" in the "<root>" root
    And I read "notes.txt" from the "<root>" root
    Then the operation succeeds
    And the text read is "first second"

    Examples:
      | root          |
      | workspaces    |
      | localclusters |
      | temp          |

  Scenario Outline: The config folder is not reachable through any root
    Given the config folder holds a file "app-config.cfg" containing "[section]"
    When I attempt to "<operation>" "<path>" in the "<root>" root
    Then the operation fails with <error>
    And the config folder still holds a file "app-config.cfg" containing "[section]"

    Examples:
      | operation | root         | path                            | error                 |
      | read text | config       | app-config.cfg                  | an unknown root error |
      | write     | config       | app-config.cfg                  | an unknown root error |
      | read text | workspaces   | ../../config/app-config.cfg    | an invalid path error |
      | write     | internalData | ../config/app-config.cfg       | an invalid path error |

  Scenario Outline: An unknown root name is refused for every operation
    Given the "workspaces" root holds a file "seed.txt" containing "x"
    When I attempt every operation on "seed.txt" in the "<root>" root
    Then the operation fails with an unknown root error

    Examples:
      | root           |
      | nope           |
      | WORKSPACES     |
      | ../workspaces  |
      |                |

  Scenario: A root folder that does not exist yet reads as not found
    When I read "a.txt" from the "workspaces" root
    Then the operation fails with a path not found error

  Scenario: The first write creates the root folder with owner-only access
    When I write "x" to "a.txt" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has an entry "." with mode 0700

  Scenario: Raw bytes survive a round trip unchanged
    When I write the bytes 0 1 2 255 128 to "bin.dat" in the "workspaces" root
    And I read the bytes of "bin.dat" from the "workspaces" root
    Then the operation succeeds
    And the bytes read are 0 1 2 255 128
